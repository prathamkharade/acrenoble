package work

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/money"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Production (M12-B3, RULES §16): one record per animal (or group) per day, session and product. Milk and eggs inside
// a withdrawal period (an event of the animal, of its group, or for a group record of any of its animals, dated on or
// before the day with withdrawal_milk_until on or after it) are withheld. The day's saleable total of a farm + group +
// product is one lot L<yymmdd>-NNN, kept in step on every create / edit / delete / withdrawal change:
//   - a record change that would bring the lot below what was already sold is refused (409 lot_sold);
//   - a treatment recorded later never fails: the lot keeps what was sold and is flagged phi_ok=false (sold during
//     a withdrawal), which the trace and the B5 alert show.

// productUnits: allowed units per product, the first is the default.
var productUnits = map[string][]string{
	"milk": {"l", "kg"}, "eggs": {"pcs"}, "meat": {"kg"}, "wool": {"kg"}, "manure": {"kg", "quintal", "t"},
}

// withheldSQL is true when production record p falls in a milk/egg withdrawal.
const withheldSQL = `(p.product IN ('milk','eggs') AND EXISTS (SELECT 1 FROM animal_events e WHERE e.deleted_at IS NULL
	AND e.date <= p.date AND e.withdrawal_milk_until >= p.date AND (
	 (p.animal_id IS NOT NULL AND (e.animal_id = p.animal_id OR (p.group_id IS NOT NULL AND e.group_id = p.group_id)))
	 OR (p.animal_id IS NULL AND (e.group_id = p.group_id
	     OR e.animal_id IN (SELECT a.id FROM animals a WHERE a.group_id = p.group_id AND a.deleted_at IS NULL))))))`

