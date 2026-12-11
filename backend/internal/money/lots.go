package money

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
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

// Harvest lots (DATA_MODEL.md §Harvest & sales). A lot is one picking of one grade with the
// places it came from (lot_sources: farm/block/field/plot/plant, ancestors derived). A lot
// cannot be recorded while a done spray's PHI runs on any of its places (same rule as a
// harvest activity, RULES §2). qty_left falls with sales, splits, processing and spoilage;
// every change appends a lot_move so the trace graph stays complete.

type sourceIn struct {
	FarmID  *uuid.UUID `json:"farm_id"`
	BlockID *uuid.UUID `json:"block_id"`
	FieldID *uuid.UUID `json:"field_id"`
	PlotID  *uuid.UUID `json:"plot_id"`
	PlantID *uuid.UUID `json:"plant_id"`
	Qty     *float64   `json:"qty"`
	Count   *int       `json:"count"`
}

type lotIn struct {
	ID          opt[uuid.UUID] `json:"id"`
	Code        opt[string]    `json:"code"`
	ActivityID  opt[uuid.UUID] `json:"activity_id"`
	CropBatchID opt[uuid.UUID] `json:"crop_batch_id"`
	Date        opt[string]    `json:"date"`
	Qty         opt[float64]   `json:"qty"`
	Unit        opt[string]    `json:"unit"`
	Count       opt[int]       `json:"count"`
	Grade       opt[uuid.UUID] `json:"grade"`
	Rejected    opt[float64]   `json:"rejected"`
	Damaged     opt[float64]   `json:"damaged"`
	StoreID     opt[uuid.UUID] `json:"store_id"`
	ItemID      opt[uuid.UUID] `json:"item_id"` // optional stock item the harvest goes into (harvest_in)
	Notes       opt[string]    `json:"notes"`
	DeviceTime  opt[string]    `json:"device_time"`
	Sources     []sourceIn     `json:"sources"`
}

const lotSel = `to_jsonb(t) - 'org_id' || jsonb_build_object(
	'grade_code', (SELECT code FROM lookup_values WHERE id=t.grade),
	'crop_name', (SELECT name FROM catalog_items WHERE id=t.crop_id),
	'batch_name', (SELECT name FROM crop_batches WHERE id=t.crop_batch_id),
	'group_name', (SELECT name FROM animal_groups WHERE id=t.animal_group_id),
	'sources', coalesce((SELECT jsonb_agg(jsonb_build_object('farm_id', s.farm_id, 'block_id', s.block_id, 'field_id', s.field_id,
		'plot_id', s.plot_id, 'plant_id', s.plant_id, 'qty', s.qty, 'count', s.count, 'label', ` + placeLabel + `) ORDER BY s.id)
		FROM lot_sources s WHERE s.lot_id=t.id), '[]'))`
const lotFrom = ` FROM lots t`

// placeLabel names a lot_sources/activities row s: "F1 / P1 / R2-5".
const placeLabel = `concat_ws(' / ', (SELECT name FROM farms WHERE id=s.farm_id), (SELECT name FROM blocks WHERE id=s.block_id),
	(SELECT name FROM fields WHERE id=s.field_id), (SELECT name FROM plots WHERE id=s.plot_id), (SELECT code FROM plants WHERE id=s.plant_id))`

var lotSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"crop_batch_id": {Column: "t.crop_batch_id", Type: listquery.UUID}, "crop_id": {Column: "t.crop_id", Type: listquery.UUID},
		"status": {Column: "t.status", Type: listquery.Text}, "grade": {Column: "t.grade", Type: listquery.UUID}, "date": {Column: "t.date", Type: listquery.Time},
		"farm_id": {Column: "t.farm_id", Type: listquery.UUID}, "product": {Column: "t.product", Type: listquery.Text},
		"animal_group_id": {Column: "t.animal_group_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"date": {Column: "t.date", Type: listquery.Time}, "code": {Column: "t.code", Type: listquery.Text}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "-date", IDColumn: "t.id", SearchColumn: "t.search", FuzzyColumn: "t.code",
}

