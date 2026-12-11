package money

import (
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/coldchain"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
)

// Trips (M13-B4, RULES §17): a vehicle run carrying loads (sale lines, lots, purchases, animals, stock moves) in the
// farm's own vehicle or a hired transporter's, with a driver. planned → en_route (depart) → delivered (deliver,
// with proof: who received it, a photo document, condition) or cancelled. Freight paid by the farm posts to the
// ledger when delivered (ledger_sync_trips). Cold chain: temp_min/max (catalogue default of the loads' crops, or
// set on the trip); cargo readings from a logger device placed on the trip or typed here; package coldchain judges
// excursions. Create, depart and deliver accept retries (client id / same state) so the app can queue them offline.

var (
	tripPlaces    = map[string]string{"farm": "farms", "feature": "features", "party": "parties"}
	tripLoadRefs  = []string{"sale_line", "lot", "purchase", "animal", "stock_move"}
	tripCondition = []string{"good", "damaged", "partial", "rejected"}
)

type tripLoadIn struct {
	RefType string    `json:"ref_type"`
	RefID   uuid.UUID `json:"ref_id"`
	Qty     *float64  `json:"qty"`
	Unit    string    `json:"unit"`
	Note    string    `json:"note"`
}

type tripIn struct {
	ID            opt[uuid.UUID] `json:"id"`
	FarmID        opt[uuid.UUID] `json:"farm_id"`
	VehicleID     opt[uuid.UUID] `json:"vehicle_id"`
	TransporterID opt[uuid.UUID] `json:"transporter_id"`
	VehicleNo     opt[string]    `json:"vehicle_no"`
	DriverID      opt[uuid.UUID] `json:"driver_id"`
	FromType      opt[string]    `json:"from_type"`
	FromID        opt[uuid.UUID] `json:"from_id"`
	FromText      opt[string]    `json:"from_text"`
	ToType        opt[string]    `json:"to_type"`
	ToID          opt[uuid.UUID] `json:"to_id"`
	ToText        opt[string]    `json:"to_text"`
	PlannedAt     opt[string]    `json:"planned_at"`
	OdoStart      opt[float64]   `json:"odo_start"`
	OdoEnd        opt[float64]   `json:"odo_end"`
	FuelL         opt[float64]   `json:"fuel_l"`
	Freight       opt[float64]   `json:"freight"`
	FreightBy     opt[string]    `json:"freight_by"`
	TempMin       opt[float64]   `json:"temp_min"`
	TempMax       opt[float64]   `json:"temp_max"`
	Notes         opt[string]    `json:"notes"`
	DeviceTime    opt[string]    `json:"device_time"`
	Version       int            `json:"version"`
	Loads         []tripLoadIn   `json:"loads"`
}

const tripSel = `to_jsonb(t) - 'org_id' - 'search' || jsonb_build_object(
	'farm_name', (SELECT name FROM farms WHERE id=t.farm_id),
	'vehicle_name', (SELECT name FROM assets WHERE id=t.vehicle_id),
	'transporter_name', (SELECT name FROM parties WHERE id=t.transporter_id),
	'driver_name', (SELECT name FROM people WHERE id=t.driver_id),
	'from_name', CASE t.from_type WHEN 'farm' THEN (SELECT name FROM farms WHERE id=t.from_id)
		WHEN 'feature' THEN (SELECT name FROM features WHERE id=t.from_id) WHEN 'party' THEN (SELECT name FROM parties WHERE id=t.from_id) END,
	'to_name', CASE t.to_type WHEN 'farm' THEN (SELECT name FROM farms WHERE id=t.to_id)
		WHEN 'feature' THEN (SELECT name FROM features WHERE id=t.to_id) WHEN 'party' THEN (SELECT name FROM parties WHERE id=t.to_id) END,
	'distance_km', CASE WHEN t.odo_end IS NOT NULL AND t.odo_start IS NOT NULL THEN t.odo_end - t.odo_start END,
	'load_count', (SELECT count(*) FROM trip_loads l WHERE l.trip_id=t.id))`
const tripFrom = ` FROM trips t`

