package money

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
	"app/internal/stock"
)

// Nursery batches (M13-B5, RULES §17 Nursery): seedlings raised from seed issued out of stock. Everything that
// happens to a batch is a nursery_log; the batch's counts and cost are caches rebuilt from its logs (nurseryRebuild):
// germinated / ready = the latest count observed, culled / transplanted / sold = added up, cost = inputs issued
// from stock (FIFO cost) + other costs typed. Transplanting moves plants into a crop batch at the cost per plant
// alive at that moment (cost / (germinated or sown − culled)), kept on the log and summed into the crop batch's
// planting material (and its cost metrics); selling makes a seedling lot (lots.nursery_batch_id) sold through the
// normal sale flow. Logs carry a client id so the app can queue them offline (a retry returns the batch).

var nurseryLogKinds = []string{"germinated", "culled", "ready", "transplanted", "sold", "input", "cost", "stage"}

type nurseryIn struct {
	ID           opt[uuid.UUID] `json:"id"`
	FarmID       opt[uuid.UUID] `json:"farm_id"`
	FeatureID    opt[uuid.UUID] `json:"feature_id"`
	CropID       opt[uuid.UUID] `json:"crop_id"`
	VarietyID    opt[uuid.UUID] `json:"variety_id"`
	SownOn       opt[string]    `json:"sown_on"`
	Trays        opt[int]       `json:"trays"`
	CellsPerTray opt[int]       `json:"cells_per_tray"`
	Sown         opt[int]       `json:"sown"`
	Status       opt[string]    `json:"status"`
	Notes        opt[string]    `json:"notes"`
	SeedItemID   opt[uuid.UUID] `json:"seed_item_id"` // create only: issue the seed from stock
	SeedQty      opt[float64]   `json:"seed_qty"`
	SeedUnit     opt[string]    `json:"seed_unit"`
	DeviceTime   opt[string]    `json:"device_time"`
	Version      int            `json:"version"`
}

type nurseryLogIn struct {
	ID          *uuid.UUID `json:"id"`
	Kind        string     `json:"kind"`
	Date        string     `json:"date"`
	Qty         *int       `json:"qty"`
	ItemID      *uuid.UUID `json:"item_id"`
	ItemQty     *float64   `json:"item_qty"`
	Unit        string     `json:"unit"`
	Amount      *float64   `json:"amount"`
	CropBatchID *uuid.UUID `json:"crop_batch_id"`
	StoreID     *uuid.UUID `json:"store_id"`
	Stage       string     `json:"stage"`
	Notes       string     `json:"notes"`
	DeviceTime  string     `json:"device_time"`
}

const nurserySel = `to_jsonb(t) - 'org_id' - 'search' || jsonb_build_object(
	'farm_name', (SELECT name FROM farms WHERE id=t.farm_id),
	'feature_name', (SELECT name FROM features WHERE id=t.feature_id),
	'crop_name', (SELECT name FROM catalog_items WHERE id=t.crop_id),
	'variety_name', (SELECT name FROM catalog_items WHERE id=t.variety_id),
	'alive', ` + nurseryAlive + ` - t.transplanted - t.sold,
	'germination_pct', CASE WHEN t.germinated IS NOT NULL THEN round(t.germinated * 100.0 / t.sown, 2) END,
	'survival_pct', CASE WHEN t.germinated > 0 THEN round((t.transplanted + t.sold + greatest(coalesce(t.ready, 0) - t.transplanted - t.sold, 0)) * 100.0 / t.germinated, 2) END,
	'cost_per_seedling', CASE WHEN t.transplanted + t.sold > 0 THEN round(t.cost / (t.transplanted + t.sold), 4) END)`

// nurseryAlive: plants the batch raised (germinated, else sown) less those culled.
const nurseryAlive = `(coalesce(t.germinated, t.sown) - t.culled)`

const nurseryFrom = ` FROM nursery_batches t`

