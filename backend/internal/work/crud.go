// Package work is crops & observations and the activity ledger (DATA_MODEL.md §Crops &
// observations, §Work): crop batches (+ areas, stage logs), activities/tasks with
// assignee, deadline, priority, status and recurrence (schedules), scouting
// observations, the Today view and the work sync pack. One table-driven CRUD serves
// every table (specs in spec.go). Every row has a target place: the client sends the
// most specific id (plant/plot/field/block/farm) and the server derives the rest.
// This is also the reference module the add-entity skill copies.
package work

import (
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/approvals"
	"app/internal/money"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
	"app/internal/stock"
)

type Module struct{ d *kit.Deps }

// Register mounts every work route. group(prefix) must return a router that already
// runs Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	for _, name := range []string{"crop_batches", "batch_areas", "stage_logs", "schedules", "activities", "observations",
		"animal_groups", "animals", "animal_events", "production_records", "grazing_moves"} {
		e := entities[name]
		r := group("/" + strings.ReplaceAll(name, "_", "-"))
		r.Get("/", perm.Require(e.module+".view"), m.list(e))
		r.Post("/", perm.Require(e.module+".create"), m.create(e))
		r.Get("/:id", perm.Require(e.module+".view"), m.get(e))
		r.Patch("/:id", perm.Require(e.module+".edit"), m.update(e))
		r.Delete("/:id", perm.Require(e.module+".delete"), m.delete(e))
	}
	approvals.OnDecision("activities", decideActivity)
	group("/today").Get("/", perm.Require("activities.view"), m.today)
	group("/work-sync").Get("/", perm.Require("activities.view"), m.sync)
	group("/schedules-run").Post("/", perm.Require("activities.create"), m.runSchedulesNow)
	// Under its own prefix: a second group on /activities would run the middleware twice.
	// Livestock: many animals of one group in one request (livestock_bulk.go).
	group("/animal-bulk").Post("/:id", perm.Require("livestock.create"), m.animalBulk)
	// Production (livestock_production.go): a milking session of many animals; selling animals through sales.
	group("/production-bulk").Post("/", perm.Require("livestock.create"), m.productionBulk)
	group("/animal-sale").Post("/:id", perm.Require("livestock.edit"), m.animalSale)
	// Feed & grazing (livestock_feed.go): pastures with who is on them and their rest days.
	group("/pastures").Get("/", perm.Require("livestock.view"), m.pastures)
	money.OnSaleReturned(onSaleReturned)
	r := group("/activity-lines")
	r.Get("/:id", perm.Require("activities.view"), m.getLines)
	r.Post("/:id/:kind", perm.Require("activities.edit"), m.addLine)
	r.Delete("/:id/:kind/:line", perm.Require("activities.edit"), m.deleteLine)
}

func ph(n int) string { return "$" + strconv.Itoa(n) }

const rowJSON = `to_jsonb(t) - 'search' - 'org_id'`

// rowExpr is the JSON of one row of e: a group also carries its live animal count (animals not sold/dead/culled).
func (e *entity) rowExpr() string {
	if e.table == "animal_groups" {
		return "(" + rowJSON + ") || jsonb_build_object('animal_count', (SELECT count(*) FROM animals a WHERE a.group_id=t.id" +
			" AND a.deleted_at IS NULL AND a.status NOT IN ('sold','dead','culled')))"
	}
	if e.table == "animals" { // withheld: the later of the animal's own and its group's withdrawal (RULES §16)
		return "(" + rowJSON + ") || (SELECT jsonb_build_object('milk_withheld', greatest(t.milk_withheld_until, g.milk_withheld_until)," +
			" 'meat_withheld', greatest(t.meat_withheld_until, g.meat_withheld_until))" +
			" FROM (SELECT 1) x LEFT JOIN animal_groups g ON g.id=t.group_id)"
	}
	if e.table == "animal_events" { // names for lists (the due list, timelines) without a second request
		return "(" + rowJSON + ") || jsonb_build_object('animal_tag', (SELECT tag FROM animals WHERE id=t.animal_id)," +
			" 'group_name', (SELECT name FROM animal_groups WHERE id=t.group_id), 'item_name', (SELECT name FROM items WHERE id=t.item_id))"
	}
	if e.table == "grazing_moves" {
		return "(" + rowJSON + ") || jsonb_build_object('group_name', (SELECT name FROM animal_groups WHERE id=t.group_id)," +
			" 'place_name', coalesce((SELECT name FROM fields WHERE id=t.field_id), (SELECT name FROM features WHERE id=t.feature_id)))"
	}
	if e.table == "activities" || e.table == "schedules" {
		return "(" + rowJSON + ") || jsonb_build_object('group_name', (SELECT name FROM animal_groups WHERE id=t.animal_group_id))"
	}
	if e.table == "production_records" {
		return "(" + rowJSON + ") || jsonb_build_object('animal_tag', (SELECT tag FROM animals WHERE id=t.animal_id)," +
			" 'group_name', (SELECT name FROM animal_groups WHERE id=t.group_id), 'lot_code', (SELECT code FROM lots WHERE id=t.lot_id))"
	}
	return rowJSON
}

