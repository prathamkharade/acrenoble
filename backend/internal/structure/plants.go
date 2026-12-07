package structure

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Grid size ceilings: one plot is rendered by one painter (RULES §7).
const (
	maxRows      = 2000
	maxPerRow    = 2000
	maxPlotCells = 200_000
	maxBulk      = 200_000
)

type plotRow struct {
	ID, FarmID, BlockID, FieldID uuid.UUID
	Name, Code                   string
	BlockName, BlockCode         string
	FieldName, FieldCode         string
	PlantsVersion                int
	Layout                       map[string]any
}

// loadPlot reads a plot (scope-checked; read=false requires write scope) with its ancestors' names.
func (m *Module) loadPlot(c fiber.Ctx, q db.Querier, id uuid.UUID, read bool, lock bool) (plotRow, error) {
	var p plotRow
	sc, sargs := scopeWhere(perm.FromCtx(c), "plots", read, 3)
	forUpdate := ""
	if lock {
		forUpdate = " FOR UPDATE OF t"
	}
	err := q.QueryRow(c, `SELECT t.id, t.farm_id, t.block_id, t.field_id, t.name, t.code, b.name, b.code, f.name, f.code,
			t.plants_version, t.layout
		FROM plots t JOIN blocks b ON b.id=t.block_id JOIN fields f ON f.id=t.field_id
		WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc+forUpdate,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).
		Scan(&p.ID, &p.FarmID, &p.BlockID, &p.FieldID, &p.Name, &p.Code, &p.BlockName, &p.BlockCode, &p.FieldName, &p.FieldCode,
			&p.PlantsVersion, &p.Layout)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, httpx.ErrNotFound
	}
	return p, err
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]+`)

// short makes a code part: the record's code, else its name squeezed to 6 characters.
func short(code, name string) string {
	if code != "" {
		return strings.ToUpper(nonAlnum.ReplaceAllString(code, ""))
	}
	s := strings.ToUpper(nonAlnum.ReplaceAllString(name, ""))
	if len(s) > 6 {
		s = s[:6]
	}
	if s == "" {
		s = "X"
	}
	return s
}

// CodePrefix is the plant code stem, e.g. B1-F2-P3 (plant code = prefix-R05-012).
func CodePrefix(blockCode, blockName, fieldCode, fieldName, plotCode, plotName string) string {
	return short(blockCode, blockName) + "-" + short(fieldCode, fieldName) + "-" + short(plotCode, plotName)
}

// PlantCode formats one plant code. Snake numbering counts even rows right-to-left.
func PlantCode(prefix string, row, pos, rowLen int, snake bool) string {
	n := pos
	if snake && row%2 == 0 {
		n = rowLen - pos + 1
	}
	return fmt.Sprintf("%s-R%02d-%03d", prefix, row, n)
}

type gridIn struct {
	Rows         int        `json:"rows" validate:"required,min=1,max=2000"`
	PerRow       int        `json:"per_row" validate:"required,min=1,max=2000"`
	RowLengths   []int      `json:"row_lengths" validate:"omitempty,max=2000,dive,min=0,max=2000"`
	RowSpacing   *float64   `json:"row_spacing" validate:"omitempty,gt=0,lt=1000"`
	PlantSpacing *float64   `json:"plant_spacing" validate:"omitempty,gt=0,lt=1000"`
	Stagger      bool       `json:"stagger"`
	Numbering    string     `json:"numbering" validate:"omitempty,oneof=ltr snake"`
	VarietyID    *uuid.UUID `json:"variety_id"`
	PlantedOn    *string    `json:"planted_on"`
}

// grid generates every plant of an empty plot (rows × per_row, optional per-row lengths).
func (m *Module) grid(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in gridIn
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.Numbering == "" {
		in.Numbering = "ltr"
	}
	lengths := make([]int, in.Rows)
	total := 0
	for r := range lengths {
		lengths[r] = in.PerRow
		if r < len(in.RowLengths) {
			lengths[r] = in.RowLengths[r]
		}
		total += lengths[r]
	}
	if total == 0 || total > maxPlotCells {
		return validation(map[string]string{"rows": "too_many_cells"})
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	p, err := m.loadPlot(c, tx, id, false, true)
	if err != nil {
		return err
	}
	if err := m.checkVariety(c, tx, in.VarietyID, "variety", "variety_id"); err != nil {
		return err
	}
	if in.PlantedOn != nil && !dateRe.MatchString(*in.PlantedOn) {
		return validation(map[string]string{"planted_on": "invalid"})
	}
	var exists bool
	if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM plants WHERE plot_id=$1 AND status<>'removed' AND deleted_at IS NULL)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return httpx.Err(409, "grid_exists", "This plot already has plants. Use bulk actions to change them.")
	}
	if err := checkPlants(c, tx, org, total); err != nil {
		return err
	}
	prefix := CodePrefix(p.BlockCode, p.BlockName, p.FieldCode, p.FieldName, p.Code, p.Name)
	snake := in.Numbering == "snake"
	// One set-based INSERT: 50k plants in a single statement.
	_, err = tx.Exec(c, `INSERT INTO plants(org_id, farm_id, block_id, field_id, plot_id, row_no, pos_no, code, variety_id, planted_on, created_by, updated_by)
		SELECT $1, $2, $3, $4, $5, r.n, pos,
			$6 || '-R' || lpad(r.n::text, 2, '0') || '-' ||
				lpad((CASE WHEN $7 AND r.n % 2 = 0 THEN r.len - pos + 1 ELSE pos END)::text, 3, '0'),
			$8, $9::date, $10, $10
		FROM unnest($11::int[]) WITH ORDINALITY AS r(len, n), generate_series(1, r.len) AS pos`,
		org, p.FarmID, p.BlockID, p.FieldID, id, prefix, snake, in.VarietyID, in.PlantedOn, by, lengths)
	if err != nil {
		return err
	}
	layout := map[string]any{"rows": in.Rows, "per_row": in.PerRow, "row_lengths": lengths, "stagger": in.Stagger,
		"numbering": in.Numbering, "code_prefix": prefix, "row_spacing": in.RowSpacing, "plant_spacing": in.PlantSpacing}
	lj, _ := json.Marshal(layout)
	if _, err := tx.Exec(c, `UPDATE plots SET layout=$2, tracking='plant', plants_version=plants_version+1, version=version+1, updated_by=$3
		WHERE id=$1`, id, lj, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "plots", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"grid": layout, "plants": total}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"plot_id": id, "plants": total, "layout": layout})
}