var nurserySpec = listquery.Spec{
	Filters: map[string]listquery.Field{"status": {Column: "t.status", Type: listquery.Text}, "farm_id": {Column: "t.farm_id", Type: listquery.UUID},
		"crop_id": {Column: "t.crop_id", Type: listquery.UUID}, "feature_id": {Column: "t.feature_id", Type: listquery.UUID},
		"sown_on": {Column: "t.sown_on", Type: listquery.Time}},
	Sorts: map[string]listquery.Field{"sown_on": {Column: "t.sown_on", Type: listquery.Time}, "code": {Column: "t.code", Type: listquery.Text},
		"updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	SearchColumn: "t.search", FuzzyColumn: "t.code",
	DefaultSort: "-sown_on", IDColumn: "t.id",
}

// nurseryScope limits batches to the member's farms (placeholders from next).
func nurseryScope(c fiber.Ctx, next int) (string, []any) {
	sc, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "t.farm_id"}, next)
	if sc == "" {
		return "", nil
	}
	return " AND " + sc, args
}

func (m *Module) listNursery(c fiber.Ctx) error {
	sc, args := nurseryScope(c, 2)
	return m.page(c, nurserySpec, nurserySel, nurseryFrom, "t.org_id = $1 AND t.deleted_at IS NULL"+sc, moneyPost(c, "cost", "cost_per_seedling"), args...)
}