func validation(fields map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: fields}
}

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return id, httpx.ErrNotFound
	}
	return id, nil
}

// where returns the access filter for table rows aliased t: member scope (farm/block/
// field) and, for visibility=assigned, only rows assigned to or created by me.
// Crop batches are reference data for scoped members: visible when the farm or one of
// the batch's areas is in scope.
func where(a *perm.Access, e *entity, read bool, next int) (string, []any) {
	parts := []string{}
	var args []any
	if a != nil && !a.IsOwner && a.Scope != nil {
		s := a.Scope
		if e.table == "crop_batches" && read {
			args = append(args, nonNil(s.Farms), nonNil(s.Blocks), nonNil(s.Fields))
			parts = append(parts, "(t.farm_id = ANY("+ph(next)+") OR EXISTS (SELECT 1 FROM batch_areas ba WHERE ba.batch_id=t.id AND ba.deleted_at IS NULL AND (ba.block_id = ANY("+ph(next+1)+") OR ba.field_id = ANY("+ph(next+2)+"))))")
		} else {
			cols := perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"}
			if e.maxLevel == "farm" {
				cols = perm.ScopeCols{Farm: "t.farm_id"}
			}
			sql, sargs := perm.ScopeSQL(a, cols, next)
			if sql != "" {
				parts, args = append(parts, sql), append(args, sargs...)
			}
		}
	}
	if a != nil && !a.IsOwner && a.Visibility == "assigned" && len(e.owners) > 0 {
		args = append(args, a.UserID)
		var or []string
		for _, o := range e.owners {
			or = append(or, "t."+o+" = "+ph(next+len(args)-1))
		}
		parts = append(parts, "("+strings.Join(or, " OR ")+")")
	}
	if len(parts) == 0 {
		return "TRUE", nil
	}
	return strings.Join(parts, " AND "), args
}

func nonNil(ids []uuid.UUID) []uuid.UUID {
	if ids == nil {
		return []uuid.UUID{}
	}
	return ids
}