// checkVariety verifies a catalogue id the org may use (approved or its own private/pending).
func (m *Module) checkVariety(c fiber.Ctx, q db.Querier, id *uuid.UUID, kind, field string) error {
	if id == nil {
		return nil
	}
	var ok bool
	if err := q.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM catalog_items WHERE id=$1 AND kind = ANY($3)
		AND (status='approved' OR (origin_org_id=$2 AND status IN ('private','pending'))))`,
		*id, httpx.OrgID(c), []string{kind, "crop"}).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return validation(map[string]string{field: "invalid"})
	}
	return nil
}

// Packed is a plot's plants as parallel arrays (RULES §8): one entry per occupied cell.
// kind: 0 tree, 1 vacant, 2 blocked · status: 0 alive, 1 sick, 2 dead · health: -1 unknown, 0–4 ·
// variety: index into Varieties, -1 none. Codes are prefix-Rrr-ppp (see layout.numbering).
type Packed struct {
	PlotID        uuid.UUID      `json:"plot_id"`
	PlantsVersion int            `json:"plants_version"`
	Layout        map[string]any `json:"layout"`
	IDs           []uuid.UUID    `json:"ids"`
	Row           []int32        `json:"row"`
	Pos           []int32        `json:"pos"`
	Kind          []int8         `json:"kind"`
	Status        []int8         `json:"status"`
	Health        []int8         `json:"health"`
	Variety       []int32        `json:"variety"`
	Varieties     []uuid.UUID    `json:"varieties"`
	Flagged       []int32        `json:"flagged"` // indexes of plants with any flag
}

var kindIdx = map[string]int8{"tree": 0, "vacant": 1, "blocked": 2}
var statusIdx = map[string]int8{"alive": 0, "sick": 1, "dead": 2}

// packed serves the grid with an ETag (plants_version); unchanged plots answer 304.
func (m *Module) packed(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	p, err := m.loadPlot(c, m.d.DB, id, true, false)
	if err != nil {
		return err
	}
	etag := fmt.Sprintf(`"pv-%s-%d"`, id, p.PlantsVersion)
	c.Set(fiber.HeaderETag, etag)
	c.Set(fiber.HeaderCacheControl, "private, no-cache")
	if c.Get(fiber.HeaderIfNoneMatch) == etag {
		return c.SendStatus(304)
	}
	rows, err := m.d.DB.Query(c, `SELECT id, row_no, pos_no, kind, status, coalesce(health, -1), variety_id, cardinality(flags) > 0
		FROM plants WHERE plot_id=$1 AND org_id=$2 AND status<>'removed' AND deleted_at IS NULL ORDER BY row_no, pos_no`, id, httpx.OrgID(c))
	if err != nil {
		return err
	}
	defer rows.Close()
	out := Packed{PlotID: id, PlantsVersion: p.PlantsVersion, Layout: p.Layout, IDs: []uuid.UUID{}, Row: []int32{}, Pos: []int32{},
		Kind: []int8{}, Status: []int8{}, Health: []int8{}, Variety: []int32{}, Varieties: []uuid.UUID{}, Flagged: []int32{}}
	vIdx := map[uuid.UUID]int32{}
	for rows.Next() {
		var (
			pid          uuid.UUID
			r, pos       int32
			kind, status string
			health       int16
			variety      *uuid.UUID
			flagged      bool
		)
		if err := rows.Scan(&pid, &r, &pos, &kind, &status, &health, &variety, &flagged); err != nil {
			return err
		}
		v := int32(-1)
		if variety != nil {
			i, ok := vIdx[*variety]
			if !ok {
				i = int32(len(out.Varieties))
				vIdx[*variety] = i
				out.Varieties = append(out.Varieties, *variety)
			}
			v = i
		}
		if flagged {
			out.Flagged = append(out.Flagged, int32(len(out.IDs)))
		}
		out.IDs = append(out.IDs, pid)
		out.Row = append(out.Row, r)
		out.Pos = append(out.Pos, pos)
		out.Kind = append(out.Kind, kindIdx[kind])
		out.Status = append(out.Status, statusIdx[status])
		out.Health = append(out.Health, int8(health))
		out.Variety = append(out.Variety, v)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return c.JSON(out)
}

type bulkIn struct {
	IDs           []uuid.UUID `json:"ids" validate:"required,min=1,max=200000"`
	Action        string      `json:"action" validate:"required,oneof=vacant blocked dead removed alive sick replant set_variety set_planted"`
	BlockedReason *uuid.UUID  `json:"blocked_reason"`
	VarietyID     *uuid.UUID  `json:"variety_id"`
	PlantedOn     *string     `json:"planted_on"`
	DeviceTime    *time.Time  `json:"device_time"`
}

// bulk applies one action to selected plants of a plot. "removed" and "replant" end the
// old plant (status removed, history kept) and put a new row at the same position linked
// by prev_plant_id: a vacant placeholder after removal, a live tree after replanting.
func (m *Module) bulk(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in bulkIn
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := m.loadPlot(c, tx, id, false, true); err != nil {
		return err
	}
	if in.PlantedOn != nil && !dateRe.MatchString(*in.PlantedOn) {
		return validation(map[string]string{"planted_on": "invalid"})
	}
	if err := m.checkVariety(c, tx, in.VarietyID, "variety", "variety_id"); err != nil {
		return err
	}
	const where = ` WHERE plot_id=$1 AND org_id=$2 AND id = ANY($3) AND status<>'removed' AND deleted_at IS NULL`
	base := []any{id, org, in.IDs, by}
	var n int64
	exec := func(set string, extra ...any) error {
		tag, err := tx.Exec(c, `UPDATE plants SET `+set+`, version=version+1, updated_by=$4, device_time=coalesce(`+ph(5+len(extra))+`, device_time)`+where,
			append(append(base, extra...), in.DeviceTime)...)
		n = tag.RowsAffected()
		return err
	}
	switch in.Action {
	case "vacant":
		err = exec("kind='vacant', blocked_reason=NULL")
	case "blocked":
		if in.BlockedReason != nil {
			if _, bad, derr := decode(c, tx, org, uuid.Nil, col{"blocked_reason", tLookup, "blocked_reason", 0}, mustJSON(in.BlockedReason)); derr != nil || bad != "" {
				if derr != nil {
					return derr
				}
				return validation(map[string]string{"blocked_reason": bad})
			}
		}
		err = exec("kind='blocked', blocked_reason=$5", in.BlockedReason)
	case "dead", "alive", "sick":
		err = exec("status='" + in.Action + "'") // value from the validated oneof, not free text
	case "set_variety":
		if in.VarietyID == nil {
			return validation(map[string]string{"variety_id": "required"})
		}
		err = exec("variety_id=$5", in.VarietyID)
	case "set_planted":
		if in.PlantedOn == nil {
			return validation(map[string]string{"planted_on": "required"})
		}
		err = exec("planted_on=$5::date", in.PlantedOn)
	case "removed", "replant":
		n, err = replace(c, tx, in, id, org, by)
	}
	if err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE plots SET plants_version=plants_version+1 WHERE id=$1`, id); err != nil {
		return err
	}
	diff := map[string]any{"bulk": in.Action, "count": n}
	if len(in.IDs) <= 500 {
		diff["plant_ids"] = in.IDs
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "plots", EntityID: id, Op: "update", By: by,
		Diff: diff, DeviceTime: in.DeviceTime}); err != nil {
		return err
	}
	var pv int
	if err := tx.QueryRow(c, `SELECT plants_version FROM plots WHERE id=$1`, id).Scan(&pv); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"changed": n, "plants_version": pv})
}