// prodTarget checks an animal or group of a production record (org, member write scope, still on the farm that day)
// and returns its farm and group.
func prodTarget(c fiber.Ctx, q db.Querier, animal, group *uuid.UUID, date string) (uuid.UUID, *uuid.UUID, error) {
	sc, sargs := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "t.farm_id"}, 3)
	if sc == "" {
		sc = "TRUE"
	}
	var farm uuid.UUID
	if animal != nil {
		var g *uuid.UUID
		var status string
		var exit *string
		err := q.QueryRow(c, `SELECT t.farm_id, t.group_id, t.status, t.exit_on::text FROM animals t
			WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc, append([]any{*animal, httpx.OrgID(c)}, sargs...)...).
			Scan(&farm, &g, &status, &exit)
		if errors.Is(err, pgx.ErrNoRows) {
			return farm, nil, validation(map[string]string{"animal_id": "invalid"})
		}
		if err != nil {
			return farm, nil, err
		}
		if slices.Contains(exitStatuses, status) && exit != nil && *exit <= date {
			return farm, nil, validation(map[string]string{"animal_id": "left"})
		}
		return farm, g, nil
	}
	if group == nil {
		return farm, nil, validation(map[string]string{"animal_id": "required"})
	}
	err := q.QueryRow(c, `SELECT t.farm_id FROM animal_groups t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL AND `+sc,
		append([]any{*group, httpx.OrgID(c)}, sargs...)...).Scan(&farm)
	if errors.Is(err, pgx.ErrNoRows) {
		return farm, nil, validation(map[string]string{"group_id": "invalid"})
	}
	return farm, group, err
}

func uuidVal(v any) *uuid.UUID {
	if u, ok := v.(uuid.UUID); ok {
		return &u
	}
	return nil
}

func numVal(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	}
	return 0, false
}

// checkProductionVals validates product / unit / qty / rejected of a record (cur = stored values on edit).
func checkProductionVals(vals, cur map[string]any) error {
	get := func(k string) any {
		if v, ok := vals[k]; ok {
			return v
		}
		return cur[k]
	}
	product := str(get("product"))
	units, ok := productUnits[product]
	if !ok {
		return validation(map[string]string{"product": "invalid"})
	}
	if _, ok := vals["unit"]; !ok && cur == nil {
		vals["unit"] = units[0]
	}
	if u := str(get("unit")); !slices.Contains(units, u) {
		return validation(map[string]string{"unit": "invalid"})
	}
	qty, ok := numVal(get("qty"))
	if !ok {
		return validation(map[string]string{"qty": "required"})
	}
	if qty > 1e9 || (product == "eggs" && qty != math.Trunc(qty)) {
		return validation(map[string]string{"qty": "invalid"})
	}
	if r, ok := numVal(get("rejected")); ok && r > qty {
		return validation(map[string]string{"rejected": "over_qty"})
	}
	return nil
}

// checkProduction runs before a production record is written (id nil = create).
func checkProduction(c fiber.Ctx, q db.Querier, id *uuid.UUID, farm uuid.UUID, vals map[string]any) error {
	if id != nil {
		var cur map[string]any
		if err := q.QueryRow(c, `SELECT jsonb_build_object('animal_id', animal_id, 'group_id', group_id, 'date', date::text,
				'product', product, 'unit', unit, 'qty', qty::float8, 'rejected', rejected::float8) FROM production_records WHERE id=$1`, *id).Scan(&cur); err != nil {
			return err
		}
		for _, k := range []string{"animal_id", "group_id", "date", "product"} {
			if v, ok := vals[k]; ok {
				same := false
				switch x := v.(type) {
				case uuid.UUID:
					same = str(cur[k]) == x.String()
				case string:
					same = str(cur[k]) == x
				}
				if !same {
					return validation(map[string]string{k: "immutable"})
				}
				delete(vals, k)
			}
		}
		return checkProductionVals(vals, cur)
	}
	animal, group := uuidVal(vals["animal_id"]), uuidVal(vals["group_id"])
	if animal != nil && group != nil {
		return validation(map[string]string{"group_id": "not_with_animal"})
	}
	f, g, err := prodTarget(c, q, animal, group, str(vals["date"]))
	if err != nil {
		return err
	}
	if f != farm {
		return validation(map[string]string{"farm_id": "other_farm"})
	}
	if animal != nil && g != nil {
		vals["group_id"] = *g // the group it was in that day: the daily lot
	}
	return checkProductionVals(vals, nil)
}

type lotKey struct {
	Farm    uuid.UUID
	Group   *uuid.UUID
	Date    string
	Product string
}

func (k lotKey) String() string {
	g := ""
	if k.Group != nil {
		g = k.Group.String()
	}
	return k.Farm.String() + g + k.Date + k.Product
}

// afterProduction sets withheld on a record that was written and brings its daily lot in step (strict).
func afterProduction(c fiber.Ctx, q db.Querier, org, by, id uuid.UUID) error {
	var k lotKey
	if err := q.QueryRow(c, `UPDATE production_records p SET withheld = `+withheldSQL+` WHERE p.id=$1
		RETURNING p.farm_id, p.group_id, p.date::text, p.product`, id).Scan(&k.Farm, &k.Group, &k.Date, &k.Product); err != nil {
		return err
	}
	return syncDailyLot(c, q, org, by, k, true)
}

// rewithhold re-evaluates withheld for the records an animal's or group's withdrawal can touch, and syncs their lots
// without refusing (a treatment must always be recordable).
func rewithhold(c context.Context, q db.Querier, org, by uuid.UUID, animal, group *uuid.UUID) error {
	scope, id := `(p.animal_id = $2 OR (p.animal_id IS NULL AND p.group_id = (SELECT group_id FROM animals WHERE id=$2)))`, animal
	if animal == nil {
		scope, id = `p.group_id = $2`, group
	}
	if id == nil {
		return nil
	}
	rows, err := q.Query(c, `WITH ch AS (UPDATE production_records p SET withheld = NOT p.withheld
			WHERE p.org_id=$1 AND p.deleted_at IS NULL AND `+scope+` AND p.withheld IS DISTINCT FROM `+withheldSQL+`
			RETURNING p.farm_id, p.group_id, p.date, p.product)
		SELECT DISTINCT farm_id, group_id, date::text, product FROM ch`, org, *id)
	if err != nil {
		return err
	}
	keys, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (lotKey, error) {
		var k lotKey
		return k, r.Scan(&k.Farm, &k.Group, &k.Date, &k.Product)
	})
	if err != nil {
		return err
	}
	for _, k := range keys {
		if err := syncDailyLot(c, q, org, by, k, false); err != nil {
			return err
		}
	}
	return nil
}

// syncDailyLot makes the daily lot of k hold the saleable total of its live records.
func syncDailyLot(c context.Context, q db.Querier, org, by uuid.UUID, k lotKey, strict bool) error {
	if _, err := q.Exec(c, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, org.String()+"prodlot"+k.String()); err != nil {
		return err
	}
	const match = `org_id=$1 AND farm_id=$2 AND date=$4::date AND product=$5 AND deleted_at IS NULL`
	var saleable float64
	var units []string
	if err := q.QueryRow(c, `SELECT coalesce(sum(qty - coalesce(rejected,0)) FILTER (WHERE NOT withheld), 0)::float8,
			coalesce(array_agg(DISTINCT unit) FILTER (WHERE NOT withheld), '{}')
		FROM production_records WHERE group_id IS NOT DISTINCT FROM $3 AND `+match, org, k.Farm, k.Group, k.Date, k.Product).
		Scan(&saleable, &units); err != nil {
		return err
	}
	saleable = math.Round(saleable*1000) / 1000
	if len(units) > 1 {
		return validation(map[string]string{"unit": "other_unit_today"})
	}
	var (
		lot          *uuid.UUID
		qty, left    float64
		unit, status string
		code         string
	)
	err := q.QueryRow(c, `SELECT id, qty::float8, qty_left::float8, unit, status, code FROM lots
		WHERE animal_group_id IS NOT DISTINCT FROM $3 AND `+match+` FOR UPDATE`, org, k.Farm, k.Group, k.Date, k.Product).
		Scan(&lot, &qty, &left, &unit, &status, &code)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	cnt := func(x float64) any {
		if k.Product == "eggs" {
			return int64(x)
		}
		return nil
	}
	diff := map[string]any{}
	switch {
	case lot == nil && saleable <= 0:
		return linkRecords(c, q, org, k, nil)
	case lot == nil:
		code, err := money.NextLotCode(c, q, org, k.Date)
		if err != nil {
			return err
		}
		var id uuid.UUID
		if err := q.QueryRow(c, `INSERT INTO lots(org_id, code, farm_id, date, qty, unit, count, qty_left, product, animal_group_id,
				source, created_by, updated_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$5,$8,$9,'measured',$10,$10) RETURNING id`,
			org, code, k.Farm, k.Date, saleable, units[0], cnt(saleable), k.Product, k.Group, by).Scan(&id); err != nil {
			return err
		}
		if _, err := q.Exec(c, `INSERT INTO lot_sources(org_id, lot_id, farm_id, qty) VALUES ($1,$2,$3,$4)`, org, id, k.Farm, saleable); err != nil {
			return err
		}
		if err := history.Record(c, q, history.Entry{OrgID: org, Entity: "lots", EntityID: id, Op: "create", By: by,
			Diff: map[string]any{"code": code, "qty": saleable, "product": k.Product}, Source: "calculated"}); err != nil {
			return err
		}
		return linkRecords(c, q, org, k, &id)
	}
	used := math.Round((qty-left)*1000) / 1000
	open := status == "in_store" || status == "part_sold" || status == "sold"
	if math.Abs(saleable-qty) < 0.0005 && (len(units) == 0 || units[0] == unit) {
		if _, err := q.Exec(c, `UPDATE lots SET phi_ok=true WHERE id=$1 AND NOT phi_ok AND $2::boolean`, *lot, strict); err != nil {
			return err
		}
		return linkRecords(c, q, org, k, lot)
	}
	if saleable < used-0.0005 || !open {
		if strict {
			return httpx.Err(409, "lot_sold", "Lot "+code+" of this day is already sold or used beyond the new total ("+
				strconv.FormatFloat(used, 'f', -1, 64)+" "+unit+")")
		}
		// a withdrawal recorded after the sale: keep the lot as sold, flag it
		if _, err := q.Exec(c, `UPDATE lots SET phi_ok=false, version=version+1, updated_by=$2 WHERE id=$1 AND phi_ok`, *lot, by); err != nil {
			return err
		}
		if !open {
			return linkRecords(c, q, org, k, lot)
		}
		saleable = used // what is left of the lot is now withheld: nothing more to sell
	}
	if len(units) == 1 && units[0] != unit && used > 0 {
		return validation(map[string]string{"unit": "other_unit_today"})
	}
	if saleable <= 0 && used <= 0 {
		if _, err := q.Exec(c, `UPDATE lots SET deleted_at=now(), version=version+1, updated_by=$2 WHERE id=$1`, *lot, by); err != nil {
			return err
		}
		if _, err := q.Exec(c, `DELETE FROM lot_sources WHERE lot_id=$1`, *lot); err != nil {
			return err
		}
		diff["deleted"] = true
		if err := history.Record(c, q, history.Entry{OrgID: org, Entity: "lots", EntityID: *lot, Op: "delete", By: by, Source: "calculated"}); err != nil {
			return err
		}
		return linkRecords(c, q, org, k, nil)
	}
	nu := unit
	if len(units) == 1 {
		nu = units[0]
	}
	if _, err := q.Exec(c, `UPDATE lots SET qty=$2, qty_left=round($2::numeric - $3::numeric, 6), unit=$4, count=$5, phi_ok = (phi_ok OR $7::boolean),
			status = CASE WHEN $2::numeric - $3::numeric <= 0.000001 THEN 'sold'
				WHEN EXISTS (SELECT 1 FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id WHERE sl.lot_id=lots.id AND s.status IN ('pending','confirmed','paid')) THEN 'part_sold'
				ELSE 'in_store' END,
			version=version+1, updated_by=$6 WHERE id=$1`, *lot, saleable, used, nu, cnt(saleable), by, strict); err != nil {
		return err
	}
	if _, err := q.Exec(c, `UPDATE lot_sources SET qty=$2 WHERE lot_id=$1`, *lot, saleable); err != nil {
		return err
	}
	if err := history.Record(c, q, history.Entry{OrgID: org, Entity: "lots", EntityID: *lot, Op: "update", By: by,
		Diff: map[string]any{"qty": saleable}, Source: "calculated"}); err != nil {
		return err
	}
	return linkRecords(c, q, org, k, lot)
}

// linkRecords points the saleable records of k at lot (withheld ones at none). Server-derived: no version bump.
func linkRecords(c context.Context, q db.Querier, org uuid.UUID, k lotKey, lot *uuid.UUID) error {
	_, err := q.Exec(c, `UPDATE production_records SET lot_id = CASE WHEN withheld THEN NULL ELSE $6::uuid END
		WHERE org_id=$1 AND farm_id=$2 AND group_id IS NOT DISTINCT FROM $3 AND date=$4::date AND product=$5
		  AND (lot_id IS DISTINCT FROM CASE WHEN withheld THEN NULL ELSE $6::uuid END)`, org, k.Farm, k.Group, k.Date, k.Product, lot)
	return err
}

// ---------------------------------------------------------------- bulk entry (milking screen)

type prodRow struct {
	ID       *uuid.UUID     `json:"id"`
	AnimalID *uuid.UUID     `json:"animal_id"`
	GroupID  *uuid.UUID     `json:"group_id"`
	Qty      *float64       `json:"qty"`
	Rejected *float64       `json:"rejected"`
	Quality  map[string]any `json:"quality"`
	Notes    *string        `json:"notes"`
}

type prodBulkIn struct {
	Date       string     `json:"date"`
	Session    string     `json:"session"`
	Product    string     `json:"product"`
	Unit       string     `json:"unit"`
	DeviceTime *time.Time `json:"device_time"`
	Rows       []prodRow  `json:"rows"`
}

const maxProdRows = 5000

// productionBulk: POST /v1/production-bulk — one session of many animals/groups (the milking screen, offline via the
// Outbox). Each row is upserted by its key (target, date, session, product): replaying the same body changes nothing,
// so a sync that runs twice records the milk once. A row that changes an existing record needs livestock.edit.
func (m *Module) productionBulk(c fiber.Ctx) error {
	var in prodBulkIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	a := perm.FromCtx(c)
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f := map[string]string{}
	if in.Date == "" {
		today, err := orgToday(c, m.d.DB, org)
		if err != nil {
			return err
		}
		in.Date = today
	} else if _, err := time.Parse("2006-01-02", in.Date); err != nil {
		f["date"] = "invalid"
	}
	if in.Session == "" {
		in.Session = "day"
	}
	if !slices.Contains([]string{"am", "pm", "day"}, in.Session) {
		f["session"] = "invalid"
	}
	units, ok := productUnits[in.Product]
	if !ok {
		f["product"] = "invalid"
	} else if in.Unit == "" {
		in.Unit = units[0]
	} else if !slices.Contains(units, in.Unit) {
		f["unit"] = "invalid"
	}
	if len(in.Rows) == 0 || len(in.Rows) > maxProdRows {
		f["rows"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	var created, updated, unchanged int
	keys := map[string]lotKey{}
	var touched []uuid.UUID
	for i, r := range in.Rows {
		p := "rows." + strconv.Itoa(i) + "."
		if (r.AnimalID == nil) == (r.GroupID == nil) {
			return validation(map[string]string{p + "animal_id": "required"})
		}
		if r.Qty == nil {
			return validation(map[string]string{p + "qty": "required"})
		}
		vals := map[string]any{"product": in.Product, "unit": in.Unit, "qty": *r.Qty}
		if r.Rejected != nil {
			vals["rejected"] = *r.Rejected
		}
		if *r.Qty < 0 || (r.Rejected != nil && *r.Rejected < 0) || math.IsNaN(*r.Qty) {
			return validation(map[string]string{p + "qty": "invalid"})
		}
		if err := checkProductionVals(vals, nil); err != nil {
			var ae *httpx.APIError
			if errors.As(err, &ae) {
				for k, v := range ae.Fields {
					return validation(map[string]string{p + k: v})
				}
			}
			return err
		}
		farm, group, err := prodTarget(c, tx, r.AnimalID, r.GroupID, in.Date)
		if err != nil {
			var ae *httpx.APIError
			if errors.As(err, &ae) {
				for k, v := range ae.Fields {
					return validation(map[string]string{p + k: v})
				}
			}
			return err
		}
		quality := r.Quality
		if quality == nil {
			quality = map[string]any{}
		}
		qb, _ := json.Marshal(quality)
		if len(qb) > 2000 {
			return validation(map[string]string{p + "quality": "too_long"})
		}
		notes := ""
		if r.Notes != nil {
			if len(*r.Notes) > 2000 {
				return validation(map[string]string{p + "notes": "too_long"})
			}
			notes = *r.Notes
		}
		keyCol, keyID := "group_id", r.GroupID
		if r.AnimalID != nil {
			keyCol, keyID = "animal_id", r.AnimalID
		}
		extra := ""
		if r.AnimalID == nil {
			extra = " AND animal_id IS NULL"
		}
		var (
			id                  uuid.UUID
			oldQty              float64
			oldRej              *float64
			oldQuality, oldNote string
		)
		err = tx.QueryRow(c, `SELECT id, qty::float8, rejected::float8, quality::text, notes FROM production_records
			WHERE org_id=$1 AND `+keyCol+`=$2 AND date=$3 AND session=$4 AND product=$5 AND deleted_at IS NULL`+extra+` FOR UPDATE`,
			org, *keyID, in.Date, in.Session, in.Product).Scan(&id, &oldQty, &oldRej, &oldQuality, &oldNote)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			cols := `org_id, farm_id, animal_id, group_id, date, session, product, qty, unit, rejected, quality, notes, created_by, updated_by, device_time`
			args := []any{org, farm, r.AnimalID, group, in.Date, in.Session, in.Product, *r.Qty, in.Unit, r.Rejected, string(qb), notes, by, by, in.DeviceTime}
			phs := "$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15"
			if r.ID != nil {
				cols, phs, args = cols+", id", phs+",$16", append(args, *r.ID)
			}
			if err := tx.QueryRow(c, `INSERT INTO production_records(`+cols+`) VALUES (`+phs+`) RETURNING id`, args...).Scan(&id); err != nil {
				return err
			}
			if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "production_records", EntityID: id, Op: "create", By: by,
				Diff: vals, DeviceTime: in.DeviceTime}); err != nil {
				return err
			}
			created++
		case err != nil:
			return err
		default:
			var oq map[string]any
			_ = json.Unmarshal([]byte(oldQuality), &oq)
			nb, _ := json.Marshal(quality)
			ob, _ := json.Marshal(oq)
			sameRej := (oldRej == nil && r.Rejected == nil) || (oldRej != nil && r.Rejected != nil && math.Abs(*oldRej-*r.Rejected) < 0.0005)
			if math.Abs(oldQty-*r.Qty) < 0.0005 && sameRej && string(nb) == string(ob) && (r.Notes == nil || oldNote == notes) {
				unchanged++
				continue
			}
			if !a.Can("livestock.edit") {
				return perm.ErrDenied
			}
			if r.Notes == nil {
				notes = oldNote
			}
			if _, err := tx.Exec(c, `UPDATE production_records SET qty=$2, rejected=$3, quality=$4, notes=$5, unit=$6, version=version+1,
				updated_by=$7, device_time=coalesce($8, device_time) WHERE id=$1`, id, *r.Qty, r.Rejected, string(qb), notes, in.Unit, by, in.DeviceTime); err != nil {
				return err
			}
			if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "production_records", EntityID: id, Op: "update", By: by,
				Diff: vals, DeviceTime: in.DeviceTime}); err != nil {
				return err
			}
			updated++
		}
		touched = append(touched, id)
		k := lotKey{Farm: farm, Group: group, Date: in.Date, Product: in.Product}
		keys[k.String()] = k
	}
	if len(touched) > 0 {
		if _, err := tx.Exec(c, `UPDATE production_records p SET withheld = `+withheldSQL+` WHERE p.id = ANY($1)`, touched); err != nil {
			return err
		}
	}
	for _, k := range keys {
		if err := syncDailyLot(c, tx, org, by, k, true); err != nil {
			return err
		}
	}
	var withheld int
	var lots []map[string]any
	if err := tx.QueryRow(c, `SELECT count(*) FILTER (WHERE withheld),
			coalesce((SELECT jsonb_agg(DISTINCT jsonb_build_object('id', l.id, 'code', l.code, 'qty', l.qty, 'unit', l.unit))
			          FROM lots l WHERE l.id IN (SELECT lot_id FROM production_records WHERE id = ANY($1))), '[]')
		FROM production_records WHERE id = ANY($1)`, touched).Scan(&withheld, &lots); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	if lots == nil {
		lots = []map[string]any{}
	}
	return c.JSON(fiber.Map{"created": created, "updated": updated, "unchanged": unchanged, "withheld": withheld, "lots": lots})
}

// ---------------------------------------------------------------- selling animals through sales

type animalSaleIn struct {
	Date               string      `json:"date"`
	AnimalIDs          []uuid.UUID `json:"animal_ids"`
	Count              int64       `json:"count"`
	All                bool        `json:"all"` // every animal of the group still on the farm
	PartyID            *uuid.UUID  `json:"party_id"`
	Price              *float64    `json:"price"` // per head
	InvoiceNo          string      `json:"invoice_no"`
	Notes              string      `json:"notes"`
	ExitReason         *uuid.UUID  `json:"exit_reason"`
	WithdrawalOverride string      `json:"withdrawal_override"`
}

// animalSale: POST /v1/animal-sale/:group_id — sell chosen animals (per animal) or a number of a flock kept as a
// count, as one confirmed sale on a lot of product 'animals' (qty = heads, unit pcs). The animals become sold with
// exit_sale_id; a count sale is a group event of kind 'sale' (head_count falls). Cancelling or rejecting the sale
// puts them back (onSaleReturned). The meat-withdrawal rule applies as for marking them sold.
func (m *Module) animalSale(c fiber.Ctx) error {
	gid, err := idParam(c)
	if err != nil {
		return err
	}
	var in animalSaleIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	a := perm.FromCtx(c)
	if !a.SeeMoney {
		return httpx.Err(403, "forbidden", "You cannot record money")
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f := map[string]string{}
	chosen := 0
	for _, b := range []bool{len(in.AnimalIDs) > 0, in.Count > 0, in.All} {
		if b {
			chosen++
		}
	}
	if chosen != 1 {
		f["animal_ids"] = "required"
	}
	if len(in.AnimalIDs) > maxBulk || in.Count < 0 || in.Count > 10_000_000 {
		f["count"] = "invalid"
	}
	if in.Price == nil || *in.Price < 0 || *in.Price > 1e9 || math.IsNaN(*in.Price) {
		f["price"] = "invalid"
	}
	if len(in.InvoiceNo) > 60 {
		f["invoice_no"] = "too_long"
	}
	if len(in.Notes) > 2000 {
		f["notes"] = "too_long"
	}
	if len(in.WithdrawalOverride) > 300 {
		f["withdrawal_override"] = "too_long"
	}
	if in.Date == "" {
		if in.Date, err = orgToday(c, m.d.DB, org); err != nil {
			return err
		}
	} else if _, err := time.Parse("2006-01-02", in.Date); err != nil {
		f["date"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	gj, err := m.fetch(c, tx, entities["animal_groups"], gid, false)
	if err != nil {
		return err
	}
	var g struct {
		FarmID    uuid.UUID `json:"farm_id"`
		HeadCount *int64    `json:"head_count"`
		MeatUntil *string   `json:"meat_withheld_until"`
	}
	_ = json.Unmarshal(gj, &g)
	if in.PartyID != nil {
		var ok bool
		if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM parties WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, *in.PartyID, org).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return validation(map[string]string{"party_id": "invalid"})
		}
	}
	diff := map[string]any{"sale": true, "date": in.Date}
	heads := in.Count
	var eventID uuid.UUID
	if len(in.AnimalIDs) > 0 || in.All {
		vals := map[string]any{"status": "sold", "exit_on": in.Date}
		if in.ExitReason != nil {
			vals["exit_reason"] = *in.ExitReason
		}
		if in.WithdrawalOverride != "" {
			vals["withdrawal_override"] = in.WithdrawalOverride
		}
		ctl := bulkCtl{}
		if !in.All {
			ctl.AnimalIDs = in.AnimalIDs
		}
		// the animals this sale takes: still on the farm in the group before it (sold now with this exit date)
		var before []uuid.UUID
		rows, err := tx.Query(c, `SELECT a.id FROM animals a WHERE `+selectSQL, gid, org, ids(ctl))
		if err != nil {
			return err
		}
		if before, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
			return err
		}
		in.AnimalIDs = before
		n, err := bulkStatus(c, tx, org, by, gid, ctl, vals, diff)
		if err != nil {
			return err
		}
		if n == 0 {
			return validation(map[string]string{"animal_ids": "not_on_farm"})
		}
		if !in.All && n != int64(len(slices.Compact(slices.SortedFunc(slices.Values(in.AnimalIDs), func(x, y uuid.UUID) int {
			return slices.Compare(x[:], y[:])
		})))) {
			return validation(map[string]string{"animal_ids": "not_on_farm"})
		}
		heads = n
	} else {
		if g.HeadCount == nil || *g.HeadCount < in.Count {
			return validation(map[string]string{"count": "over_head_count"})
		}
		if g.MeatUntil != nil && in.Date <= *g.MeatUntil && in.WithdrawalOverride == "" {
			return &httpx.APIError{Status: 422, Code: "meat_withdrawal",
				Message: "This group is in a meat withdrawal period until " + *g.MeatUntil + ": give a reason to sell from it",
				Fields:  map[string]string{"withdrawal_override": "required"}}
		}
		mb, _ := json.Marshal(map[string]any{"count": in.Count})
		if err := tx.QueryRow(c, `INSERT INTO animal_events(org_id, farm_id, group_id, date, kind, measures, notes, created_by, updated_by)
			VALUES ($1,$2,$3,$4,'sale',$5,$6,$7,$7) RETURNING id`, org, g.FarmID, gid, in.Date, string(mb), in.WithdrawalOverride, by).Scan(&eventID); err != nil {
			return err
		}
		if err := afterEvent(c, tx, org, by, eventID, nil); err != nil {
			return err
		}
	}
	code, err := money.NextLotCode(c, tx, org, in.Date)
	if err != nil {
		return err
	}
	var lot uuid.UUID
	if err := tx.QueryRow(c, `INSERT INTO lots(org_id, code, farm_id, date, qty, unit, count, qty_left, product, animal_group_id,
			source, created_by, updated_by) VALUES ($1,$2,$3,$4,$5::numeric,'pcs',$5::int,$5::numeric,'animals',$6,'measured',$7,$7) RETURNING id`,
		org, code, g.FarmID, in.Date, heads, gid, by).Scan(&lot); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `INSERT INTO lot_sources(org_id, lot_id, farm_id, qty, count) VALUES ($1,$2,$3,$4::numeric,$4::int)`, org, lot, g.FarmID, heads); err != nil {
		return err
	}
	sale, err := money.SellLot(c, tx, money.SaleOfLot{PartyID: in.PartyID, Date: in.Date, LotID: lot, Qty: float64(heads),
		Price: *in.Price, InvoiceNo: in.InvoiceNo, Notes: in.Notes})
	if err != nil {
		return err
	}
	if len(in.AnimalIDs) > 0 {
		if _, err := tx.Exec(c, `UPDATE animals SET exit_sale_id=$1 WHERE id = ANY($2) AND org_id=$3 AND status='sold'`,
			sale, in.AnimalIDs, org); err != nil {
			return err
		}
	} else if _, err := tx.Exec(c, `UPDATE animal_events SET sale_id=$1 WHERE id=$2`, sale, eventID); err != nil {
		return err
	}
	diff["count"], diff["sale_id"], diff["lot_id"] = heads, sale, lot
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "animal_groups", EntityID: gid, Op: "update", By: by, Diff: diff}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"sale_id": sale, "lot_id": lot, "lot_code": code, "changed": heads})
}

// onSaleReturned: a cancelled / rejected sale puts its animals back on the farm (status from their breeding events)
// and undoes count sales.
func onSaleReturned(ctx context.Context, tx pgx.Tx, org, sale, by uuid.UUID) error {
	rows, err := tx.Query(ctx, `UPDATE animals SET status='active', exit_on=NULL, exit_sale_id=NULL, withdrawal_override='',
			version=version+1, updated_by=$3
		WHERE exit_sale_id=$1 AND org_id=$2 AND status='sold' RETURNING id`, sale, org, by)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		if _, err := tx.Exec(ctx, reproSQL, ids, by); err != nil {
			return err
		}
	}
	type ev struct {
		ID, Group uuid.UUID
		Count     int64
	}
	rows, err = tx.Query(ctx, `UPDATE animal_events SET deleted_at=now(), version=version+1, updated_by=$3
		WHERE sale_id=$1 AND org_id=$2 AND kind='sale' AND deleted_at IS NULL
		RETURNING id, group_id, coalesce((measures->>'count')::bigint, 0)`, sale, org, by)
	if err != nil {
		return err
	}
	evs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ev, error) {
		var x ev
		return x, r.Scan(&x.ID, &x.Group, &x.Count)
	})
	if err != nil {
		return err
	}
	for _, e := range evs {
		if _, err := tx.Exec(ctx, `UPDATE animal_groups SET head_count=coalesce(head_count,0)+$2, version=version+1, updated_by=$3 WHERE id=$1`,
			e.Group, e.Count, by); err != nil {
			return err
		}
		if err := history.Record(ctx, tx, history.Entry{OrgID: org, Entity: "animal_groups", EntityID: e.Group, Op: "update", By: by,
			Diff: map[string]any{"head_count_change": e.Count, "sale_cancelled": sale}, Source: "calculated"}); err != nil {
			return err
		}
	}
	if len(ids) > 0 {
		return history.Record(ctx, tx, history.Entry{OrgID: org, Entity: "sales", EntityID: sale, Op: "update", By: by,
			Diff: map[string]any{"animals_back": len(ids)}, Source: "calculated"})
	}
	return nil
}