// lotScope limits lots to the member's farms (placeholder numbering from next).
func lotScope(c fiber.Ctx, next int) (string, []any) {
	sc, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "t.farm_id"}, next)
	if sc == "" {
		return "", nil
	}
	return " AND " + sc, args
}

func (m *Module) fetchLot(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	sc, args := lotScope(c, 3)
	if len(args) > 0 {
		ok, err := exists(c, q, `SELECT 1 FROM lots t WHERE t.id=$1 AND t.org_id=$2`+sc, append([]any{id, httpx.OrgID(c)}, args...)...)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, httpx.ErrNotFound
		}
	}
	return fetch(c, q, lotSel, lotFrom, "t.deleted_at IS NULL", id, nil)
}

func (m *Module) listLots(c fiber.Ctx) error {
	sc, args := lotScope(c, 2)
	return m.page(c, lotSpec, lotSel, lotFrom, "t.org_id = $1 AND t.deleted_at IS NULL"+sc, nil, args...)
}

func (m *Module) getLot(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchLot(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func posNum(o opt[float64], key string, f map[string]string, v map[string]any) {
	if !o.Set {
		return
	}
	if !o.Null && (o.V < 0 || math.IsInf(o.V, 0) || math.IsNaN(o.V) || o.V > 1e12) {
		f[key] = "invalid"
		return
	}
	v[key] = o.val()
}

type srcRow struct{ Farm, Block, Field, Plot, Plant *uuid.UUID }

// resolveSource returns a source's place with its ancestors, checked against org + write scope.
func resolveSource(c fiber.Ctx, q db.Querier, s sourceIn) (srcRow, bool, error) {
	var r srcRow
	table, id := "", uuid.Nil
	for _, x := range []struct {
		t  string
		id *uuid.UUID
	}{{"plants", s.PlantID}, {"plots", s.PlotID}, {"fields", s.FieldID}, {"blocks", s.BlockID}, {"farms", s.FarmID}} {
		if x.id != nil {
			table, id = x.t, *x.id
			break
		}
	}
	if table == "" {
		return r, false, nil
	}
	sel := map[string]string{
		"farms":  "t.id, NULL::uuid, NULL::uuid, NULL::uuid, NULL::uuid",
		"blocks": "t.farm_id, t.id, NULL::uuid, NULL::uuid, NULL::uuid",
		"fields": "t.farm_id, t.block_id, t.id, NULL::uuid, NULL::uuid",
		"plots":  "t.farm_id, t.block_id, t.field_id, t.id, NULL::uuid",
		"plants": "t.farm_id, t.block_id, t.field_id, t.plot_id, t.id",
	}[table]
	cols := map[string]perm.ScopeCols{
		"farms":  {Farm: "t.id"},
		"blocks": {Farm: "t.farm_id", Block: "t.id"},
		"fields": {Farm: "t.farm_id", Block: "t.block_id", Field: "t.id"},
		"plots":  {Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"},
		"plants": {Farm: "t.farm_id", Block: "t.block_id", Field: "t.field_id"},
	}[table]
	sc, sargs := perm.ScopeSQL(perm.FromCtx(c), cols, 3)
	if sc == "" {
		sc = "TRUE"
	}
	err := q.QueryRow(c, `SELECT `+sel+` FROM `+table+` t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&r.Farm, &r.Block, &r.Field, &r.Plot, &r.Plant)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false, nil
	}
	return r, err == nil, err
}

// phiOnLot refuses a lot while a done spray's PHI runs (on the lot date, org-local) on any source.
func phiOnLot(ctx context.Context, tx pgx.Tx, org, lot uuid.UUID) error {
	var product string
	var sprayed time.Time
	var phi int
	err := tx.QueryRow(ctx, `SELECT coalesce(ci.name, 'a chemical'), s.done_at, (s.chem->>'phi_days')::numeric::int
		FROM lots l JOIN lot_sources h ON h.lot_id=l.id
		JOIN orgs o ON o.id=l.org_id JOIN countries co ON co.code=o.country_code
		JOIN activities s ON s.org_id=l.org_id
		LEFT JOIN catalog_items ci ON ci.id = (s.chem->>'product_id')::uuid
		WHERE l.id=$1 AND l.org_id=$2 AND s.deleted_at IS NULL AND s.status='done' AND s.done_at IS NOT NULL
		  AND s.chem ? 'product_id' AND jsonb_typeof(s.chem->'phi_days')='number'
		  AND (s.done_at AT TIME ZONE co.timezone)::date <= l.date
		  AND l.date < (s.done_at AT TIME ZONE co.timezone)::date + (s.chem->>'phi_days')::numeric::int
		  AND `+overlap+`
		ORDER BY (s.done_at AT TIME ZONE co.timezone)::date + (s.chem->>'phi_days')::numeric::int DESC LIMIT 1`, lot, org).Scan(&product, &sprayed, &phi)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	safe := sprayed.AddDate(0, 0, phi).Format("2006-01-02")
	return &httpx.APIError{Status: 422, Code: "phi_active",
		Message: fmt.Sprintf("Sprayed %s on %s; its waiting period (PHI) is %d days. Harvest from %s.", product, sprayed.Format("2006-01-02"), phi, safe),
		Fields:  map[string]string{"date": "phi_active", "safe_from": safe, "product": product, "sprayed_on": sprayed.Format("2006-01-02")}}
}

// overlap: a spray s and a source h overlap when one of the spray's places (activity_places: its own row and
// its extra targets) is an ancestor of (or equal to) the source's place, or the other way round.
const overlap = `EXISTS (SELECT 1 FROM activity_places sp WHERE sp.activity_id = s.id AND sp.farm_id = h.farm_id
	AND (sp.block_id IS NULL OR h.block_id IS NULL OR sp.block_id = h.block_id)
	AND (sp.field_id IS NULL OR h.field_id IS NULL OR sp.field_id = h.field_id)
	AND (sp.plot_id IS NULL OR h.plot_id IS NULL OR sp.plot_id = h.plot_id)
	AND (sp.plant_id IS NULL OR h.plant_id IS NULL OR sp.plant_id = h.plant_id))`

func (m *Module) createLot(c fiber.Ctx) error {
	var in lotIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org := httpx.OrgID(c)
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if err := dateField(c, q, in.Date, true, "date", f, v); err != nil {
		return err
	}
	if !in.Qty.Set || in.Qty.Null || in.Qty.V <= 0 || math.IsInf(in.Qty.V, 0) || in.Qty.V > 1e12 {
		f["qty"] = "invalid"
	} else {
		v["qty"], v["qty_left"] = in.Qty.V, in.Qty.V
	}
	unit := "kg"
	if in.Unit.Set && !in.Unit.Null {
		unit = in.Unit.V
	}
	if ok, err := exists(c, q, `SELECT 1 FROM units WHERE code=$1 AND active AND kind IN ('weight','count','volume')`, unit); err != nil {
		return err
	} else if !ok {
		f["unit"] = "invalid"
	}
	v["unit"] = unit
	if in.Count.Set {
		if !in.Count.Null && in.Count.V < 0 {
			f["count"] = "invalid"
		}
		v["count"] = in.Count.val()
	}
	posNum(in.Rejected, "rejected", f, v)
	posNum(in.Damaged, "damaged", f, v)
	if in.Grade.Set && !in.Grade.Null {
		if ok, err := lookupOK(c, q, "grade", in.Grade.V); err != nil {
			return err
		} else if !ok {
			f["grade"] = "invalid"
		}
		v["grade"] = in.Grade.V
	}
	if in.StoreID.Set && !in.StoreID.Null {
		if ok, err := inOrg(c, q, "features", in.StoreID.V); err != nil {
			return err
		} else if !ok {
			f["store_id"] = "invalid"
		}
		v["store_id"] = in.StoreID.V
	}
	if in.Code.Set && !in.Code.Null {
		text(in.Code, "code", 40, f, v)
		if v["code"] == "" {
			delete(v, "code")
		}
	}
	if in.ItemID.Set && !in.ItemID.Null {
		if bad, err := itemForLot(c, q, org, in.ItemID.V, unit); err != nil {
			return err
		} else if bad != "" {
			f["item_id"] = bad
		}
		v["item_id"] = in.ItemID.V
	}
	text(in.Notes, "notes", 2000, f, v)
	deviceTime(in.DeviceTime, v)
	if len(in.Sources) > 200 {
		f["sources"] = "too_long"
	}

	// Sources: given, or the harvest activity's place.
	var actBatch *uuid.UUID
	srcs := in.Sources
	if in.ActivityID.Set && !in.ActivityID.Null {
		var s sourceIn
		err := q.QueryRow(c, `SELECT t.farm_id, t.block_id, t.field_id, t.plot_id, t.plant_id, t.crop_batch_id FROM activities t
			JOIN lookup_values lv ON lv.id=t.type WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND lv.code='harvest'`,
			in.ActivityID.V, org).Scan(&s.FarmID, &s.BlockID, &s.FieldID, &s.PlotID, &s.PlantID, &actBatch)
		if errors.Is(err, pgx.ErrNoRows) {
			f["activity_id"] = "invalid"
		} else if err != nil {
			return err
		}
		v["activity_id"] = in.ActivityID.V
		if len(srcs) == 0 && err == nil {
			srcs = []sourceIn{s}
		}
	}
	if len(srcs) == 0 {
		f["sources"] = "required"
	}
	rows := make([]srcRow, len(srcs))
	for i, s := range srcs {
		r, ok, err := resolveSource(c, q, s)
		if err != nil {
			return err
		}
		if !ok || (s.Qty != nil && *s.Qty < 0) || (s.Count != nil && *s.Count < 0) {
			f["sources."+itoa(i)] = "invalid"
			continue
		}
		if rows[0].Farm != nil && *rows[0].Farm != *r.Farm {
			f["sources."+itoa(i)] = "other_farm"
		}
		rows[i] = r
	}
	if len(f) > 0 {
		return validation(f)
	}
	v["farm_id"] = *rows[0].Farm

	// Crop batch: given, the harvest's, a plant's, or the one growing on the first source.
	batch := actBatch
	if in.CropBatchID.Set && !in.CropBatchID.Null {
		if ok, err := inOrg(c, q, "crop_batches", in.CropBatchID.V); err != nil {
			return err
		} else if !ok {
			return validation(map[string]string{"crop_batch_id": "invalid"})
		}
		batch = &in.CropBatchID.V
	}
	if batch == nil && rows[0].Plant != nil {
		_ = q.QueryRow(c, `SELECT crop_batch_id FROM plants WHERE id=$1`, *rows[0].Plant).Scan(&batch)
	}
	if batch == nil && rows[0].Field != nil {
		// the batch growing there on the lot's date (started on or before it, not ended before it)
		var id uuid.UUID
		err := q.QueryRow(c, `SELECT b.id FROM batch_areas ba JOIN crop_batches b ON b.id=ba.batch_id
			WHERE ba.org_id=$1 AND ba.field_id=$2 AND ($3::uuid IS NULL OR ba.plot_id IS NULL OR ba.plot_id=$3)
			  AND ba.deleted_at IS NULL AND b.deleted_at IS NULL
			  AND ($4::date IS NULL OR (b.start_date <= $4::date AND (b.end_date IS NULL OR b.end_date >= $4::date)))
			ORDER BY (ba.plot_id IS NOT NULL) DESC, b.start_date DESC LIMIT 1`,
			org, *rows[0].Field, rows[0].Plot, v["date"]).Scan(&id)
		if err == nil {
			batch = &id
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	if batch != nil {
		v["crop_batch_id"] = *batch
		var crop uuid.UUID
		var fodder *uuid.UUID
		if err := q.QueryRow(c, `SELECT crop_id, fodder_item_id FROM crop_batches WHERE id=$1`, *batch).Scan(&crop, &fodder); err != nil {
			return err
		}
		v["crop_id"] = crop
		// A fodder crop (M12-B4): its harvest goes into the fodder stock item unless the lot names another.
		if _, given := v["item_id"]; !given && fodder != nil && !(in.ItemID.Set && in.ItemID.Null) {
			if bad, err := itemForLot(c, q, org, *fodder, unit); err != nil {
				return err
			} else if bad != "" {
				return validation(map[string]string{"item_id": bad})
			}
			v["item_id"] = *fodder
		}
	}

	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		if _, ok := v["code"]; !ok {
			code, err := nextLotCode(c, tx, org, v["date"].(string))
			if err != nil {
				return nil, err
			}
			v["code"] = code
		}
		id, err := insertRow(c, tx, "lots", in.ID, v)
		if err != nil {
			if ae := (*httpx.APIError)(nil); errors.As(err, &ae) && ae.Code == "already_exists" && in.Code.Set && !in.ID.Set {
				return nil, validation(map[string]string{"code": "taken"})
			}
			return nil, err
		}
		for i, r := range rows {
			if _, err := tx.Exec(c, `INSERT INTO lot_sources(org_id, lot_id, farm_id, block_id, field_id, plot_id, plant_id, qty, count)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, org, id, r.Farm, r.Block, r.Field, r.Plot, r.Plant, srcs[i].Qty, srcs[i].Count); err != nil {
				return nil, err
			}
		}
		if err := phiOnLot(c, tx, org, id); err != nil {
			return nil, err
		}
		if err := lotStock(c, tx, org, httpx.UserID(c), id, v["qty"].(float64), "harvest_in", "lots", id, v["date"]); err != nil {
			return nil, err
		}
		return m.fetchLot(c, tx, id)
	})
}