func replace(c fiber.Ctx, tx pgx.Tx, in bulkIn, plot, org, by uuid.UUID) (int64, error) {
	rows, err := tx.Query(c, `UPDATE plants SET status='removed', version=version+1, updated_by=$4
		WHERE plot_id=$1 AND org_id=$2 AND id = ANY($3) AND status<>'removed' AND deleted_at IS NULL RETURNING id`, plot, org, in.IDs, by)
	if err != nil {
		return 0, err
	}
	old, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return 0, err
	}
	kind, status := "vacant", "alive"
	if in.Action == "replant" {
		kind = "tree"
		if err := checkPlants(c, tx, org, len(old)); err != nil {
			return 0, err
		}
	}
	_, err = tx.Exec(c, `INSERT INTO plants(org_id, farm_id, block_id, field_id, plot_id, row_no, pos_no, code, kind, status,
			variety_id, rootstock_id, planted_on, prev_plant_id, created_by, updated_by, device_time)
		SELECT org_id, farm_id, block_id, field_id, plot_id, row_no, pos_no, code, $2, $3,
			CASE WHEN $2='tree' THEN coalesce($4, variety_id) END, CASE WHEN $2='tree' THEN rootstock_id END,
			CASE WHEN $2='tree' THEN coalesce($5::date, org_today(org_id)) END, id, $6, $6, $7
		FROM plants WHERE id = ANY($1)`, old, kind, status, in.VarietyID, in.PlantedOn, by, in.DeviceTime)
	return int64(len(old)), err
}

func mustJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

// ------------------------------------------------------------------ plant registry

var plantSpec = listquery.Spec{
	Filters: map[string]listquery.Field{
		"plot_id":    {Column: "t.plot_id", Type: listquery.UUID},
		"field_id":   {Column: "t.field_id", Type: listquery.UUID},
		"farm_id":    {Column: "t.farm_id", Type: listquery.UUID},
		"status":     {Column: "t.status", Type: listquery.Text},
		"kind":       {Column: "t.kind", Type: listquery.Text},
		"variety_id": {Column: "t.variety_id", Type: listquery.UUID},
		"health":     {Column: "t.health", Type: listquery.Int},
		"row_no":     {Column: "t.row_no", Type: listquery.Int},
		"flags":      {Column: "t.flags", Type: listquery.TextArray},
	},
	Sorts: map[string]listquery.Field{
		"code":       {Column: "t.code", Type: listquery.Text},
		"created_at": {Column: "t.created_at", Type: listquery.Time},
	},
	DefaultSort:  "code",
	SearchColumn: "to_tsvector('simple', t.code)",
	FuzzyColumn:  "t.code",
	IDColumn:     "t.id",
}

// listPlants is the registry search (code, status, variety…). Removed plants are
// included only with filter[status]=removed.
func (m *Module) listPlants(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, plantSpec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	sc, sargs := scopeWhere(perm.FromCtx(c), "plants", true, 2)
	base := "t.org_id = $1 AND t.deleted_at IS NULL AND " + sc
	if c.Query("filter[status]") != "removed" {
		base += " AND t.status <> 'removed'"
	}
	sql, args := q.SQL("SELECT "+rowJSON+", "+q.SortColumn()+", t.id FROM plants t", base, append([]any{httpx.OrgID(c)}, sargs...)...)
	rows, err := m.d.DB.Query(c, sql, args...)
	if err != nil {
		return err
	}
	type row struct {
		J    json.RawMessage
		Sort any
		ID   uuid.UUID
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

// getPlant returns the plant and its replacement chain (oldest last).
func (m *Module) getPlant(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	j, err := m.fetchPlant(c, m.d.DB, id, true)
	if err != nil {
		return err
	}
	var chain json.RawMessage
	if err := m.d.DB.QueryRow(c, `WITH RECURSIVE ch AS (
			SELECT p.*, 1 AS depth FROM plants p WHERE p.id = (SELECT prev_plant_id FROM plants WHERE id=$1) AND p.org_id=$2
			UNION ALL SELECT p.*, ch.depth+1 FROM plants p JOIN ch ON p.id = ch.prev_plant_id WHERE ch.depth < 50)
		SELECT coalesce(jsonb_agg(jsonb_build_object('id', id, 'kind', kind, 'status', status, 'planted_on', planted_on,
			'variety_id', variety_id, 'updated_at', updated_at) ORDER BY depth), '[]') FROM ch`, id, httpx.OrgID(c)).Scan(&chain); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"plant": j, "previous": chain})
}