func (m *Module) fetchNursery(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	sc, args := nurseryScope(c, 3)
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT (`+nurserySel+` || jsonb_build_object('logs', coalesce((SELECT jsonb_agg(to_jsonb(l) - 'org_id' - 'deleted_at'
			|| jsonb_build_object('item_name', (SELECT name FROM items WHERE id=l.item_id),
				'crop_batch_name', (SELECT name FROM crop_batches WHERE id=l.crop_batch_id),
				'lot_code', (SELECT code FROM lots WHERE id=l.lot_id)) ORDER BY l.date, l.created_at)
		FROM nursery_logs l WHERE l.batch_id=t.id AND l.deleted_at IS NULL), '[]')))`+nurseryFrom+`
		WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`+sc, append([]any{id, httpx.OrgID(c)}, args...)...).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound
	}
	if err != nil || perm.FromCtx(c).SeeMoney {
		return j, err
	}
	var row map[string]any
	if err := json.Unmarshal(j, &row); err != nil {
		return nil, err
	}
	delete(row, "cost")
	delete(row, "cost_per_seedling")
	if logs, ok := row["logs"].([]any); ok {
		for _, l := range logs {
			if x, ok := l.(map[string]any); ok {
				delete(x, "amount")
				delete(x, "unit_cost")
			}
		}
	}
	return json.Marshal(row)
}

func (m *Module) getNursery(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchNursery(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// catalogKind reports whether id is a catalogue item of kind visible to the org.
func catalogKind(c fiber.Ctx, q db.Querier, id uuid.UUID, kind string) (bool, error) {
	return exists(c, q, `SELECT 1 FROM catalog_items WHERE id=$1 AND kind=$2 AND merged_into IS NULL
		AND (status='approved' OR (origin_org_id=$3 AND status IN ('private','pending')))`, id, kind, httpx.OrgID(c))
}

func (m *Module) checkNursery(c fiber.Ctx, q db.Querier, in *nurseryIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	if in.FarmID.Set || creating {
		if !in.FarmID.Set || in.FarmID.Null {
			f["farm_id"] = "required"
		} else if ok, err := inOrg(c, q, "farms", in.FarmID.V); err != nil {
			return nil, err
		} else if !ok {
			f["farm_id"] = "invalid"
		} else if sc, args := nurseryScope(c, 3); sc != "" { // a scoped member writes on their farms only
			if ok, err := exists(c, q, `SELECT 1 FROM farms t WHERE t.id=$1 AND t.org_id=$2`+strings.ReplaceAll(sc, "t.farm_id", "t.id"),
				append([]any{in.FarmID.V, httpx.OrgID(c)}, args...)...); err != nil {
				return nil, err
			} else if !ok {
				f["farm_id"] = "invalid"
			}
		}
		v["farm_id"] = in.FarmID.V
	}
	if in.FeatureID.Set {
		if !in.FeatureID.Null {
			if ok, err := inOrg(c, q, "features", in.FeatureID.V); err != nil {
				return nil, err
			} else if !ok {
				f["feature_id"] = "invalid"
			}
		}
		v["feature_id"] = in.FeatureID.val()
	}
	if in.CropID.Set || creating {
		if !in.CropID.Set || in.CropID.Null {
			f["crop_id"] = "required"
		} else if ok, err := catalogKind(c, q, in.CropID.V, "crop"); err != nil {
			return nil, err
		} else if !ok {
			f["crop_id"] = "invalid"
		}
		v["crop_id"] = in.CropID.V
	}
	if in.VarietyID.Set {
		if !in.VarietyID.Null {
			if ok, err := catalogKind(c, q, in.VarietyID.V, "variety"); err != nil {
				return nil, err
			} else if !ok {
				f["variety_id"] = "invalid"
			}
		}
		v["variety_id"] = in.VarietyID.val()
	}
	if err := dateField(c, q, in.SownOn, creating, "sown_on", f, v); err != nil {
		return nil, err
	}
	for _, n := range []struct {
		o        opt[int]
		key      string
		lo, hi   int
		required bool
	}{{in.Trays, "trays", 0, 1000000, false}, {in.CellsPerTray, "cells_per_tray", 1, 2000, false}, {in.Sown, "sown", 1, 100000000, true}} {
		if !n.o.Set && !(creating && n.required) {
			continue
		}
		if !n.o.Set || n.o.Null {
			if n.required {
				f[n.key] = "required"
			} else {
				v[n.key] = nil
			}
			continue
		}
		if n.o.V < n.lo || n.o.V > n.hi {
			f[n.key] = "invalid"
			continue
		}
		v[n.key] = n.o.V
	}
	if !in.Sown.Set && creating && in.Trays.Set && in.CellsPerTray.Set && !in.Trays.Null && !in.CellsPerTray.Null {
		delete(f, "sown") // trays × cells when the count is not typed
		v["sown"] = in.Trays.V * in.CellsPerTray.V
		if v["sown"].(int) < 1 {
			f["sown"] = "required"
		}
	}
	if in.Status.Set {
		if in.Status.Null || (in.Status.V != "active" && in.Status.V != "closed") {
			f["status"] = "invalid"
		}
		v["status"] = in.Status.V
	}
	text(in.Notes, "notes", 2000, f, v)
	deviceTime(in.DeviceTime, v)
	if creating && in.SeedItemID.Set && !in.SeedItemID.Null {
		if !in.SeedQty.Set || in.SeedQty.Null || in.SeedQty.V <= 0 || in.SeedQty.V > 1e12 || math.IsNaN(in.SeedQty.V) {
			f["seed_qty"] = "invalid"
		}
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

func (m *Module) createNursery(c fiber.Ctx) error {
	var in nurseryIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org := httpx.OrgID(c)
	if in.ID.Set && !in.ID.Null { // an offline retry
		if ok, err := exists(c, m.d.DB, `SELECT 1 FROM nursery_batches WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.ID.V, org); err != nil {
			return err
		} else if ok {
			return m.getNurseryByID(c, in.ID.V)
		}
	}
	v, err := m.checkNursery(c, m.d.DB, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var code string
		if err := tx.QueryRow(c, `SELECT doc_next_no($1, 'NUR', $2::date)`, org, v["sown_on"]).Scan(&code); err != nil {
			return nil, err
		}
		v["code"] = code
		id, err := insertRow(c, tx, "nursery_batches", in.ID, v)
		if err != nil {
			return nil, err
		}
		if in.SeedItemID.Set && !in.SeedItemID.Null {
			qty := in.SeedQty.V
			l := nurseryLogIn{Kind: "input", Date: v["sown_on"].(string), ItemID: &in.SeedItemID.V, ItemQty: &qty, Unit: in.SeedUnit.V, Stage: "seed"}
			if err := m.addNurseryLog(c, tx, id, l, "seed_item_id"); err != nil {
				return nil, err
			}
		}
		if err := nurseryRebuild(c, tx, org, id); err != nil {
			return nil, err
		}
		return m.fetchNursery(c, tx, id)
	})
}