// nextLotCode: L<yymmdd>-<n>, n counting the org's lots of that date.
func nextLotCode(c context.Context, tx db.Querier, org uuid.UUID, date string) (string, error) {
	d, _ := time.Parse("2006-01-02", date)
	prefix := "L" + d.Format("060102") + "-"
	if _, err := tx.Exec(c, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, org.String()+prefix); err != nil {
		return "", err
	}
	var n int
	if err := tx.QueryRow(c, `SELECT count(*) FROM lots WHERE org_id=$1 AND code LIKE $2 || '%'`, org, prefix).Scan(&n); err != nil {
		return "", err
	}
	for {
		code := fmt.Sprintf("%s%03d", prefix, n+1)
		taken, err := exists(c, tx, `SELECT 1 FROM lots WHERE org_id=$1 AND code=$2`, org, code)
		if err != nil || !taken {
			return code, err
		}
		n++
	}
}

type lotPatch struct {
	Version  int            `json:"version"`
	Grade    opt[uuid.UUID] `json:"grade"`
	Count    opt[int]       `json:"count"`
	Rejected opt[float64]   `json:"rejected"`
	Damaged  opt[float64]   `json:"damaged"`
	Notes    opt[string]    `json:"notes"`
	// M13-B4: a cold-chain flag is cleared by hand only (after the lot was checked); it cannot be set here
	ColdExcursion opt[bool] `json:"cold_excursion"`
}