func (m *Module) fetchPlant(c fiber.Ctx, q db.Querier, id uuid.UUID, read bool) (json.RawMessage, error) {
	sc, sargs := scopeWhere(perm.FromCtx(c), "plants", read, 3)
	var out json.RawMessage
	err := q.QueryRow(c, `SELECT `+rowJSON+` FROM plants t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	return out, err
}

type plantIn struct {
	Version     int        `json:"version" validate:"required"`
	Status      *string    `json:"status" validate:"omitempty,oneof=alive sick dead"`
	Health      *int       `json:"health" validate:"omitempty,min=0,max=4"`
	VarietyID   *uuid.UUID `json:"variety_id"`
	RootstockID *uuid.UUID `json:"rootstock_id"`
	PlantedOn   *string    `json:"planted_on"`
	Flags       *[]string  `json:"flags" validate:"omitempty,max=10,dive,min=1,max=30"`
	Notes       *string    `json:"notes" validate:"omitempty,max=4000"`
	DeviceTime  *time.Time `json:"device_time"`
}

// updatePlant edits one plant (version → 409). Position, code and kind change only through grid/bulk.
func (m *Module) updatePlant(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in plantIn
	if err := httpx.Bind(c, &in); err != nil {
		return err
	}
	if in.PlantedOn != nil && !dateRe.MatchString(*in.PlantedOn) {
		return validation(map[string]string{"planted_on": "invalid"})
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	cur, err := m.fetchPlant(c, tx, id, false)
	if err != nil {
		return err
	}
	var meta struct {
		Version int       `json:"version"`
		PlotID  uuid.UUID `json:"plot_id"`
		Status  string    `json:"status"`
	}
	_ = json.Unmarshal(cur, &meta)
	if meta.Version != in.Version {
		return c.Status(409).JSON(fiber.Map{"error": httpx.ErrConflict, "current": cur})
	}
	if meta.Status == "removed" {
		return httpx.Err(409, "plant_removed", "This plant was removed; edit the plant now at its position")
	}
	if err := m.checkVariety(c, tx, in.VarietyID, "variety", "variety_id"); err != nil {
		return err
	}
	if err := m.checkVariety(c, tx, in.RootstockID, "rootstock", "rootstock_id"); err != nil {
		return err
	}
	_, err = tx.Exec(c, `UPDATE plants SET status=coalesce($3,status), health=coalesce($4,health), variety_id=coalesce($5,variety_id),
			rootstock_id=coalesce($6,rootstock_id), planted_on=coalesce($7::date,planted_on), flags=coalesce($8,flags),
			notes=coalesce($9,notes), device_time=coalesce($10,device_time), updated_by=$11, version=version+1
		WHERE id=$1 AND org_id=$2`, id, org, in.Status, in.Health, in.VarietyID, in.RootstockID, in.PlantedOn, in.Flags, in.Notes, in.DeviceTime, by)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE plots SET plants_version=plants_version+1 WHERE id=$1`, meta.PlotID); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "plants", EntityID: id, Op: "update", By: by,
		Diff: diffOf(in), DeviceTime: in.DeviceTime}); err != nil {
		return err
	}
	j, err := m.fetchPlant(c, tx, id, true)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