func (m *Module) getNurseryByID(c fiber.Ctx, id uuid.UUID) error {
	j, err := m.fetchNursery(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) updateNursery(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in nurseryIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	if _, err := m.fetchNursery(c, m.d.DB, id); err != nil { // scope + 404
		return err
	}
	in.SeedItemID = opt[uuid.UUID]{}
	v, err := m.checkNursery(c, m.d.DB, &in, false)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "nursery_batches", id)
		if err != nil {
			return nil, err
		}
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchNursery(c, q, id) }
		if err := updateRow(c, tx, "nursery_batches", id, in.Version, cur, v, fetchFn); err != nil {
			return nil, err
		}
		if err := nurseryCheckCounts(c, tx, id); err != nil {
			return nil, err
		}
		return m.fetchNursery(c, tx, id)
	}))
}

func (m *Module) deleteNursery(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if _, err := m.fetchNursery(c, m.d.DB, id); err != nil {
		return err
	}
	return m.softDelete(c, "nursery_batches", func(tx pgx.Tx, id uuid.UUID) error {
		if ok, err := exists(c, tx, `SELECT 1 FROM nursery_logs WHERE batch_id=$1 AND kind IN ('transplanted','sold') AND deleted_at IS NULL`, id); err != nil {
			return err
		} else if ok {
			return httpx.Err(409, "nursery_moved", "Plants from this batch were transplanted or sold; close it instead")
		}
		rows, err := tx.Query(c, `SELECT id FROM nursery_logs WHERE batch_id=$1 AND kind='input' AND deleted_at IS NULL`, id)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
		if err != nil {
			return err
		}
		for _, l := range ids { // the seed and inputs go back to stock
			if err := undoNurseryLog(c, tx, httpx.OrgID(c), l); err != nil {
				return err
			}
		}
		return nil
	})
}