// updateLot edits descriptive fields only; quantities change through moves and sales.
func (m *Module) updateLot(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in lotPatch
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f, v := map[string]string{}, map[string]any{}
	if in.Grade.Set {
		if !in.Grade.Null {
			if ok, err := lookupOK(c, m.d.DB, "grade", in.Grade.V); err != nil {
				return err
			} else if !ok {
				f["grade"] = "invalid"
			}
		}
		v["grade"] = in.Grade.val()
	}
	if in.Count.Set {
		if !in.Count.Null && in.Count.V < 0 {
			f["count"] = "invalid"
		}
		v["count"] = in.Count.val()
	}
	posNum(in.Rejected, "rejected", f, v)
	posNum(in.Damaged, "damaged", f, v)
	text(in.Notes, "notes", 2000, f, v)
	if in.ColdExcursion.Set {
		if in.ColdExcursion.Null || in.ColdExcursion.V {
			f["cold_excursion"] = "invalid"
		}
		v["cold_excursion"] = false
	}
	if len(f) > 0 {
		return validation(f)
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		if _, err := m.fetchLot(c, tx, id); err != nil {
			return nil, err
		}
		cur, err := lock(c, tx, "lots", id)
		if err != nil {
			return nil, err
		}
		if err := updateRow(c, tx, "lots", id, in.Version, cur, v, func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchLot(c, q, id) }); err != nil {
			return nil, err
		}
		return m.fetchLot(c, tx, id)
	}))
}