func (m *Module) fetch(c fiber.Ctx, q db.Querier, e *entity, id uuid.UUID, read bool) (json.RawMessage, error) {
	sc, sargs := where(perm.FromCtx(c), e, read, 3)
	var out json.RawMessage
	err := q.QueryRow(c, `SELECT `+e.rowExpr()+` FROM `+e.table+` t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return out, err
}

func (m *Module) list(e *entity) fiber.Handler {
	spec := listquery.Spec{Filters: map[string]listquery.Field{}, Sorts: map[string]listquery.Field{}, DefaultSort: e.defSort, IDColumn: "t.id"}
	if e.search {
		spec.SearchColumn, spec.FuzzyColumn = "t.search", e.fuzzy
	}
	for k, s := range e.sorts {
		spec.Sorts[k] = listquery.Field{Column: s.expr, Type: []listquery.Type{listquery.Text, listquery.Time, listquery.Int}[s.kind]}
	}
	for k, f := range e.filters {
		spec.Filters[k] = listquery.Field{Column: f.col,
			Type: []listquery.Type{listquery.Text, listquery.UUID, listquery.Time, listquery.Bool, listquery.Int, listquery.UUIDArray}[f.kind]}
	}
	type row struct {
		J    json.RawMessage
		Sort any
		ID   uuid.UUID
	}
	return func(c fiber.Ctx) error {
		q, err := listquery.Parse(c.Query, spec)
		if err != nil {
			return httpx.Err(400, "invalid_query", err.Error())
		}
		a := perm.FromCtx(c)
		org := httpx.OrgID(c)
		args := []any{org}
		cond := "t.org_id = $1 AND t.deleted_at IS NULL"
		sc, sargs := where(a, e, true, 2)
		cond += " AND " + sc
		args = append(args, sargs...)
		if e.table == "crop_batches" && c.Query("filter[field_id]") != "" {
			fid, err := uuid.Parse(c.Query("filter[field_id]"))
			if err != nil {
				return httpx.Err(400, "invalid_query", "filter field_id: invalid uuid")
			}
			args = append(args, fid)
			cond += " AND EXISTS (SELECT 1 FROM batch_areas ba WHERE ba.batch_id=t.id AND ba.deleted_at IS NULL AND ba.field_id=" + ph(len(args)) + ")"
		}
		if e.table == "activities" {
			switch c.Query("overdue") {
			case "true", "1":
				cond += " AND t.status IN ('todo','in_progress','blocked') AND t.due_at < now()"
			case "", "false", "0":
			default:
				return httpx.Err(400, "invalid_query", "overdue must be true or false")
			}
		}
		sql, qargs := q.SQL("SELECT "+e.rowExpr()+", "+q.SortColumn()+", t.id FROM "+e.table+" t", cond, args...)
		rows, err := m.d.DB.Query(c, sql, qargs...)
		if err != nil {
			return err
		}
		items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var x row
			return x, r.Scan(&x.J, &x.Sort, &x.ID)
		})
		if err != nil {
			return err
		}
		p := listquery.MakePage(q, items, func(x row) (any, string) { return x.Sort, x.ID.String() })
		out := listquery.Page[json.RawMessage]{Items: make([]json.RawMessage, len(p.Items)), NextCursor: p.NextCursor, HasMore: p.HasMore}
		for i, x := range p.Items {
			out.Items[i] = x.J
		}
		return c.JSON(out)
	}
}

func (m *Module) get(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		j, err := m.fetch(c, m.d.DB, e, id, true)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		return c.Send(j)
	}
}

// values checks every provided key against the spec and returns column → value.
func (m *Module) values(c fiber.Ctx, q db.Querier, e *entity, in map[string]json.RawMessage, creating bool) (map[string]any, error) {
	out := map[string]any{}
	fields := map[string]string{}
	for k, raw := range in {
		if k == "version" || k == "id" || k == "device_time" || (e.parent != "" && k == e.parent) {
			continue
		}
		if slices.Contains(placeCols, k) {
			if !creating {
				fields[k] = "immutable"
			}
			continue
		}
		cl, ok := e.col(k)
		if !ok {
			fields[k] = "unknown"
			continue
		}
		v, bad, err := decode(c, q, httpx.OrgID(c), cl, raw)
		if err != nil {
			return nil, err
		}
		if bad != "" {
			fields[k] = bad
			continue
		}
		out[k] = v
	}
	if len(fields) > 0 {
		return nil, validation(fields)
	}
	return out, nil
}

var levels = []string{"farm", "block", "field", "plot", "plant"}

type place struct{ Farm, Block, Field, Plot, Plant *uuid.UUID }

func (p place) args() []any { return []any{p.Farm, p.Block, p.Field, p.Plot, p.Plant} }

// resolvePlace reads the most specific place id from the body, checks that it is in the
// org and in the member's (write) scope, and returns it with its ancestors.
func (m *Module) resolvePlace(c fiber.Ctx, q db.Querier, e *entity, in map[string]json.RawMessage) (place, bool, error) {
	var p place
	maxI := slices.Index(levels, e.maxLevel)
	level, key := -1, ""
	var id uuid.UUID
	for i := len(levels) - 1; i >= 0; i-- {
		k := levels[i] + "_id"
		raw, ok := in[k]
		if !ok || string(raw) == "null" {
			continue
		}
		if i > maxI {
			return p, false, validation(map[string]string{k: "not_allowed"})
		}
		if json.Unmarshal(raw, &id) != nil {
			return p, false, validation(map[string]string{k: "invalid"})
		}
		level, key = i, k
		break
	}
	if level < 0 {
		return p, false, nil
	}
	if need := slices.Index(levels, e.target); e.target != "" && level < need {
		return p, false, validation(map[string]string{e.target + "_id": "required"})
	}
	table := []string{"farms", "blocks", "fields", "plots", "plants"}[level]
	sel := map[string]string{
		"farms":  "t.id, NULL::uuid, NULL::uuid, NULL::uuid, NULL::uuid",
		"blocks": "t.farm_id, t.id, NULL::uuid, NULL::uuid, NULL::uuid",
		"fields": "t.farm_id, t.block_id, t.id, NULL::uuid, NULL::uuid",
		"plots":  "t.farm_id, t.block_id, t.field_id, t.id, NULL::uuid",
		"plants": "t.farm_id, t.block_id, t.field_id, t.plot_id, t.id",
	}[table]
	cols := perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"}
	switch table {
	case "farms":
		cols = perm.ScopeCols{Farm: "t.id"}
	case "blocks":
		cols = perm.ScopeCols{Farm: "t.farm_id", Block: "t.id"}
	case "fields":
		cols = perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.id"}
	}
	sc, sargs := perm.ScopeSQL(perm.FromCtx(c), cols, 3)
	if sc == "" {
		sc = "TRUE"
	}
	err := q.QueryRow(c, `SELECT `+sel+` FROM `+table+` t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&p.Farm, &p.Block, &p.Field, &p.Plot, &p.Plant)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, false, validation(map[string]string{key: "invalid"})
	}
	return p, true, err
}

