// Package structure is the farm structure (DATA_MODEL.md §Farm structure, RULES §7):
// farms → blocks → fields → plots → plants, plus features (wells, buildings…), the
// map editor's layout document, the plot grid generator, bulk plant marking and the
// offline sync pack. Farms/blocks/fields/plots/features share one table-driven CRUD
// (specs in spec.go); every query filters org_id and the member's scope.
package structure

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

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

type Module struct{ d *kit.Deps }

// Register mounts every structure route. group(prefix) must return a router that
// already runs Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	for _, name := range []string{"farms", "blocks", "fields", "plots", "features"} {
		e := entities[name]
		r := group("/" + name)
		r.Get("/", perm.Require("structure.view"), m.list(e))
		r.Post("/", perm.Require("structure.create"), m.create(e))
		r.Get("/:id", perm.Require("structure.view"), m.get(e))
		r.Patch("/:id", perm.Require("structure.edit"), m.update(e))
		r.Delete("/:id", perm.Require("structure.delete"), m.delete(e))
		if name == "farms" {
			r.Get("/:id/layout", perm.Require("structure.view"), m.layout)
			r.Put("/:id/layout", perm.Require("structure.edit"), m.saveLayout)
		}
		if name == "plots" {
			r.Post("/:id/grid", perm.Require("plants.create"), m.grid)
			r.Get("/:id/plants", perm.Require("plants.view"), m.packed)
			r.Get("/:id/plant-stats", perm.Require("plants.view"), m.plantStats)
			r.Post("/:id/plants/bulk", perm.Require("plants.edit"), m.bulk)
		}
	}
	p := group("/plants")
	p.Get("/", perm.Require("plants.view"), m.listPlants)
	p.Get("/:id", perm.Require("plants.view"), m.getPlant)
	p.Patch("/:id", perm.Require("plants.edit"), m.updatePlant)
	group("/sync").Get("/", perm.Require("structure.view"), m.sync)
}

func ph(n int) string { return "$" + strconv.Itoa(n) }

// rowJSON is the API shape of any structure row: every column except internals.
const rowJSON = `to_jsonb(t) - 'search' - 'org_id'`

func validation(fields map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: fields}
}

// fetch returns one live row as JSON, scope-checked.
func (m *Module) fetch(c fiber.Ctx, q db.Querier, table string, id uuid.UUID, read bool) (json.RawMessage, error) {
	sc, sargs := scopeWhere(perm.FromCtx(c), table, read, 3)
	var out json.RawMessage
	err := q.QueryRow(c, `SELECT `+rowJSON+` FROM `+table+` t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return out, err
}

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return id, httpx.ErrNotFound
	}
	return id, nil
}

func (m *Module) list(e *entity) fiber.Handler {
	spec := listquery.Spec{
		Filters:      map[string]listquery.Field{},
		Sorts:        map[string]listquery.Field{},
		DefaultSort:  e.sorts[0],
		SearchColumn: "t.search",
		FuzzyColumn:  "t.name",
		IDColumn:     "t.id",
	}
	for _, s := range e.sorts {
		t := listquery.Text
		switch s {
		case "created_at":
			t = listquery.Time
		case "sort":
			t = listquery.Int
		}
		spec.Sorts[s] = listquery.Field{Column: "t." + s, Type: t}
	}
	for f, ft := range e.filters {
		t := listquery.UUID
		if ft == tText {
			t = listquery.Text
		}
		spec.Filters[f] = listquery.Field{Column: "t." + f, Type: t}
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
		sc, sargs := scopeWhere(perm.FromCtx(c), e.table, true, 2)
		sql, args := q.SQL("SELECT "+rowJSON+", "+q.SortColumn()+", t.id FROM "+e.table+" t",
			"t.org_id = $1 AND t.deleted_at IS NULL AND "+sc, append([]any{httpx.OrgID(c)}, sargs...)...)
		rows, err := m.d.DB.Query(c, sql, args...)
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
		j, err := m.fetch(c, m.d.DB, e.table, id, true)
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		return c.Send(j)
	}
}

// values checks every provided key against the spec and returns column → value.
func (m *Module) values(c fiber.Ctx, q db.Querier, e *entity, in map[string]json.RawMessage, farm uuid.UUID) (map[string]any, error) {
	out := map[string]any{}
	fields := map[string]string{}
	for k, raw := range in {
		if k == "version" || k == "id" || (e.parent != "" && k == e.parent) || k == "device_time" {
			continue
		}
		cl, ok := e.col(k)
		if !ok {
			fields[k] = "unknown"
			continue
		}
		v, bad, err := decode(c, q, httpx.OrgID(c), farm, cl, raw)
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

type parentRow struct {
	FarmID, BlockID, FieldID uuid.UUID
}

// loadParent returns the ancestor ids of a parent row the caller may write under.
func (m *Module) loadParent(c fiber.Ctx, q db.Querier, e *entity, id uuid.UUID) (parentRow, error) {
	var p parentRow
	sc, sargs := scopeWhere(perm.FromCtx(c), e.ptable, false, 3)
	sel := map[string]string{"farms": "t.id, NULL::uuid, NULL::uuid", "blocks": "t.farm_id, t.id, NULL::uuid", "fields": "t.farm_id, t.block_id, t.id"}[e.ptable]
	var b, f *uuid.UUID
	err := q.QueryRow(c, `SELECT `+sel+` FROM `+e.ptable+` t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&p.FarmID, &b, &f)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, validation(map[string]string{e.parent: "invalid"})
	}
	if b != nil {
		p.BlockID = *b
	}
	if f != nil {
		p.FieldID = *f
	}
	return p, err
}