// tripDetail adds the loads, excursions, cargo meters and the latest readings to one trip.
const tripDetail = tripSel + ` || jsonb_build_object(
	'loads', coalesce((SELECT jsonb_agg(to_jsonb(l) - 'org_id' || jsonb_build_object('label', CASE l.ref_type
			WHEN 'sale_line' THEN (SELECT 'Sale ' || coalesce(nullif(s.invoice_no, ''), s.date::text) || ' · ' || lo.code
				FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id JOIN lots lo ON lo.id=sl.lot_id WHERE sl.id=l.ref_id)
			WHEN 'lot' THEN (SELECT 'Lot ' || code FROM lots WHERE id=l.ref_id)
			WHEN 'purchase' THEN (SELECT 'Purchase ' || coalesce(nullif(p.po_no, ''), nullif(p.invoice_no, ''), p.date::text) FROM purchases p WHERE p.id=l.ref_id)
			WHEN 'animal' THEN (SELECT 'Animal ' || coalesce(nullif(a.tag, ''), nullif(a.name, ''), a.id::text) FROM animals a WHERE a.id=l.ref_id)
			WHEN 'stock_move' THEN (SELECT i.name FROM stock_moves m JOIN items i ON i.id=m.item_id WHERE m.id=l.ref_id) END,
			'lot_code', (SELECT code FROM lots WHERE id=l.lot_id), 'lot_cold_excursion', (SELECT cold_excursion FROM lots WHERE id=l.lot_id))
		ORDER BY l.sort, l.created_at) FROM trip_loads l WHERE l.trip_id=t.id), '[]'),
	'excursions', coalesce((SELECT jsonb_agg(to_jsonb(e) - 'org_id' ORDER BY e.started_at) FROM trip_excursions e WHERE e.trip_id=t.id), '[]'),
	'meters', coalesce((SELECT jsonb_agg(jsonb_build_object('id', mt.id, 'name', mt.name, 'device_id', mt.device_id,
			'device_name', (SELECT name FROM devices WHERE id=mt.device_id), 'last_value', mt.last_value, 'last_ts', mt.last_ts) ORDER BY mt.created_at)
		FROM meters mt WHERE mt.org_id=t.org_id AND mt.target_type='trip' AND mt.target_id=t.id AND mt.kind='cargo_temp' AND mt.deleted_at IS NULL), '[]'))`

var tripSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"status": {Column: "t.status", Type: listquery.Text}, "farm_id": {Column: "t.farm_id", Type: listquery.UUID},
		"vehicle_id": {Column: "t.vehicle_id", Type: listquery.UUID}, "transporter_id": {Column: "t.transporter_id", Type: listquery.UUID},
		"driver_id": {Column: "t.driver_id", Type: listquery.UUID}, "planned_at": {Column: "t.planned_at", Type: listquery.Time},
		"cold_excursion": {Column: "t.cold_excursion", Type: listquery.Bool}},
	Sorts: map[string]listquery.Field{"planned_at": {Column: "t.planned_at", Type: listquery.Time}, "code": {Column: "t.code", Type: listquery.Text},
		"updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	SearchColumn: "t.search",
	DefaultSort:  "-planned_at", IDColumn: "t.id",
}

func (m *Module) fetchTrip(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	j, err := fetch(c, q, tripDetail, tripFrom, "t.deleted_at IS NULL", id, moneyPost(c, "freight"))
	if err != nil {
		return nil, err
	}
	// manual readings further apart than an hour leave gaps (RULES §17); a logger's spacing is its own
	var manual bool
	if err := q.QueryRow(c, `SELECT EXISTS (SELECT 1 FROM meters WHERE org_id=$1 AND target_type='trip' AND target_id=$2 AND kind='cargo_temp'
		AND device_id IS NULL AND deleted_at IS NULL)`, httpx.OrgID(c), id).Scan(&manual); err != nil {
		return nil, err
	}
	rs, err := coldchain.TripReadings(c, q, httpx.OrgID(c), id)
	if err != nil {
		return nil, err
	}
	var row map[string]any
	if err := json.Unmarshal(j, &row); err != nil {
		return nil, err
	}
	gaps := []map[string]any{}
	if manual {
		for _, g := range coldchain.Gaps(rs) {
			gaps = append(gaps, map[string]any{"from": g[0], "to": g[1], "minutes": int(g[1].Sub(g[0]).Minutes())})
		}
	}
	row["gaps"] = gaps
	sum := map[string]any{"count": len(rs)}
	if len(rs) > 0 {
		lo, hi := rs[0].Value, rs[0].Value
		for _, r := range rs {
			lo, hi = math.Min(lo, r.Value), math.Max(hi, r.Value)
		}
		sum["min"], sum["max"], sum["first_ts"], sum["last_ts"], sum["last"] = lo, hi, rs[0].TS, rs[len(rs)-1].TS, rs[len(rs)-1].Value
	}
	row["readings"] = sum
	return json.Marshal(row)
}