// orgToday is the org's local date (country time zone).
func orgToday(c fiber.Ctx, q db.Querier, org uuid.UUID) (string, error) {
	var d string
	err := q.QueryRow(c, `SELECT to_char((now() AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD')
		FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`, org).Scan(&d)
	return d, err
}

func deviceTime(in map[string]json.RawMessage) *time.Time {
	var t time.Time
	if raw, ok := in["device_time"]; ok && json.Unmarshal(raw, &t) == nil && !t.IsZero() {
		return &t
	}
	return nil
}

// checkAssign: assigning work to someone else needs tasks_assign.<action>.
func checkAssign(a *perm.Access, vals map[string]any, action string) error {
	v, ok := vals["assignee_id"]
	if !ok || v == nil {
		return nil
	}
	if v.(uuid.UUID) != a.UserID && !a.Can("tasks_assign."+action) {
		return perm.ErrDenied
	}
	return nil
}

// deriveBatch picks the crop batch growing on the target (plot area first, then field),
// newest first, when the client did not name one.
func deriveBatch(c fiber.Ctx, q db.Querier, org uuid.UUID, p place) (*uuid.UUID, error) {
	if p.Field == nil {
		return nil, nil
	}
	var id uuid.UUID
	err := q.QueryRow(c, `SELECT b.id FROM batch_areas ba JOIN crop_batches b ON b.id=ba.batch_id
		WHERE ba.org_id=$1 AND ba.field_id=$2 AND ($3::uuid IS NULL OR ba.plot_id IS NULL OR ba.plot_id=$3)
		  AND ba.deleted_at IS NULL AND b.deleted_at IS NULL AND b.status IN ('planned','active','harvesting')
		ORDER BY (ba.plot_id IS NOT NULL) DESC, b.start_date DESC LIMIT 1`, org, *p.Field, p.Plot).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &id, err
}