// nurseryRebuild recomputes the batch's counts and cost from its logs.
func nurseryRebuild(ctx context.Context, tx db.Querier, org, id uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE nursery_batches t SET
		germinated = (SELECT qty FROM nursery_logs WHERE batch_id=t.id AND kind='germinated' AND deleted_at IS NULL ORDER BY date DESC, created_at DESC LIMIT 1),
		ready = (SELECT qty FROM nursery_logs WHERE batch_id=t.id AND kind='ready' AND deleted_at IS NULL ORDER BY date DESC, created_at DESC LIMIT 1),
		culled = coalesce((SELECT sum(qty) FROM nursery_logs WHERE batch_id=t.id AND kind='culled' AND deleted_at IS NULL), 0),
		transplanted = coalesce((SELECT sum(qty) FROM nursery_logs WHERE batch_id=t.id AND kind='transplanted' AND deleted_at IS NULL), 0),
		sold = coalesce((SELECT sum(qty) FROM nursery_logs WHERE batch_id=t.id AND kind='sold' AND deleted_at IS NULL), 0),
		cost = coalesce((SELECT round(sum(amount), 2) FROM nursery_logs WHERE batch_id=t.id AND kind IN ('input','cost') AND deleted_at IS NULL), 0),
		version = version + 1
		WHERE t.id=$1 AND t.org_id=$2`, id, org)
	return err
}

// nurseryCheckCounts: germinated ≤ sown, and plants moved or culled never exceed those raised.
func nurseryCheckCounts(ctx context.Context, tx db.Querier, id uuid.UUID) error {
	var bad string
	if err := tx.QueryRow(ctx, `SELECT CASE WHEN t.germinated > t.sown THEN 'germinated'
			WHEN t.ready > `+nurseryAlive+` THEN 'ready'
			WHEN t.transplanted + t.sold > `+nurseryAlive+` THEN 'qty' WHEN t.culled > coalesce(t.germinated, t.sown) THEN 'culled' ELSE '' END
		FROM nursery_batches t WHERE t.id=$1`, id).Scan(&bad); err != nil {
		return err
	}
	if bad != "" {
		return validation(map[string]string{bad: "too_many"})
	}
	return nil
}

// cropBatchPlanting rewrites a crop batch's planting material from the nursery plants moved into it.
func cropBatchPlanting(ctx context.Context, tx db.Querier, org, cropBatch uuid.UUID) error {
	_, err := tx.Exec(ctx, `UPDATE crop_batches b SET planting_material = CASE WHEN x.qty IS NULL
			THEN (CASE WHEN b.planting_material->>'source' = 'nursery' THEN '{}'::jsonb ELSE b.planting_material END)
			ELSE jsonb_build_object('source', 'nursery', 'qty', x.qty, 'unit', 'plants', 'cost', x.cost, 'nursery', x.list) END,
			version = version + 1
		FROM (SELECT sum(l.qty) AS qty, round(sum(l.qty * l.unit_cost), 2) AS cost,
			jsonb_agg(jsonb_build_object('batch_id', n.id, 'code', n.code, 'qty', l.qty, 'date', l.date) ORDER BY l.date) AS list
			FROM nursery_logs l JOIN nursery_batches n ON n.id=l.batch_id
			WHERE l.crop_batch_id=$1 AND l.kind='transplanted' AND l.deleted_at IS NULL) x
		WHERE b.id=$1 AND b.org_id=$2`, cropBatch, org)
	return err
}

// addNurseryLog validates and writes one log (key prefixes field errors).
func (m *Module) addNurseryLog(c fiber.Ctx, tx pgx.Tx, batch uuid.UUID, in nurseryLogIn, key string) error {
	org, by := httpx.OrgID(c), httpx.UserID(c)
	fk := func(k string) string {
		if key != "" {
			return key
		}
		return k
	}
	if !slices.Contains(nurseryLogKinds, in.Kind) {
		return validation(map[string]string{fk("kind"): "invalid"})
	}
	if in.Date == "" {
		if err := tx.QueryRow(c, `SELECT org_today($1)::text`, org).Scan(&in.Date); err != nil {
			return err
		}
	} else if !validDate(in.Date) {
		return validation(map[string]string{fk("date"): "invalid"})
	}
	if len([]rune(in.Notes)) > 1000 || len([]rune(in.Stage)) > 60 {
		return validation(map[string]string{fk("notes"): "too_long"})
	}
	var farm, crop uuid.UUID
	var sownOn string
	if err := tx.QueryRow(c, `SELECT farm_id, crop_id, sown_on::text FROM nursery_batches WHERE id=$1 FOR UPDATE`, batch).Scan(&farm, &crop, &sownOn); err != nil {
		return err
	}
	if in.Date < sownOn {
		return validation(map[string]string{fk("date"): "before_sowing"})
	}
	id := uuid.Must(uuid.NewV7())
	if in.ID != nil {
		id = *in.ID
	}
	v := map[string]any{"id": id, "org_id": org, "batch_id": batch, "date": in.Date, "kind": in.Kind, "created_by": by,
		"stage": strings.TrimSpace(in.Stage), "notes": strings.TrimSpace(in.Notes)}
	if t, ok := validTS(in.DeviceTime); ok {
		v["device_time"] = t
	}
	counted := slices.Contains([]string{"germinated", "culled", "ready", "transplanted", "sold"}, in.Kind)
	if counted {
		if in.Qty == nil || *in.Qty < 0 || *in.Qty > 100000000 || (*in.Qty == 0 && in.Kind != "germinated" && in.Kind != "ready") {
			return validation(map[string]string{fk("qty"): "invalid"})
		}
		v["qty"] = *in.Qty
	}
	var unitCost float64
	if in.Kind == "transplanted" || in.Kind == "sold" {
		var cost float64
		var alive int
		if err := tx.QueryRow(c, `SELECT t.cost::float8, `+nurseryAlive+` FROM nursery_batches t WHERE t.id=$1`, batch).Scan(&cost, &alive); err != nil {
			return err
		}
		if alive > 0 {
			unitCost = math.Round(cost/float64(alive)*10000) / 10000
		}
		v["unit_cost"] = unitCost
	}
	needMoney := false
	switch in.Kind {
	case "input":
		if in.ItemID == nil || in.ItemQty == nil || *in.ItemQty <= 0 || *in.ItemQty > 1e12 || math.IsNaN(*in.ItemQty) {
			return validation(map[string]string{fk("item_id"): "required"})
		}
		if ok, err := inOrg(c, tx, "items", *in.ItemID); err != nil {
			return err
		} else if !ok {
			return validation(map[string]string{fk("item_id"): "invalid"})
		}
		q, err := stock.Convert(c, tx, org, *in.ItemID, *in.ItemQty, in.Unit)
		if errors.Is(err, stock.ErrUnitMismatch) {
			return validation(map[string]string{fk("unit"): "invalid"})
		} else if err != nil {
			return err
		}
		v["item_id"], v["item_qty"] = *in.ItemID, q
	case "cost":
		needMoney = true
		if in.Amount == nil || *in.Amount < 0 || *in.Amount > 1e12 || math.IsNaN(*in.Amount) {
			return validation(map[string]string{fk("amount"): "invalid"})
		}
		v["amount"] = r2(*in.Amount)
	case "transplanted":
		if in.CropBatchID == nil {
			return validation(map[string]string{fk("crop_batch_id"): "required"})
		}
		var cbCrop uuid.UUID
		err := tx.QueryRow(c, `SELECT crop_id FROM crop_batches WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, *in.CropBatchID, org).Scan(&cbCrop)
		if errors.Is(err, pgx.ErrNoRows) {
			return validation(map[string]string{fk("crop_batch_id"): "invalid"})
		} else if err != nil {
			return err
		}
		if cbCrop != crop {
			return validation(map[string]string{fk("crop_batch_id"): "other_crop"})
		}
		v["crop_batch_id"] = *in.CropBatchID
	}
	if needMoney && !perm.FromCtx(c).SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	cols, args, phs := []string{}, []any{}, []string{}
	for k, x := range v {
		cols, args = append(cols, k), append(args, x)
		phs = append(phs, "$"+itoa(len(args)))
	}
	if _, err := tx.Exec(c, `INSERT INTO nursery_logs(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`)`, args...); err != nil {
		return err
	}
	switch in.Kind {
	case "input":
		cost, err := stock.Post(c, tx, org, by, stock.Move{ItemID: *in.ItemID, Kind: "issue", Qty: v["item_qty"].(float64), RefEntity: "nursery_logs", RefID: &id, Date: in.Date})
		if err != nil {
			return err
		}
		var amount *float64
		if cost != nil {
			a := r2(*cost * v["item_qty"].(float64))
			amount = &a
		}
		if _, err := tx.Exec(c, `UPDATE nursery_logs SET amount=$2, stock_move_id=(SELECT id FROM stock_moves WHERE ref_entity='nursery_logs' AND ref_id=$1 ORDER BY created_at DESC LIMIT 1)
			WHERE id=$1`, id, amount); err != nil {
			return err
		}
	case "sold": // the seedlings become a lot, sold through the sale flow
		code, err := nextLotCode(c, tx, org, in.Date)
		if err != nil {
			return err
		}
		var store *uuid.UUID
		if in.StoreID != nil {
			if ok, err := inOrg(c, tx, "features", *in.StoreID); err != nil {
				return err
			} else if !ok {
				return validation(map[string]string{fk("store_id"): "invalid"})
			}
			store = in.StoreID
		}
		var lot uuid.UUID
		if err := tx.QueryRow(c, `INSERT INTO lots(org_id, code, farm_id, crop_id, date, qty, unit, count, qty_left, store_id, nursery_batch_id, notes, created_by, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6::numeric,'pcs',$6::int,$6::numeric,$7,$8,$9,$10,$10) RETURNING id`,
			org, code, farm, crop, in.Date, *in.Qty, store, batch, "Seedlings", by).Scan(&lot); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `INSERT INTO lot_sources(org_id, lot_id, farm_id, qty, count) VALUES ($1,$2,$3,$4::numeric,$4::int)`, org, lot, farm, *in.Qty); err != nil {
			return err
		}
		if _, err := tx.Exec(c, `UPDATE nursery_logs SET lot_id=$2 WHERE id=$1`, id, lot); err != nil {
			return err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "lots", EntityID: lot, Op: "create", By: by,
			Diff: map[string]any{"nursery_batch_id": batch, "qty": *in.Qty}}); err != nil {
			return err
		}
	}
	if err := nurseryRebuild(c, tx, org, batch); err != nil {
		return err
	}
	if err := nurseryCheckCounts(c, tx, batch); err != nil {
		return err
	}
	if in.Kind == "transplanted" {
		if err := cropBatchPlanting(c, tx, org, *in.CropBatchID); err != nil {
			return err
		}
	}
	return history.Record(c, tx, history.Entry{OrgID: org, Entity: "nursery_batches", EntityID: batch, Op: "update", By: by,
		Diff: map[string]any{"log_added": id, "kind": in.Kind, "qty": v["qty"]}})
}

// undoNurseryLog soft-deletes a log and undoes its side effects (stock back, seedling lot removed).
func undoNurseryLog(c fiber.Ctx, tx pgx.Tx, org, id uuid.UUID) error {
	var kind string
	var item, lot, cropBatch *uuid.UUID
	var itemQty, amount *float64
	if err := tx.QueryRow(c, `UPDATE nursery_logs SET deleted_at=now() WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL
		RETURNING kind, item_id, item_qty::float8, amount::float8, lot_id, crop_batch_id`, id, org).Scan(&kind, &item, &itemQty, &amount, &lot, &cropBatch); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrNotFound
		}
		return err
	}
	by := httpx.UserID(c)
	switch {
	case kind == "input" && item != nil && itemQty != nil:
		var unit *float64
		if amount != nil && *itemQty > 0 {
			u := *amount / *itemQty
			unit = &u
		}
		if _, err := stock.Post(c, tx, org, by, stock.Move{ItemID: *item, Kind: "return", Qty: *itemQty, UnitCost: unit, RefEntity: "nursery_logs", RefID: &id}); err != nil {
			return err
		}
	case kind == "sold" && lot != nil:
		var untouched bool
		if err := tx.QueryRow(c, `SELECT qty_left = qty AND NOT EXISTS (SELECT 1 FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id
				WHERE sl.lot_id=l.id AND s.deleted_at IS NULL AND s.status NOT IN ('cancelled','rejected'))
			FROM lots l WHERE l.id=$1`, *lot).Scan(&untouched); err != nil {
			return err
		}
		if !untouched {
			return httpx.Err(409, "lot_used", "The seedling lot was already sold or split; cancel that first")
		}
		if _, err := tx.Exec(c, `UPDATE lots SET deleted_at=now(), version=version+1, updated_by=$2 WHERE id=$1`, *lot, by); err != nil {
			return err
		}
	}
	if cropBatch != nil {
		return cropBatchPlanting(c, tx, org, *cropBatch)
	}
	return nil
}

func (m *Module) addNurseryLogHandler(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in nurseryLogIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if _, err := m.fetchNursery(c, m.d.DB, id); err != nil {
		return err
	}
	org := httpx.OrgID(c)
	if in.ID != nil { // an offline retry of a log already written
		if ok, err := exists(c, m.d.DB, `SELECT 1 FROM nursery_logs WHERE id=$1 AND org_id=$2`, *in.ID, org); err != nil {
			return err
		} else if ok {
			return m.getNurseryByID(c, id)
		}
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var status string
		if err := tx.QueryRow(c, `SELECT status FROM nursery_batches WHERE id=$1`, id).Scan(&status); err != nil {
			return nil, err
		}
		if status == "closed" && in.Kind != "stage" && in.Kind != "cost" {
			return nil, httpx.Err(409, "nursery_closed", "This nursery batch is closed")
		}
		if err := m.addNurseryLog(c, tx, id, in, ""); err != nil {
			return nil, err
		}
		return m.fetchNursery(c, tx, id)
	})
}

func (m *Module) deleteNurseryLog(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	lid, err := idParam(c, "lid")
	if err != nil {
		return err
	}
	if _, err := m.fetchNursery(c, m.d.DB, id); err != nil {
		return err
	}
	org := httpx.OrgID(c)
	return m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		if _, err := tx.Exec(c, `SELECT 1 FROM nursery_batches WHERE id=$1 FOR UPDATE`, id); err != nil {
			return nil, err
		}
		if ok, err := exists(c, tx, `SELECT 1 FROM nursery_logs WHERE id=$1 AND batch_id=$2 AND deleted_at IS NULL`, lid, id); err != nil {
			return nil, err
		} else if !ok {
			return nil, httpx.ErrNotFound
		}
		if err := undoNurseryLog(c, tx, org, lid); err != nil {
			return nil, err
		}
		if err := nurseryRebuild(c, tx, org, id); err != nil {
			return nil, err
		}
		if err := nurseryCheckCounts(c, tx, id); err != nil {
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "nursery_batches", EntityID: id, Op: "update", By: httpx.UserID(c),
			Diff: map[string]any{"log_removed": lid}}); err != nil {
			return nil, err
		}
		return m.fetchNursery(c, tx, id)
	})
}