// deleteLot: only a lot nothing has happened to yet (no moves, not sold, not split).
func (m *Module) deleteLot(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if _, err := m.fetchLot(c, m.d.DB, id); err != nil {
		return err
	}
	return m.softDelete(c, "lots", func(tx pgx.Tx, id uuid.UUID) error {
		used, err := exists(c, tx, `SELECT 1 FROM lot_moves WHERE lot_id=$1 UNION ALL SELECT 1 FROM sale_lines WHERE lot_id=$1`, id)
		if err != nil {
			return err
		}
		if used {
			return httpx.Err(409, "lot_in_use", "This lot has been sold, split or moved; record a move instead of deleting it")
		}
		return nil
	})
}

type moveIn struct {
	Kind    string         `json:"kind"`
	Qty     opt[float64]   `json:"qty"`
	Date    opt[string]    `json:"date"`
	StoreID opt[uuid.UUID] `json:"store_id"`
	Grade   opt[uuid.UUID] `json:"grade"`
	Notes   opt[string]    `json:"notes"`
}

var moveKinds = []string{"split", "store", "process", "spoil"}

// moveLot records a split (new child lot), a store change, processing or spoilage.
func (m *Module) moveLot(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in moveIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f, v := map[string]string{}, map[string]any{}
	if !slices.Contains(moveKinds, in.Kind) {
		f["kind"] = "invalid"
	}
	if err := dateField(c, m.d.DB, in.Date, true, "date", f, v); err != nil {
		return err
	}
	if in.Kind != "store" && (!in.Qty.Set || in.Qty.Null || in.Qty.V <= 0 || math.IsInf(in.Qty.V, 0)) {
		f["qty"] = "invalid"
	}
	if in.Kind == "store" {
		if !in.StoreID.Set || in.StoreID.Null {
			f["store_id"] = "required"
		} else if ok, err := inOrg(c, m.d.DB, "features", in.StoreID.V); err != nil {
			return err
		} else if !ok {
			f["store_id"] = "invalid"
		}
	}
	if in.Grade.Set && !in.Grade.Null {
		if ok, err := lookupOK(c, m.d.DB, "grade", in.Grade.V); err != nil {
			return err
		} else if !ok {
			f["grade"] = "invalid"
		}
	}
	text(in.Notes, "notes", 2000, f, v)
	if len(f) > 0 {
		return validation(f)
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		if _, err := m.fetchLot(c, tx, id); err != nil {
			return nil, err
		}
		var left float64
		var code string
		if _, err := lock(c, tx, "lots", id); err != nil {
			return nil, err
		}
		if err := tx.QueryRow(c, `SELECT qty_left, code FROM lots WHERE id=$1`, id).Scan(&left, &code); err != nil {
			return nil, err
		}
		qty := in.Qty.V
		if in.Kind != "store" && qty > left+1e-9 {
			return nil, validation(map[string]string{"qty": "over_left"})
		}
		var toLot *uuid.UUID
		switch in.Kind {
		case "store":
			if _, err := tx.Exec(c, `UPDATE lots SET store_id=$2, version=version+1, updated_by=$3 WHERE id=$1`, id, in.StoreID.V, by); err != nil {
				return nil, err
			}
		case "split":
			var n int
			if err := tx.QueryRow(c, `SELECT count(*) FROM lots WHERE org_id=$1 AND $2 = ANY(parent_ids)`, org, id).Scan(&n); err != nil {
				return nil, err
			}
			var child uuid.UUID
			if err := tx.QueryRow(c, `INSERT INTO lots(org_id, code, farm_id, crop_batch_id, crop_id, activity_id, date, qty, unit, grade, store_id, qty_left, phi_ok, parent_ids, created_by, updated_by)
				SELECT org_id, $2, farm_id, crop_batch_id, crop_id, activity_id, date, $3, unit, coalesce($4, grade), store_id, $3, phi_ok, ARRAY[id], $5, $5
				FROM lots WHERE id=$1 RETURNING id`, id, fmt.Sprintf("%s-%d", code, n+1), qty, in.Grade.val(), by).Scan(&child); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(c, `INSERT INTO lot_sources(org_id, lot_id, farm_id, block_id, field_id, plot_id, plant_id)
				SELECT org_id, $2, farm_id, block_id, field_id, plot_id, plant_id FROM lot_sources WHERE lot_id=$1`, id, child); err != nil {
				return nil, err
			}
			if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "lots", EntityID: child, Op: "create", By: by, Diff: map[string]any{"split_from": id, "qty": qty}}); err != nil {
				return nil, err
			}
			toLot = &child
			fallthrough
		default:
			if err := takeFromLot(c, tx, id, qty, in.Kind, by); err != nil {
				return nil, err
			}
			if in.Kind == "spoil" || in.Kind == "process" { // leaves the item's stock too
				if err := lotStock(c, tx, org, by, id, qty, "damage", "lots", id, v["date"]); err != nil {
					return nil, err
				}
			}
		}

		var store any
		if in.Kind == "store" {
			store = in.StoreID.V
		}
		var qv any
		if in.Kind != "store" {
			qv = qty
		}
		if _, err := tx.Exec(c, `INSERT INTO lot_moves(org_id, lot_id, kind, qty, date, to_lot, store_id, notes, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7,coalesce($8, ''),$9)`,
			org, id, in.Kind, qv, v["date"], toLot, store, v["notes"], by); err != nil {
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "lots", EntityID: id, Op: "update", By: by, Diff: map[string]any{"move": in.Kind, "qty": qv}}); err != nil {
			return nil, err
		}
		out := map[string]any{}
		j, err := m.fetchLot(c, tx, id)
		if err != nil {
			return nil, err
		}
		out["lot"] = j
		if toLot != nil {
			if out["child"], err = m.fetchLot(c, tx, *toLot); err != nil {
				return nil, err
			}
		}
		return json.Marshal(out)
	})
}