func diffOf(v any) map[string]any {
	var m map[string]any
	_ = json.Unmarshal(mustJSON(v), &m)
	for k, x := range m {
		if x == nil || k == "version" || k == "device_time" {
			delete(m, k)
		}
	}
	return m
}

// plantStats: GET /v1/plots/:id/plant-stats — what the grid colours by (M10c-B6, TODO 15): harvest kg this
// calendar year per plant (needs harvest.view) and days since the last done task on the plant (needs
// activities.view; tasks via activity_places). Parallel arrays; plants without a value are left out.
func (m *Module) plantStats(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	if _, err := m.loadPlot(c, m.d.DB, id, true, false); err != nil {
		return err
	}
	org, a := httpx.OrgID(c), perm.FromCtx(c)
	type stat struct {
		ID   uuid.UUID `json:"-"`
		Kg   *float64  `json:"-"`
		Days *int      `json:"-"`
	}
	rows, err := m.d.DB.Query(c, `SELECT pl.id,
		CASE WHEN $3 THEN (SELECT sum(coalesce(ls.qty, l.qty)*u.to_base) FROM lot_sources ls JOIN lots l ON l.id=ls.lot_id
			JOIN units u ON u.code=l.unit WHERE ls.plant_id=pl.id AND ls.org_id=$2 AND l.deleted_at IS NULL
			AND cardinality(l.parent_ids)=0 AND u.kind='weight' AND extract(year FROM l.date)=extract(year FROM org_today($2))) END,
		CASE WHEN $4 THEN (SELECT org_today($2) - max((t.done_at AT TIME ZONE org_tz($2))::date) FROM activity_places ap
			JOIN activities t ON t.id=ap.activity_id WHERE ap.plant_id=pl.id AND ap.org_id=$2 AND t.status='done' AND t.deleted_at IS NULL) END
		FROM plants pl WHERE pl.plot_id=$1 AND pl.org_id=$2 AND pl.status<>'removed' AND pl.deleted_at IS NULL`,
		id, org, a.Can("harvest.view"), a.Can("activities.view"))
	if err != nil {
		return err
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stat])
	if err != nil {
		return err
	}
	out := fiber.Map{}
	ids, kg, days := []uuid.UUID{}, []*float64{}, []*int{}
	for _, s := range list {
		if s.Kg == nil && s.Days == nil {
			continue
		}
		ids, kg, days = append(ids, s.ID), append(kg, s.Kg), append(days, s.Days)
	}
	out["ids"], out["yield_kg"], out["days_since_done"] = ids, kg, days
	return c.JSON(out)
}