func (m *Module) listTrips(c fiber.Ctx) error {
	return m.page(c, tripSpec, tripSel, tripFrom, "t.org_id = $1 AND t.deleted_at IS NULL", moneyPost(c, "freight"))
}

func (m *Module) getTrip(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	j, err := m.fetchTrip(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func validTS(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil && t.Year() >= 2000 && t.Before(time.Now().AddDate(2, 0, 0))
}

// checkTrip validates the request into column values (creating: farm and planned time default).
func (m *Module) checkTrip(c fiber.Ctx, q db.Querier, in *tripIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	for _, ref := range []struct {
		o          opt[uuid.UUID]
		key, table string
	}{{in.FarmID, "farm_id", "farms"}, {in.VehicleID, "vehicle_id", "assets"}, {in.TransporterID, "transporter_id", "parties"},
		{in.DriverID, "driver_id", "people"}} {
		if !ref.o.Set {
			continue
		}
		if ref.key == "farm_id" && ref.o.Null {
			f["farm_id"] = "required"
			continue
		}
		if !ref.o.Null {
			if ok, err := inOrg(c, q, ref.table, ref.o.V); err != nil {
				return nil, err
			} else if !ok {
				f[ref.key] = "invalid"
			}
		}
		v[ref.key] = ref.o.val()
	}
	if creating && !in.FarmID.Set {
		var farm uuid.UUID // the org's first farm
		err := q.QueryRow(c, `SELECT id FROM farms WHERE org_id=$1 AND deleted_at IS NULL ORDER BY created_at, id LIMIT 1`, httpx.OrgID(c)).Scan(&farm)
		if errors.Is(err, pgx.ErrNoRows) {
			f["farm_id"] = "required"
		} else if err != nil {
			return nil, err
		} else {
			v["farm_id"] = farm
		}
	}
	if v["vehicle_id"] != nil && v["transporter_id"] != nil {
		f["transporter_id"] = "with_vehicle"
	}
	for _, p := range []struct {
		typ  opt[string]
		id   opt[uuid.UUID]
		side string
	}{{in.FromType, in.FromID, "from"}, {in.ToType, in.ToID, "to"}} {
		if !p.typ.Set && !p.id.Set {
			continue
		}
		if p.typ.Null || p.typ.V == "" || p.id.Null || !p.id.Set {
			v[p.side+"_type"], v[p.side+"_id"] = nil, nil
			continue
		}
		table, ok := tripPlaces[p.typ.V]
		if !ok {
			f[p.side+"_type"] = "invalid"
			continue
		}
		if ok, err := inOrg(c, q, table, p.id.V); err != nil {
			return nil, err
		} else if !ok {
			f[p.side+"_id"] = "invalid"
		}
		v[p.side+"_type"], v[p.side+"_id"] = p.typ.V, p.id.V
	}
	text(in.VehicleNo, "vehicle_no", 20, f, v)
	if s, ok := v["vehicle_no"].(string); ok {
		v["vehicle_no"] = strings.ToUpper(strings.ReplaceAll(s, " ", ""))
	}
	text(in.FromText, "from_text", 200, f, v)
	text(in.ToText, "to_text", 200, f, v)
	text(in.Notes, "notes", 2000, f, v)
	if in.PlannedAt.Set && !in.PlannedAt.Null {
		if t, ok := validTS(in.PlannedAt.V); ok {
			v["planned_at"] = t
		} else {
			f["planned_at"] = "invalid"
		}
	} else if creating || in.PlannedAt.Set {
		v["planned_at"] = time.Now()
	}
	nums := []struct {
		o       opt[float64]
		key     string
		lo, max float64
	}{{in.OdoStart, "odo_start", 0, 1e8}, {in.OdoEnd, "odo_end", 0, 1e8}, {in.FuelL, "fuel_l", 0, 100000}, {in.Freight, "freight", 0, 1e12},
		{in.TempMin, "temp_min", -60, 60}, {in.TempMax, "temp_max", -60, 60}}
	for _, n := range nums {
		if !n.o.Set {
			continue
		}
		if n.o.Null {
			v[n.key] = nil
			continue
		}
		if math.IsNaN(n.o.V) || n.o.V < n.lo || n.o.V > n.max {
			f[n.key] = "invalid"
			continue
		}
		v[n.key] = r2(n.o.V)
	}
	if lo, ok := v["temp_min"].(float64); ok {
		if hi, ok := v["temp_max"].(float64); ok && hi < lo {
			f["temp_max"] = "below_min"
		}
	}
	if lo, ok := v["odo_start"].(float64); ok {
		if hi, ok := v["odo_end"].(float64); ok && hi < lo {
			f["odo_end"] = "below_start"
		}
	}
	if in.TempMin.Set || in.TempMax.Set {
		if v["temp_min"] == nil && v["temp_max"] == nil && (in.TempMin.Set || in.TempMax.Set) && in.TempMin.Null && in.TempMax.Null {
			v["temp_source"] = nil // cleared: the catalogue default applies again
		} else {
			v["temp_source"] = "trip"
		}
	}
	if in.FreightBy.Set {
		if !in.FreightBy.Null && in.FreightBy.V != "farm" && in.FreightBy.V != "buyer" {
			f["freight_by"] = "invalid"
		}
		v["freight_by"] = in.FreightBy.val()
	}
	if _, ok := v["freight"]; ok && !perm.FromCtx(c).SeeMoney {
		return nil, httpx.Err(403, "forbidden", "You cannot record money")
	}
	deviceTime(in.DeviceTime, v)
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

// addLoad resolves one load against its source (in the org) and inserts it.
func addLoad(c fiber.Ctx, tx pgx.Tx, trip uuid.UUID, l tripLoadIn, sort int, key string) error {
	org := httpx.OrgID(c)
	if !slices.Contains(tripLoadRefs, l.RefType) {
		return validation(map[string]string{key + ".ref_type": "invalid"})
	}
	var lot *uuid.UUID
	var qty *float64
	var unit string
	var q string
	switch l.RefType {
	case "sale_line":
		q = `SELECT sl.lot_id, sl.qty::float8, lo.unit FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id JOIN lots lo ON lo.id=sl.lot_id
			WHERE sl.id=$1 AND sl.org_id=$2 AND s.deleted_at IS NULL AND s.status NOT IN ('cancelled','rejected')`
	case "lot":
		q = `SELECT id, nullif(qty_left, 0)::float8, unit FROM lots WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`
	case "purchase":
		q = `SELECT NULL::uuid, NULL::float8, '' FROM purchases WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`
	case "animal":
		q = `SELECT NULL::uuid, 1::float8, 'head' FROM animals WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`
	case "stock_move":
		q = `SELECT NULL::uuid, abs(m.qty)::float8, i.unit FROM stock_moves m JOIN items i ON i.id=m.item_id WHERE m.id=$1 AND m.org_id=$2`
	}
	err := tx.QueryRow(c, q, l.RefID, org).Scan(&lot, &qty, &unit)
	if errors.Is(err, pgx.ErrNoRows) {
		return validation(map[string]string{key + ".ref_id": "invalid"})
	}
	if err != nil {
		return err
	}
	if l.Qty != nil {
		if *l.Qty <= 0 || math.IsNaN(*l.Qty) || *l.Qty > 1e9 {
			return validation(map[string]string{key + ".qty": "invalid"})
		}
		qty = l.Qty
	}
	if l.Unit != "" {
		unit = l.Unit
	}
	if len([]rune(unit)) > 20 || len([]rune(l.Note)) > 200 {
		return validation(map[string]string{key + ".note": "too_long"})
	}
	_, err = tx.Exec(c, `INSERT INTO trip_loads(org_id, trip_id, ref_type, ref_id, lot_id, qty, unit, note, sort, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`, org, trip, l.RefType, l.RefID, lot, qty, unit, strings.TrimSpace(l.Note), sort, httpx.UserID(c))
	if err != nil && strings.Contains(err.Error(), "SQLSTATE 23505") {
		return validation(map[string]string{key + ".ref_id": "duplicate"})
	}
	return err
}

// catalogueRange sets a trip's range from its lots' crops (narrowest overlap) unless the trip set its own.
func catalogueRange(c fiber.Ctx, tx pgx.Tx, trip uuid.UUID) error {
	_, err := tx.Exec(c, `UPDATE trips t SET temp_min=r.lo, temp_max=r.hi, temp_source=CASE WHEN r.lo IS NULL AND r.hi IS NULL THEN NULL ELSE 'catalogue' END
		FROM (SELECT max((ci.attrs->>'store_temp_min')::numeric) AS lo, min((ci.attrs->>'store_temp_max')::numeric) AS hi
			FROM trip_loads l JOIN lots lo ON lo.id=l.lot_id JOIN catalog_items ci ON ci.id=lo.crop_id
			WHERE l.trip_id=$1 AND jsonb_typeof(ci.attrs->'store_temp_min')='number' AND jsonb_typeof(ci.attrs->'store_temp_max')='number') r
		WHERE t.id=$1 AND t.org_id=$2 AND coalesce(t.temp_source, 'catalogue') = 'catalogue'
		  AND (r.lo IS NULL OR r.hi IS NULL OR r.lo <= r.hi)
		  AND (t.temp_min, t.temp_max) IS DISTINCT FROM (r.lo, r.hi)`, trip, httpx.OrgID(c))
	return err
}

func (m *Module) createTrip(c fiber.Ctx) error {
	var in tripIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if len(in.Loads) > 200 {
		return validation(map[string]string{"loads": "too_long"})
	}
	org := httpx.OrgID(c)
	if in.ID.Set && !in.ID.Null { // an offline retry of a trip already saved
		if ok, err := exists(c, m.d.DB, `SELECT 1 FROM trips WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.ID.V, org); err != nil {
			return err
		} else if ok {
			j, err := m.fetchTrip(c, m.d.DB, in.ID.V)
			if err != nil {
				return err
			}
			return sendJSON(c, 200, j)
		}
	}
	v, err := m.checkTrip(c, m.d.DB, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var code string
		if err := tx.QueryRow(c, `SELECT doc_next_no($1, 'TRP', org_today($1))`, org).Scan(&code); err != nil {
			return nil, err
		}
		v["code"] = code
		id, err := insertRow(c, tx, "trips", in.ID, v)
		if err != nil {
			return nil, err
		}
		for i, l := range in.Loads {
			if err := addLoad(c, tx, id, l, i, "loads."+itoa(i)); err != nil {
				return nil, err
			}
		}
		if err := catalogueRange(c, tx, id); err != nil {
			return nil, err
		}
		return m.fetchTrip(c, tx, id)
	})
}

func (m *Module) updateTrip(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in tripIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkTrip(c, m.d.DB, &in, false)
	if err != nil {
		return err
	}
	return send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		var status string
		cur, err := lock(c, tx, "trips", id, &status)
		if err != nil {
			return nil, err
		}
		if status == "cancelled" {
			return nil, httpx.Err(409, "trip_closed", "This trip was cancelled")
		}
		// pairs split across the request and the stored row
		var bad string
		if err := tx.QueryRow(c, `SELECT CASE
				WHEN coalesce($2::uuid, vehicle_id) IS NOT NULL AND coalesce($3::uuid, transporter_id) IS NOT NULL AND NOT ($4 OR $5) THEN 'transporter_id'
				WHEN coalesce($6::numeric, temp_max) < coalesce($7::numeric, temp_min) THEN 'temp_max'
				WHEN coalesce($8::numeric, odo_end) < coalesce($9::numeric, odo_start) THEN 'odo_end' ELSE '' END FROM trips WHERE id=$1`,
			id, v["vehicle_id"], v["transporter_id"], in.VehicleID.Set && in.VehicleID.Null, in.TransporterID.Set && in.TransporterID.Null,
			v["temp_max"], v["temp_min"], v["odo_end"], v["odo_start"]).Scan(&bad); err != nil {
			return nil, err
		} else if bad != "" {
			return nil, validation(map[string]string{bad: "invalid"})
		}
		fetchFn := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) { return m.fetchTrip(c, q, id) }
		if err := updateRow(c, tx, "trips", id, in.Version, cur, v, fetchFn); err != nil {
			return nil, err
		}
		if err := catalogueRange(c, tx, id); err != nil {
			return nil, err
		}
		if err := coldchain.Check(c, tx, httpx.OrgID(c), id); err != nil {
			return nil, err
		}
		return m.fetchTrip(c, tx, id)
	}))
}

func (m *Module) deleteTrip(c fiber.Ctx) error {
	return m.softDelete(c, "trips", func(tx pgx.Tx, id uuid.UUID) error {
		var status string
		if err := tx.QueryRow(c, `SELECT status FROM trips WHERE id=$1`, id).Scan(&status); err != nil {
			return err
		}
		if status == "en_route" || status == "delivered" {
			return httpx.Err(409, "trip_started", "A trip on the road or delivered cannot be deleted; cancel it instead")
		}
		return nil
	})
}

type tripMoveIn struct {
	At              string     `json:"at"`
	OdoStart        *float64   `json:"odo_start"`
	OdoEnd          *float64   `json:"odo_end"`
	FuelL           *float64   `json:"fuel_l"`
	Freight         *float64   `json:"freight"`
	ReceivedBy      *string    `json:"received_by"`
	ProofDocumentID *uuid.UUID `json:"proof_document_id"`
	Condition       *string    `json:"condition"`
	Notes           *string    `json:"notes"`
}

// move runs a status change: from the allowed states to `to`; already at `to` returns the trip (a retried offline call).
func (m *Module) move(c fiber.Ctx, to string, from []string, fill func(in *tripMoveIn, at time.Time, f map[string]string, v map[string]any) error) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in tripMoveIn
	if len(c.Body()) > 0 {
		if err := c.Bind().Body(&in); err != nil {
			return bad()
		}
	}
	at := time.Now()
	f, v := map[string]string{}, map[string]any{"status": to}
	if in.At != "" {
		t, ok := validTS(in.At)
		if !ok || t.After(time.Now().Add(time.Hour)) {
			f["at"] = "invalid"
		}
		at = t
	}
	if fill != nil {
		if err := fill(&in, at, f, v); err != nil {
			return err
		}
	}
	if len(f) > 0 {
		return validation(f)
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	return m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		var status string
		if _, err := lock(c, tx, "trips", id, &status); err != nil {
			return nil, err
		}
		if status == to {
			return m.fetchTrip(c, tx, id)
		}
		if !slices.Contains(from, status) {
			return nil, httpx.Err(409, "trip_status", "This trip is "+strings.ReplaceAll(status, "_", " "))
		}
		if to == "delivered" && status == "planned" { // delivered without a departure: left when it arrived
			v["departed_at"] = at
		}
		sets, args := []string{"version = version + 1", "updated_by = $3"}, []any{id, org, by}
		for k, x := range v {
			args = append(args, x)
			sets = append(sets, k+" = $"+itoa(len(args)))
		}
		if _, err := tx.Exec(c, `UPDATE trips SET `+strings.Join(sets, ", ")+` WHERE id=$1 AND org_id=$2`, args...); err != nil {
			if strings.Contains(err.Error(), "SQLSTATE 23514") {
				return nil, validation(map[string]string{"at": "invalid"})
			}
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "trips", EntityID: id, Op: "update", By: by, Diff: v}); err != nil {
			return nil, err
		}
		if err := coldchain.Check(c, tx, org, id); err != nil {
			return nil, err
		}
		return m.fetchTrip(c, tx, id)
	})
}

func nonNeg(p *float64, key string, max float64, f map[string]string, v map[string]any) {
	if p == nil {
		return
	}
	if *p < 0 || *p > max || math.IsNaN(*p) {
		f[key] = "invalid"
		return
	}
	v[key] = r2(*p)
}

func (m *Module) departTrip(c fiber.Ctx) error {
	return m.move(c, "en_route", []string{"planned"}, func(in *tripMoveIn, at time.Time, f map[string]string, v map[string]any) error {
		v["departed_at"] = at
		nonNeg(in.OdoStart, "odo_start", 1e8, f, v)
		return nil
	})
}

func (m *Module) deliverTrip(c fiber.Ctx) error {
	return m.move(c, "delivered", []string{"planned", "en_route"}, func(in *tripMoveIn, at time.Time, f map[string]string, v map[string]any) error {
		v["arrived_at"] = at
		nonNeg(in.OdoEnd, "odo_end", 1e8, f, v)
		nonNeg(in.FuelL, "fuel_l", 100000, f, v)
		if in.Freight != nil {
			if !perm.FromCtx(c).SeeMoney {
				return httpx.Err(403, "forbidden", "You cannot record money")
			}
			nonNeg(in.Freight, "freight", 1e12, f, v)
		}
		if in.ReceivedBy != nil {
			s := strings.TrimSpace(*in.ReceivedBy)
			if len([]rune(s)) > 120 {
				f["received_by"] = "too_long"
			}
			v["received_by"] = s
		}
		if in.Condition != nil {
			if !slices.Contains(tripCondition, *in.Condition) {
				f["condition"] = "invalid"
			}
			v["condition"] = *in.Condition
		}
		if in.Notes != nil {
			if len([]rune(*in.Notes)) > 2000 {
				f["notes"] = "too_long"
			}
			v["notes"] = *in.Notes
		}
		if in.ProofDocumentID != nil {
			if ok, err := inOrg(c, m.d.DB, "documents", *in.ProofDocumentID); err != nil {
				return err
			} else if !ok {
				f["proof_document_id"] = "invalid"
			}
			v["proof_document_id"] = *in.ProofDocumentID
		}
		return nil
	})
}

func (m *Module) cancelTrip(c fiber.Ctx) error {
	return m.move(c, "cancelled", []string{"planned", "en_route"}, nil)
}

func (m *Module) addTripLoad(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in tripLoadIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var status string
		if _, err := lock(c, tx, "trips", id, &status); err != nil {
			return nil, err
		}
		if status == "delivered" || status == "cancelled" {
			return nil, httpx.Err(409, "trip_closed", "This trip is closed")
		}
		var n int
		if err := tx.QueryRow(c, `SELECT count(*) FROM trip_loads WHERE trip_id=$1`, id).Scan(&n); err != nil {
			return nil, err
		}
		if n >= 200 {
			return nil, validation(map[string]string{"loads": "too_long"})
		}
		if err := addLoad(c, tx, id, in, n, "load"); err != nil {
			return nil, err
		}
		if err := m.touchTrip(c, tx, id, map[string]any{"load_added": in.RefType + ":" + in.RefID.String()}); err != nil {
			return nil, err
		}
		return m.fetchTrip(c, tx, id)
	})
}

func (m *Module) deleteTripLoad(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	lid, err := idParam(c, "lid")
	if err != nil {
		return err
	}
	return m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		var status string
		if _, err := lock(c, tx, "trips", id, &status); err != nil {
			return nil, err
		}
		if status == "delivered" || status == "cancelled" {
			return nil, httpx.Err(409, "trip_closed", "This trip is closed")
		}
		tag, err := tx.Exec(c, `DELETE FROM trip_loads WHERE id=$1 AND trip_id=$2 AND org_id=$3`, lid, id, httpx.OrgID(c))
		if err != nil {
			return nil, err
		}
		if tag.RowsAffected() == 0 {
			return nil, httpx.ErrNotFound
		}
		if err := m.touchTrip(c, tx, id, map[string]any{"load_removed": lid}); err != nil {
			return nil, err
		}
		return m.fetchTrip(c, tx, id)
	})
}

// touchTrip bumps the version after a load change, re-derives the catalogue range and re-judges the cargo.
func (m *Module) touchTrip(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, diff map[string]any) error {
	org, by := httpx.OrgID(c), httpx.UserID(c)
	if _, err := tx.Exec(c, `UPDATE trips SET version=version+1, updated_by=$3 WHERE id=$1 AND org_id=$2`, id, org, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "trips", EntityID: id, Op: "update", By: by, Diff: diff}); err != nil {
		return err
	}
	if err := catalogueRange(c, tx, id); err != nil {
		return err
	}
	return coldchain.Check(c, tx, org, id)
}

type tripReadingIn struct {
	ID         *uuid.UUID `json:"id"`
	TS         string     `json:"ts"`
	Value      *float64   `json:"value"`
	DeviceTime string     `json:"device_time"`
}

// addTripReading records a hand-typed cargo temperature (the trip's manual meter is made on first use).
func (m *Module) addTripReading(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	var in tripReadingIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f := map[string]string{}
	ts := time.Now()
	if in.TS != "" {
		t, ok := validTS(in.TS)
		if !ok || t.After(time.Now().Add(time.Hour)) {
			f["ts"] = "invalid"
		}
		ts = t
	}
	if in.Value == nil || math.IsNaN(*in.Value) || *in.Value < -60 || *in.Value > 60 {
		f["value"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var status, code string
		var farm uuid.UUID
		if err := tx.QueryRow(c, `SELECT status, code, farm_id FROM trips WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, org).
			Scan(&status, &code, &farm); errors.Is(err, pgx.ErrNoRows) {
			return nil, httpx.ErrNotFound
		} else if err != nil {
			return nil, err
		}
		if in.ID != nil { // offline retry
			if ok, err := exists(c, tx, `SELECT 1 FROM readings WHERE id=$1 AND org_id=$2`, *in.ID, org); err != nil {
				return nil, err
			} else if ok {
				return m.fetchTrip(c, tx, id)
			}
		}
		if status == "cancelled" {
			return nil, httpx.Err(409, "trip_closed", "This trip was cancelled")
		}
		var meter uuid.UUID
		err := tx.QueryRow(c, `SELECT id FROM meters WHERE org_id=$1 AND target_type='trip' AND target_id=$2 AND kind='cargo_temp'
			AND device_id IS NULL AND deleted_at IS NULL ORDER BY created_at LIMIT 1`, org, id).Scan(&meter)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(c, `INSERT INTO meters(org_id, farm_id, kind, name, unit, target_type, target_id, created_by, updated_by)
				VALUES ($1,$2,'cargo_temp',$3,'°C','trip',$4,$5,$5) RETURNING id`, org, farm, "Cargo temperature "+code, id, by).Scan(&meter)
		}
		if err != nil {
			return nil, err
		}
		rid := uuid.Must(uuid.NewV7())
		if in.ID != nil {
			rid = *in.ID
		}
		var dt any
		if t, err := time.Parse(time.RFC3339, in.DeviceTime); err == nil {
			dt = t
		}
		if _, err := tx.Exec(c, `INSERT INTO readings(id, org_id, meter_id, ts, value, source, created_by, updated_by, device_time)
			VALUES ($1,$2,$3,$4,$5,'manual',$6,$6,$7)`, rid, org, meter, ts, *in.Value, by, dt); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(c, `UPDATE meters SET last_value=$3, last_ts=$4 WHERE id=$1 AND org_id=$2 AND (last_ts IS NULL OR last_ts <= $4)`,
			meter, org, *in.Value, ts); err != nil {
			return nil, err
		}
		if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "readings", EntityID: rid, Op: "create", By: by,
			Diff: map[string]any{"meter_id": meter, "ts": ts, "value": *in.Value}}); err != nil {
			return nil, err
		}
		if err := coldchain.Check(c, tx, org, id); err != nil {
			return nil, err
		}
		return m.fetchTrip(c, tx, id)
	})
}

// tripReadings lists the trip's cargo readings in its window (oldest first, at most 2000).
func (m *Module) tripReadings(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	if ok, err := inOrg(c, m.d.DB, "trips", id); err != nil {
		return err
	} else if !ok {
		return httpx.ErrNotFound
	}
	var j json.RawMessage
	err = m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(x ORDER BY x->>'ts'), '[]') FROM (
		SELECT jsonb_build_object('id', r.id, 'ts', r.ts, 'value', r.value, 'source', r.source, 'meter_id', r.meter_id) AS x
		FROM readings r JOIN meters mt ON mt.id=r.meter_id JOIN trips t ON t.id=mt.target_id
		WHERE r.org_id=$1 AND mt.org_id=$1 AND mt.target_type='trip' AND mt.target_id=$2 AND mt.kind='cargo_temp' AND mt.deleted_at IS NULL
		  AND r.deleted_at IS NULL AND r.ts >= coalesce(t.departed_at, t.planned_at) - interval '1 hour'
		  AND (t.arrived_at IS NULL OR r.ts <= t.arrived_at + interval '1 hour')
		ORDER BY r.ts DESC LIMIT 2000) s`, org, id).Scan(&j)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": j})
}