func (m *Module) create(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in map[string]json.RawMessage
		if err := c.Bind().Body(&in); err != nil || in == nil {
			return httpx.Err(400, "bad_request", "Malformed request body")
		}
		a := perm.FromCtx(c)
		org, by := httpx.OrgID(c), httpx.UserID(c)
		lines := takeLines(e, in)
		tx, err := m.d.DB.Begin(c)
		if err != nil {
			return err
		}
		defer tx.Rollback(c)

		cols := []string{"org_id", "created_by", "updated_by"}
		args := []any{org, by, by}
		var batchFarm *uuid.UUID
		if e.parent != "" {
			var pid uuid.UUID
			if raw, ok := in[e.parent]; !ok || json.Unmarshal(raw, &pid) != nil {
				return validation(map[string]string{e.parent: "required"})
			}
			if _, err := m.fetch(c, tx, entities["crop_batches"], pid, true); err != nil {
				return validation(map[string]string{e.parent: "invalid"})
			}
			if err := tx.QueryRow(c, `SELECT farm_id FROM crop_batches WHERE id=$1`, pid).Scan(&batchFarm); err != nil {
				return err
			}
			cols, args = append(cols, e.parent), append(args, pid)
		}
		if e.table == "grazing_moves" {
			if err := grazingPlace(in); err != nil {
				return err
			}
		}
		if isLivestock(e) || e.table == "activities" || e.table == "schedules" {
			if err := livestockFarm(c, tx, e, in); err != nil {
				return err
			}
		}
		p, ok, err := m.resolvePlace(c, tx, e, in)
		if err != nil {
			return err
		}
		if !ok {
			if e.target != "" || batchFarm == nil {
				return validation(map[string]string{e.target + "_id": "required"})
			}
			p.Farm = batchFarm
		}
		if batchFarm != nil && *p.Farm != *batchFarm {
			return validation(map[string]string{"farm_id": "not_batch_farm"})
		}
		if e.table == "crop_batches" && a.Scope != nil && !a.IsOwner && !slices.Contains(a.Scope.Farms, *p.Farm) {
			return perm.ErrDenied // a batch spans a farm: needs the farm in scope
		}
		pcols := placeCols
		if e.maxLevel == "farm" {
			pcols = placeCols[:1]
		} else if e.table == "batch_areas" {
			pcols = placeCols[:4]
		} else if e.table == "grazing_moves" {
			pcols = placeCols[:3]
		}
		for i, pc := range pcols {
			cols, args = append(cols, pc), append(args, p.args()[i])
		}
		if raw, ok := in["id"]; ok { // client id (uuidv7, offline create)
			var id uuid.UUID
			if json.Unmarshal(raw, &id) != nil || id == uuid.Nil {
				return validation(map[string]string{"id": "invalid"})
			}
			cols, args = append(cols, "id"), append(args, id)
		}
		if dt := deviceTime(in); dt != nil && e.table != "batch_areas" {
			cols, args = append(cols, "device_time"), append(args, *dt)
		}
		vals, err := m.values(c, tx, e, in, true)
		if err != nil {
			return err
		}
		var feedType uuid.UUID
		if _, typed := vals["type"]; !typed && vals["animal_group_id"] != nil && (e.table == "activities" || e.table == "schedules") {
			if err := tx.QueryRow(c, `SELECT id FROM lookup_values WHERE list_key='activity_type' AND code='feeding'`).Scan(&feedType); err != nil {
				return err
			}
			vals["type"] = feedType // feed given / a ration (M12-B4)
		}
		missing := map[string]string{}
		for _, r := range e.required {
			if v, ok := vals[r]; !ok || v == nil || v == "" {
				missing[r] = "required"
			}
		}
		if len(missing) > 0 {
			return validation(missing)
		}
		if e.todayCol != "" {
			if _, ok := vals[e.todayCol]; !ok {
				if vals[e.todayCol], err = orgToday(c, tx, org); err != nil {
					return err
				}
			}
		}
		switch e.table {
		case "crop_batches":
			if _, ok := vals["year"]; !ok {
				y, _ := strconv.Atoi(vals["start_date"].(string)[:4])
				vals["year"] = y
			}
		case "activities", "schedules":
			if _, ok := vals["assignee_id"]; !ok {
				vals["assignee_id"] = by // RULES §3: me as assignee by default
			}
			if err := checkAssign(a, vals, "create"); err != nil {
				return err
			}
		}
		if e.table == "activities" || e.table == "observations" {
			if _, ok := vals["crop_batch_id"]; !ok {
				if vals["crop_batch_id"], err = deriveBatch(c, tx, org, p); err != nil {
					return err
				}
			}
		}
		if e.table == "activities" {
			if st, _ := vals["status"].(string); st == "done" {
				if _, ok := vals["done_at"]; !ok {
					vals["done_at"] = time.Now()
				}
			}
		}
		if isLivestock(e) {
			if _, err := checkLivestock(c, tx, e, nil, *p.Farm, vals, "active"); err != nil {
				return err
			}
		}
		if e.table == "activities" || e.table == "schedules" {
			if err := checkGroupFarm(c, tx, vals, *p.Farm); err != nil {
				return err
			}
		}
		for _, cl := range e.cols {
			if v, ok := vals[cl.name]; ok {
				cols, args = append(cols, cl.name), append(args, v)
			}
		}
		phs := make([]string, len(args))
		for i := range args {
			phs[i] = ph(i + 1)
		}
		var id uuid.UUID
		err = tx.QueryRow(c, `INSERT INTO `+e.table+`(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`) RETURNING id`, args...).Scan(&id)
		if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
			return httpx.Err(409, "already_exists", "This record already exists")
		}
		if err != nil {
			return err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: e.table, EntityID: id, Op: "create", By: by,
			Diff: vals, DeviceTime: deviceTime(in)}); err != nil {
			return err
		}
		if e.table == "schedules" {
			if err := generate(c, tx, &id); err != nil {
				return err
			}
		}
		if e.table == "animal_events" {
			if err := afterEvent(c, tx, org, by, id, nil); err != nil {
				return err
			}
		}
		if e.table == "production_records" {
			if err := afterProduction(c, tx, org, by, id); err != nil {
				return err
			}
		}
		if e.table == "activities" {
			if err := m.applyLines(c, tx, org, by, id, *p.Farm, lines); err != nil {
				return err
			}
			if err := afterActivity(c, tx, a, org, id, true); err != nil {
				return err
			}
		}
		j, err := m.fetch(c, tx, e, id, true)
		if err != nil {
			return err
		}
		if err := tx.Commit(c); err != nil {
			return err
		}
		c.Status(201).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		return c.Send(j)
	}
}

func (m *Module) update(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		var in map[string]json.RawMessage
		if err := c.Bind().Body(&in); err != nil || in == nil {
			return httpx.Err(400, "bad_request", "Malformed request body")
		}
		var version int
		if raw, ok := in["version"]; !ok || json.Unmarshal(raw, &version) != nil {
			return validation(map[string]string{"version": "required"})
		}
		a := perm.FromCtx(c)
		org, by := httpx.OrgID(c), httpx.UserID(c)
		lines := takeLines(e, in)
		tx, err := m.d.DB.Begin(c)
		if err != nil {
			return err
		}
		defer tx.Rollback(c)
		cur, err := m.fetch(c, tx, e, id, false)
		if err != nil {
			return err
		}
		var meta struct {
			Version int       `json:"version"`
			Status  string    `json:"status"`
			FarmID  uuid.UUID `json:"farm_id"`
		}
		_ = json.Unmarshal(cur, &meta)
		if meta.Version != version {
			return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": cur})
		}
		vals, err := m.values(c, tx, e, in, false)
		if err != nil {
			return err
		}
		for _, r := range e.required {
			if v, ok := vals[r]; ok && (v == nil || v == "") {
				return validation(map[string]string{r: "required"})
			}
		}
		if e.table == "activities" || e.table == "schedules" {
			if err := checkAssign(a, vals, "edit"); err != nil {
				return err
			}
			if err := checkGroupFarm(c, tx, vals, meta.FarmID); err != nil {
				return err
			}
		}
		var oldEvent *eventRow
		if isLivestock(e) {
			if oldEvent, err = checkLivestock(c, tx, e, &id, meta.FarmID, vals, meta.Status); err != nil {
				return err
			}
		}
		if e.table == "activities" {
			if st, ok := vals["status"].(string); ok && st != meta.Status {
				if _, given := vals["done_at"]; !given {
					if st == "done" {
						vals["done_at"] = time.Now()
					} else {
						vals["done_at"] = nil
					}
				}
			}
		}
		sets := []string{"version = version + 1", "updated_by = $3"}
		args := []any{id, org, by}
		if dt := deviceTime(in); dt != nil && e.table != "batch_areas" {
			args = append(args, *dt)
			sets = append(sets, "device_time = "+ph(len(args)))
		}
		for _, cl := range e.cols {
			if v, ok := vals[cl.name]; ok {
				args = append(args, v)
				sets = append(sets, cl.name+" = "+ph(len(args)))
			}
		}
		if _, err := tx.Exec(c, `UPDATE `+e.table+` SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
			if strings.Contains(err.Error(), "SQLSTATE 23505") {
				return httpx.Err(409, "already_exists", "This record already exists")
			}
			return err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: e.table, EntityID: id, Op: "update", By: by,
			Diff: vals, DeviceTime: deviceTime(in)}); err != nil {
			return err
		}
		if e.table == "schedules" {
			if err := generate(c, tx, &id); err != nil {
				return err
			}
		}
		if e.table == "animal_events" {
			if err := afterEvent(c, tx, org, by, id, oldEvent); err != nil {
				return err
			}
		}
		if e.table == "production_records" {
			if err := afterProduction(c, tx, org, by, id); err != nil {
				return err
			}
		}
		if e.table == "activities" {
			if err := m.applyLines(c, tx, org, by, id, meta.FarmID, lines); err != nil {
				return err
			}
			_, chemChanged := vals["chem"]
			if err := afterActivity(c, tx, a, org, id, chemChanged); err != nil {
				return err
			}
		}
		j, err := m.fetch(c, tx, e, id, true)
		if err != nil {
			return err
		}
		if err := tx.Commit(c); err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		return c.Send(j)
	}
}