// takeFromLot lowers qty_left (negative qty puts back) and recomputes the status.
func takeFromLot(ctx context.Context, tx pgx.Tx, id uuid.UUID, qty float64, kind string, by uuid.UUID) error {
	empty := map[string]string{"split": "split", "process": "processed", "spoil": "wasted", "sale": "sold", "merge": "merged"}[kind]
	if empty == "" {
		empty = "sold"
	}
	tag, err := tx.Exec(ctx, `UPDATE lots SET qty_left = round((qty_left - $2)::numeric, 6),
		status = CASE WHEN qty_left - $2 <= 0.000001 THEN $3
		              WHEN EXISTS (SELECT 1 FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id WHERE sl.lot_id=lots.id AND s.status IN ('pending','confirmed','paid')) THEN 'part_sold'
		              ELSE 'in_store' END,
		version=version+1, updated_by=$4
		WHERE id=$1 AND qty_left - $2 >= -0.000001`, id, qty, empty, by)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return validation(map[string]string{"qty": "over_left"})
	}
	return nil
}

func (m *Module) lotMoves(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if _, err := m.fetchLot(c, m.d.DB, id); err != nil {
		return err
	}
	var j json.RawMessage
	err = m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(to_jsonb(t) - 'org_id' ORDER BY t.created_at, t.id), '[]') FROM lot_moves t WHERE t.lot_id=$1 AND t.org_id=$2`,
		id, httpx.OrgID(c)).Scan(&j)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, json.RawMessage(`{"items":`+string(j)+`}`))
}