func (m *Module) create(e *entity) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in map[string]json.RawMessage
		if err := c.Bind().Body(&in); err != nil || in == nil {
			return httpx.Err(400, "bad_request", "Malformed request body")
		}
		a := perm.FromCtx(c)
		org, by := httpx.OrgID(c), httpx.UserID(c)
		tx, err := m.d.DB.Begin(c)
		if err != nil {
			return err
		}
		defer tx.Rollback(c)

		cols := []string{"org_id", "created_by", "updated_by"}
		args := []any{org, by, by}
		var farm uuid.UUID
		if e.parent == "" {
			if a.Scope != nil && !a.IsOwner {
				return perm.ErrDenied // scoped members work inside existing farms only
			}
		} else {
			var pid uuid.UUID
			if raw, ok := in[e.parent]; !ok || json.Unmarshal(raw, &pid) != nil {
				return validation(map[string]string{e.parent: "required"})
			}
			p, err := m.loadParent(c, tx, e, pid)
			if err != nil {
				return err
			}
			farm = p.FarmID
			cols, args = append(cols, e.parent), append(args, pid)
			for _, inh := range e.inherit {
				cols = append(cols, inh)
				args = append(args, map[string]uuid.UUID{"farm_id": p.FarmID, "block_id": p.BlockID}[inh])
			}
		}
		// Explicit client id (uuidv7, offline create) is accepted once.
		if raw, ok := in["id"]; ok {
			var id uuid.UUID
			if json.Unmarshal(raw, &id) != nil || id == uuid.Nil {
				return validation(map[string]string{"id": "invalid"})
			}
			cols, args = append(cols, "id"), append(args, id)
		}
		vals, err := m.values(c, tx, e, in, farm)
		if err != nil {
			return err
		}
		missing := map[string]string{}
		for _, r := range e.required {
			if _, ok := vals[r]; !ok {
				missing[r] = "required"
			}
		}
		if len(missing) > 0 {
			return validation(missing)
		}
		for k, code := range e.defaults {
			if _, ok := vals[k]; !ok {
				cl, _ := e.col(k)
				if vals[k], err = lookupByCode(c, tx, cl.list, code); err != nil {
					return err
				}
			}
		}
		if e.table == "farms" {
			if err := checkArea(c, tx, org, uuid.Nil, vals["total_area_m2"]); err != nil {
				return err
			}
		}
		for _, cl := range e.cols { // fixed column order from the spec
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
		if isUnique(err) {
			return httpx.Err(409, "already_exists", "This record already exists")
		}
		if err != nil {
			return err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: e.table, EntityID: id, Op: "create", By: by,
			Diff: vals, DeviceTime: deviceTime(in)}); err != nil {
			return err
		}
		j, err := m.fetch(c, tx, e.table, id, true)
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

func deviceTime(in map[string]json.RawMessage) *time.Time {
	var t time.Time
	if raw, ok := in["device_time"]; ok && json.Unmarshal(raw, &t) == nil && !t.IsZero() {
		return &t
	}
	return nil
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
		org, by := httpx.OrgID(c), httpx.UserID(c)
		tx, err := m.d.DB.Begin(c)
		if err != nil {
			return err
		}
		defer tx.Rollback(c)
		cur, err := m.fetch(c, tx, e.table, id, false)
		if err != nil {
			return err
		}
		var meta struct {
			Version int       `json:"version"`
			FarmID  uuid.UUID `json:"farm_id"`
			ID      uuid.UUID `json:"id"`
		}
		_ = json.Unmarshal(cur, &meta)
		if meta.Version != version {
			return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": cur})
		}
		farm := meta.FarmID
		if e.table == "farms" {
			farm = meta.ID
		}
		vals, err := m.values(c, tx, e, in, farm)
		if err != nil {
			return err
		}
		if v, ok := vals["total_area_m2"]; ok && e.table == "farms" {
			if err := checkArea(c, tx, org, id, v); err != nil {
				return err
			}
		}
		sets := []string{"version = version + 1", "updated_by = $3"}
		args := []any{id, org, by}
		for _, cl := range e.cols {
			if v, ok := vals[cl.name]; ok {
				args = append(args, v)
				sets = append(sets, cl.name+" = "+ph(len(args)))
			}
		}
		if _, err := tx.Exec(c, `UPDATE `+e.table+` SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
			return err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: e.table, EntityID: id, Op: "update", By: by,
			Diff: vals, DeviceTime: deviceTime(in)}); err != nil {
			return err
		}
		j, err := m.fetch(c, tx, e.table, id, true)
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

// childCol is the column children use to point at a row of table.
var childCol = map[string]string{"farms": "farm_id", "blocks": "block_id", "fields": "field_id", "plots": "plot_id"}

// delete soft-deletes the row and everything under it (tombstones for sync).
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
		if _, err := m.fetch(c, tx, e.table, id, false); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE `+e.table+` SET deleted_at=now(), updated_by=$3, version=version+1 WHERE id=$1 AND org_id=$2`, id, org, by); err != nil {
			return err
		}
		for _, ch := range e.children {
			if _, err := tx.Exec(c, `UPDATE `+ch+` SET deleted_at=now(), updated_by=$3, version=version+1
				WHERE `+childCol[e.table]+`=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org, by); err != nil {
				return err
			}
		}
		if slices.Contains(e.children, "plants") || e.table == "plots" {
			// a plot bumps itself; a parent (field) bumps its plots. plots has no plot_id column (that was a 500 until B9).
			where := `id=$1`
			if e.table != "plots" {
				where = childCol[e.table] + `=$1`
			}
			if _, err := tx.Exec(c, `UPDATE plots SET plants_version=plants_version+1 WHERE org_id=$2 AND `+where, id, org); err != nil {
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

func isUnique(err error) bool {
	return err != nil && strings.Contains(err.Error(), "SQLSTATE 23505")
}