// delete soft-deletes the row (tombstone for sync) and its children.
func (m *Module) delete(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := idParam(c)
		if err != nil {
			return err
		}
		org, by := httpx.OrgID(c), httpx.UserID(c)
		tx, err := m.d.DB.Begin(c)
		if err != nil {
			return err
		}
		defer tx.Rollback(c)
		if _, err := m.fetch(c, tx, e, id, false); err != nil {
			return err
		}
		if e.table == "animal_groups" {
			if err := groupInUse(c, tx, id); err != nil {
				return err
			}
		}
		var oldEvent *eventRow
		if e.table == "animal_events" {
			if oldEvent, err = loadEvent(c, tx, id); err != nil {
				return err
			}
			if err := soldThroughSale(c, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(c, `UPDATE `+e.table+` SET deleted_at=now(), updated_by=$3, version=version+1 WHERE id=$1 AND org_id=$2`, id, org, by); err != nil {
			return err
		}
		for _, ch := range e.children {
			if _, err := tx.Exec(c, `UPDATE `+ch+` SET deleted_at=now(), updated_by=$3, version=version+1
				WHERE batch_id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org, by); err != nil {
				return err
			}
		}
		if e.table == "animal_events" {
			if err := afterEvent(c, tx, org, by, id, oldEvent); err != nil {
				return err
			}
		}
		if e.table == "production_records" {
			var k lotKey
			if err := tx.QueryRow(c, `SELECT farm_id, group_id, date::text, product FROM production_records WHERE id=$1`, id).
				Scan(&k.Farm, &k.Group, &k.Date, &k.Product); err != nil {
				return err
			}
			if err := syncDailyLot(c, tx, org, by, k, true); err != nil {
				return err
			}
		}
		if e.table == "activities" {
			if err := approvals.Cancel(c, tx, "activities", id); err != nil {
				return err
			}
			if err := syncLines(c, tx, org, by, id, true); err != nil { // wages of a deleted record are reversed
				return err
			}
			if err := stock.ReturnInputs(c, tx, org, id, by); err != nil { // issued inputs go back to stock
				return err
			}
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: e.table, EntityID: id, Op: "delete", By: by}); err != nil {
			return err
		}
		if err := tx.Commit(c); err != nil {
			return err
		}
		return c.SendStatus(204)
	}
}
