package server

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/sensors/sim"
)

func jsonText(t *testing.T, v any) string {
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// TestTripsB4 is the M13-B4 milestone check: a trip carries a sale line and a lot; the lot's crop gives the
// catalogue range, the trip overrides it to 2–8 °C; a simulated logger placed on the trip goes 9 °C for 40 min →
// an excursion, a high alert at once (inside the ingest) and the lot flagged (lot, trace and recall); manual
// readings an hour and a half apart show a gap; the trip is delivered with proof and its freight lands in the P&L.
// Also: offline retries (create / depart / deliver), status rules, money hidden without see_money, tenancy,
// permissions, the export, the sale no longer storing transport, and the back-fill of old sale transport.
func TestTripsB4(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	enrol := func(code string) string {
		st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
			"code": code, "name": "Farm " + code, "country_code": "IN", "region_id": state,
			"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		o := out["owner"].(map[string]any)
		return signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	}
	a, b := enrol("trucking"), enrol("rivaltrucking")
	var org uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM orgs WHERE code='trucking'`).Scan(&org))
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_id=(SELECT id FROM plans WHERE code='large') WHERE code IN ('trucking','rivaltrucking')`)
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE id=$1)`, org)
	require.NoError(t, err)
	req := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, "%s %s: %v", method, path, out)
		return out
	}
	one := func(q string, args ...any) string {
		t.Helper()
		var v string
		require.NoError(t, d.DB.QueryRow(ctx, q, args...).Scan(&v))
		return v
	}
	field := func(out map[string]any, k string) any {
		e, _ := out["error"].(map[string]any)
		fs, _ := e["fields"].(map[string]any)
		return fs[k]
	}
	code := func(out map[string]any) any { return out["error"].(map[string]any)["code"] }
	lookup := func(list, c string) string {
		return one(`SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, c)
	}
	balance := func(key string) float64 {
		t.Helper()
		for _, x := range req(a, "GET", "/v1/ledger/accounts", nil, 200)["items"].([]any) {
			acc := x.(map[string]any)
			if acc["system_key"] == key {
				return acc["balance"].(float64)
			}
		}
		return 0
	}
	roles := req(a, "GET", "/v1/org/roles", nil, 200)["items"].([]any)
	member := func(name, login, role string) string {
		var rid any
		for _, r := range roles {
			if r.(map[string]any)["name"] == role {
				rid = r.(map[string]any)["id"]
			}
		}
		out := req(a, "POST", "/v1/org/members", map[string]any{"name": name, "login": login, "role_id": rid, "age_confirmed": true}, 201)
		uid := out["member"].(map[string]any)["id"].(string)
		_, err := d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
		require.NoError(t, err)
		tok, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
		require.NoError(t, err)
		return tok
	}
	keeper := member("Kamla", "kamla", "Storekeeper")
	viewer := member("Vik", "vik", "Viewer")
	worker := member("Ravi", "ravi", "Field worker")

	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	block := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"}, 201)
	fld := req(a, "POST", "/v1/fields", map[string]any{"block_id": block["id"], "name": "Vineyard"}, 201)
	coldRoom := req(a, "POST", "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "store"), "name": "Cold room"}, 201)
	buyer := req(a, "POST", "/v1/parties", map[string]any{"kind": "buyer", "name": "Fresh Exports"}, 201)
	hauler := req(a, "POST", "/v1/parties", map[string]any{"kind": "transporter", "name": "Reefer Lines"}, 201)
	driver := req(a, "POST", "/v1/people", map[string]any{"name": "Suresh", "type": "permanent"}, 201)
	bFarm := req(b, "POST", "/v1/farms", map[string]any{"name": "Rival"}, 201)
	bParty := req(b, "POST", "/v1/parties", map[string]any{"kind": "transporter", "name": "Theirs"}, 201)

	grapes := one(`SELECT id::text FROM catalog_items WHERE kind='crop' AND name='Grapes' AND origin_org_id IS NULL`)
	lot := req(a, "POST", "/v1/lots", map[string]any{"qty": 20, "unit": "kg", "sources": []any{map[string]any{"field_id": fld["id"]}}}, 201)
	lot2 := req(a, "POST", "/v1/lots", map[string]any{"qty": 50, "unit": "kg", "sources": []any{map[string]any{"field_id": fld["id"]}}}, 201)
	_, err = d.DB.Exec(ctx, `UPDATE lots SET crop_id=$1 WHERE id = ANY($2)`, grapes, []string{lot["id"].(string), lot2["id"].(string)})
	require.NoError(t, err)
	sale := req(a, "POST", "/v1/sales", map[string]any{"party_id": buyer["id"], "invoice_no": "EX-1", "transporter_id": hauler["id"], "vehicle_no": "MH12XY0001",
		"lines": []any{map[string]any{"lot_id": lot2["id"], "qty": 40, "price": 90}}}, 201)
	require.Nil(t, sale["transporter_name"], "transport is on the trip now")
	require.Equal(t, "", sale["vehicle_no"])
	saleLine := sale["lines"].([]any)[0].(map[string]any)["id"]

	// ---- validation and tenancy
	out := req(a, "POST", "/v1/trips", map[string]any{"transporter_id": bParty["id"]}, 422)
	require.Equal(t, "invalid", field(out, "transporter_id"), "another org's party")
	out = req(a, "POST", "/v1/trips", map[string]any{"farm_id": bFarm["id"]}, 422)
	require.Equal(t, "invalid", field(out, "farm_id"))
	out = req(a, "POST", "/v1/trips", map[string]any{"temp_min": 8, "temp_max": 2}, 422)
	require.Equal(t, "below_min", field(out, "temp_max"))
	out = req(a, "POST", "/v1/trips", map[string]any{"loads": []any{map[string]any{"ref_type": "lot", "ref_id": uuid.NewString()}}}, 422)
	require.Equal(t, "invalid", field(out, "loads.0.ref_id"))
	vehicle := req(a, "POST", "/v1/assets", map[string]any{"farm_id": farm["id"], "type": lookup("asset_type", "vehicle"), "name": "Tata Ace"}, 201)
	out = req(a, "POST", "/v1/trips", map[string]any{"vehicle_id": vehicle["id"], "transporter_id": hauler["id"]}, 422)
	require.Equal(t, "with_vehicle", field(out, "transporter_id"))
	req(worker, "GET", "/v1/trips", nil, 404)
	req(viewer, "POST", "/v1/trips", map[string]any{}, 403)

	// ---- create (offline id; retried → same trip) with a sale line and a lot; the catalogue gives grapes' 0–2 °C
	tripID := uuid.Must(uuid.NewV7()).String()
	body := map[string]any{"id": tripID, "transporter_id": hauler["id"], "vehicle_no": "mh 12 xy 0001", "driver_id": driver["id"],
		"from_type": "feature", "from_id": coldRoom["id"], "to_type": "party", "to_id": buyer["id"], "to_text": "Vashi APMC",
		"freight": 1500, "freight_by": "farm",
		"loads": []any{map[string]any{"ref_type": "sale_line", "ref_id": saleLine}, map[string]any{"ref_type": "lot", "ref_id": lot["id"], "qty": 15}}}
	req(keeper, "POST", "/v1/trips", body, 403) // freight is money
	trip := req(a, "POST", "/v1/trips", body, 201)
	require.Equal(t, tripID, trip["id"])
	require.Regexp(t, `^TRP\d{2}-0001$`, trip["code"])
	require.Equal(t, "MH12XY0001", trip["vehicle_no"])
	require.Equal(t, "Reefer Lines", trip["transporter_name"])
	require.Equal(t, "Suresh", trip["driver_name"])
	require.Equal(t, "Cold room", trip["from_name"])
	require.Equal(t, "Fresh Exports", trip["to_name"])
	require.Equal(t, farm["id"], trip["farm_id"], "the org's farm by default")
	require.Equal(t, "planned", trip["status"])
	require.Equal(t, 1500.0, trip["freight"])
	_, hidden := req(keeper, "GET", "/v1/trips/"+tripID, nil, 200)["freight"]
	require.False(t, hidden, "the storekeeper cannot see money")
	require.Equal(t, 0.0, trip["temp_min"])
	require.Equal(t, 2.0, trip["temp_max"])
	require.Equal(t, "catalogue", trip["temp_source"])
	loads := trip["loads"].([]any)
	require.Len(t, loads, 2)
	require.Equal(t, 40.0, loads[0].(map[string]any)["qty"], "the sale line's qty")
	require.Equal(t, lot2["code"], loads[0].(map[string]any)["lot_code"])
	require.Equal(t, 15.0, loads[1].(map[string]any)["qty"])
	again := req(a, "POST", "/v1/trips", body, 200)
	require.Equal(t, tripID, again["id"], "a retried offline create")
	require.Equal(t, "1", one(`SELECT count(*)::text FROM trips WHERE org_id=$1 AND legacy_sale_id IS NULL`, org))
	req(b, "GET", "/v1/trips/"+tripID, nil, 404)
	req(b, "POST", "/v1/trips/"+tripID+"/depart", map[string]any{}, 404)
	req(a, "GET", "/v1/trips/"+tripID, nil, 200)
	require.Equal(t, 1500.0, req(a, "GET", "/v1/trips/"+tripID, nil, 200)["freight"])
	list := req(viewer, "GET", "/v1/trips?status=planned", nil, 200)["items"].([]any)
	require.Len(t, list, 1)
	require.Len(t, req(a, "GET", "/v1/sales/"+sale["id"].(string), nil, 200)["trips"], 1)

	// ---- the trip's own range (2–8 °C) overrides the catalogue; load add/remove
	trip = req(a, "PATCH", "/v1/trips/"+tripID, map[string]any{"temp_min": 2, "temp_max": 8, "version": trip["version"]}, 200)
	require.Equal(t, "trip", trip["temp_source"])
	req(a, "PATCH", "/v1/trips/"+tripID, map[string]any{"notes": "x", "version": 1}, 409)
	animalLess := req(a, "POST", "/v1/trips/"+tripID+"/loads", map[string]any{"ref_type": "lot", "ref_id": lot["id"]}, 422)
	require.Equal(t, "duplicate", field(animalLess, "load.ref_id"))
	extra := req(a, "POST", "/v1/items", map[string]any{"name": "Crates", "category": lookup("item_category", "other"), "unit": "kg"}, 201)
	req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": extra["id"], "kind": "purchase_in", "qty": 30, "unit": "kg"}, 201)
	trip = req(a, "POST", "/v1/trips/"+tripID+"/loads", map[string]any{"ref_type": "stock_move", "ref_id": one(`SELECT id::text FROM stock_moves WHERE item_id=$1`, extra["id"]), "note": "empty crates"}, 201)
	require.Len(t, trip["loads"], 3)
	var crates string
	for _, l := range trip["loads"].([]any) {
		if l.(map[string]any)["ref_type"] == "stock_move" {
			crates = l.(map[string]any)["id"].(string)
			require.Equal(t, "Crates", l.(map[string]any)["label"])
		}
	}
	trip = req(a, "DELETE", "/v1/trips/"+tripID+"/loads/"+crates, nil, 200)
	require.Len(t, trip["loads"], 2)
	require.Equal(t, 2.0, trip["temp_min"], "the trip's range stays")

	// ---- depart two hours ago (retry is harmless); a logger is placed on the trip
	now := time.Now().UTC().Truncate(time.Minute)
	trip = req(a, "POST", "/v1/trips/"+tripID+"/depart", map[string]any{"at": now.Add(-2 * time.Hour).Format(time.RFC3339), "odo_start": 12000}, 200)
	require.Equal(t, "en_route", trip["status"])
	req(a, "POST", "/v1/trips/"+tripID+"/depart", map[string]any{}, 200)
	req(a, "DELETE", "/v1/trips/"+tripID, nil, 409)
	model := one(`SELECT id::text FROM sensor_models WHERE code='cold_chain_logger'`)
	out = req(b, "POST", "/v1/devices", map[string]any{"model_id": model, "ext_id": "c01dc4a100000009", "name": "Theirs",
		"target_type": "trip", "target_id": tripID}, 422)
	require.Equal(t, "invalid", field(out, "target_id"), "another org's trip")
	logger := req(a, "POST", "/v1/devices", map[string]any{"model_id": model, "ext_id": "c01dc4a100000001", "name": "Reefer logger",
		"target_type": "trip", "target_id": tripID}, 201)
	require.Equal(t, "cargo_temp:trip", one(`SELECT kind || ':' || target_type FROM meters WHERE device_id=$1`, logger["id"]))
	at := func(dur time.Duration) func() time.Time { return func() time.Time { return now.Add(dur) } }
	cli := simClient(t, app, logger["token"].(string))
	_, err = sim.Run(cli, sim.Options{N: 30, Now: at(-60 * time.Minute), Set: map[string]float64{"temp": 5}})
	require.NoError(t, err)
	alerts := func() []any { return req(a, "GET", "/v1/alerts?rule=cold_excursion", nil, 200)["items"].([]any) }
	require.Empty(t, alerts())
	// milestone check: 9 °C for 40 minutes on the 2–8 °C load
	_, err = sim.Run(cli, sim.Options{N: 41, Now: at(-10 * time.Minute), Set: map[string]float64{"temp": 9}})
	require.NoError(t, err)
	al := alerts()
	require.Len(t, al, 1, "opened inside the ingest, no job needed")
	require.Equal(t, "high", al[0].(map[string]any)["severity"])
	require.Contains(t, al[0].(map[string]any)["title"], "9 °C for 40 min (range 2–8 °C)")
	trip = req(a, "GET", "/v1/trips/"+tripID, nil, 200)
	require.Equal(t, true, trip["cold_excursion"])
	ex := trip["excursions"].([]any)
	require.Len(t, ex, 1)
	require.Equal(t, true, ex[0].(map[string]any)["ongoing"])
	require.Equal(t, 71.0, trip["readings"].(map[string]any)["count"])
	require.Equal(t, true, req(a, "GET", "/v1/lots/"+lot["id"].(string), nil, 200)["cold_excursion"])
	require.Equal(t, true, req(a, "GET", "/v1/lots/"+lot2["id"].(string), nil, 200)["cold_excursion"], "the sale line's lot")
	tr := req(a, "GET", "/v1/lots/"+lot["id"].(string)+"/trace", nil, 200)
	require.Len(t, tr["trips"], 1)
	require.Len(t, tr["trips"].([]any)[0].(map[string]any)["excursions"], 1)
	rc := req(a, "GET", "/v1/recall?lot_id="+lot2["id"].(string), nil, 200)
	require.Equal(t, 1.0, rc["cold_excursions"])
	// back in range: the excursion closes; the same alert is not opened twice
	_, err = sim.Run(cli, sim.Options{N: 1, Now: at(0), Set: map[string]float64{"temp": 6}})
	require.NoError(t, err)
	trip = req(a, "GET", "/v1/trips/"+tripID, nil, 200)
	ex = trip["excursions"].([]any)
	require.Equal(t, false, ex[0].(map[string]any)["ongoing"])
	require.Equal(t, 50.0, ex[0].(map[string]any)["minutes"], "until the first reading back in range")
	require.Len(t, alerts(), 1)
	require.Empty(t, trip["gaps"], "a logger's spacing is its own")

	// ---- delivery: proof (name, photo document, condition), odometer, fuel; freight to the P&L; retried deliver is harmless
	photo := map[string]any{"id": one(`INSERT INTO documents(org_id, title, type) VALUES ($1, 'Delivery photo', $2) RETURNING id::text`, org, lookup("document_type", "other"))}
	freightBefore := balance("freight")
	out = req(a, "POST", "/v1/trips/"+tripID+"/deliver", map[string]any{"odo_end": 11000}, 422)
	require.Equal(t, "invalid", field(out, "at"), "odometer below the start")
	req(keeper, "POST", "/v1/trips/"+tripID+"/deliver", map[string]any{"freight": 10}, 403)
	trip = req(a, "POST", "/v1/trips/"+tripID+"/deliver", map[string]any{"odo_end": 12180, "fuel_l": 22, "received_by": "R. Patil",
		"proof_document_id": photo["id"], "condition": "good"}, 200)
	require.Equal(t, "delivered", trip["status"])
	require.Equal(t, 180.0, trip["distance_km"])
	require.Equal(t, "R. Patil", trip["received_by"])
	req(a, "POST", "/v1/trips/"+tripID+"/deliver", map[string]any{}, 200)
	// delivery photos are attachments on the trip, gated by trips.* (a storekeeper has no documents.*)
	require.Empty(t, req(keeper, "GET", "/v1/attachments?entity=trips&entity_id="+tripID, nil, 200)["items"])
	req(b, "GET", "/v1/attachments?entity=trips&entity_id="+tripID, nil, 404)
	require.InDelta(t, freightBefore+1500, balance("freight"), 0.001, "freight in the P&L")
	require.Equal(t, "1500", one(`SELECT sum(l.credit)::int::text FROM journal_lines l JOIN journal_entries e ON e.id=l.entry_id
		WHERE e.source_entity='trips' AND e.source_id=$1 AND l.party_id=$2`, tripID, hauler["id"]), "owed to the transporter")
	req(a, "POST", "/v1/trips/"+tripID+"/loads", map[string]any{"ref_type": "lot", "ref_id": lot2["id"]}, 409)
	req(a, "POST", "/v1/trips/"+tripID+"/cancel", map[string]any{}, 409)
	// clearing the lot flag by hand (after a check); setting it by hand is not allowed
	l := req(a, "GET", "/v1/lots/"+lot["id"].(string), nil, 200)
	req(a, "PATCH", "/v1/lots/"+lot["id"].(string), map[string]any{"cold_excursion": true, "version": l["version"]}, 422)
	l = req(a, "PATCH", "/v1/lots/"+lot["id"].(string), map[string]any{"cold_excursion": false, "version": l["version"]}, 200)
	require.Equal(t, false, l["cold_excursion"])

	// ---- manual readings on an own-vehicle trip: gaps over an hour show; cancel reverses nothing (no freight posted)
	t2 := req(a, "POST", "/v1/trips", map[string]any{"vehicle_id": vehicle["id"], "temp_min": 2, "temp_max": 8, "freight": 400}, 201)
	t2id := t2["id"].(string)
	req(a, "POST", "/v1/trips/"+t2id+"/depart", map[string]any{"at": now.Add(-3 * time.Hour).Format(time.RFC3339)}, 200)
	// the logger moves to the next trip: the first trip keeps its readings, the new trip gets fresh meters
	dv := req(a, "GET", "/v1/devices/"+logger["id"].(string), nil, 200)
	req(a, "PATCH", "/v1/devices/"+logger["id"].(string), map[string]any{"target_type": "trip", "target_id": t2id, "version": dv["version"]}, 200)
	require.Equal(t, 72.0, req(a, "GET", "/v1/trips/"+tripID, nil, 200)["readings"].(map[string]any)["count"])
	require.Len(t, req(a, "GET", "/v1/trips/"+t2id, nil, 200)["meters"], 1)
	rid := uuid.Must(uuid.NewV7()).String()
	req(a, "POST", "/v1/trips/"+t2id+"/readings", map[string]any{"id": rid, "ts": now.Add(-150 * time.Minute).Format(time.RFC3339), "value": 4}, 201)
	req(a, "POST", "/v1/trips/"+t2id+"/readings", map[string]any{"id": rid, "ts": now.Add(-150 * time.Minute).Format(time.RFC3339), "value": 4}, 201)
	req(a, "POST", "/v1/trips/"+t2id+"/readings", map[string]any{"ts": now.Add(-60 * time.Minute).Format(time.RFC3339), "value": 5}, 201)
	out = req(a, "POST", "/v1/trips/"+t2id+"/readings", map[string]any{"value": 99}, 422)
	require.Equal(t, "invalid", field(out, "value"))
	t2 = req(a, "GET", "/v1/trips/"+t2id, nil, 200)
	require.Equal(t, 2.0, t2["readings"].(map[string]any)["count"], "the retried reading is not doubled")
	require.Len(t, t2["gaps"], 1)
	require.Equal(t, 90.0, t2["gaps"].([]any)[0].(map[string]any)["minutes"])
	require.Len(t, req(a, "GET", "/v1/trips/"+t2id+"/readings", nil, 200)["items"], 2)
	t2 = req(a, "POST", "/v1/trips/"+t2id+"/cancel", map[string]any{}, 200)
	require.Equal(t, "cancelled", t2["status"])
	require.Equal(t, "0", one(`SELECT count(*)::text FROM journal_entries WHERE source_entity='trips' AND source_id=$1`, t2id))
	require.Equal(t, "trip_status", code(req(a, "POST", "/v1/trips/"+t2id+"/depart", map[string]any{}, 409)))
	req(a, "DELETE", "/v1/trips/"+t2id, nil, 204)
	req(a, "GET", "/v1/trips/"+t2id, nil, 404)
	require.Equal(t, "invalid", field(req(a, "POST", "/v1/trips", map[string]any{"from_type": "plot", "from_id": uuid.NewString()}, 422), "from_type"))

	// ---- back-fill: an old sale with a transporter becomes one delivered trip (as migration 0036 does it)
	old := req(a, "POST", "/v1/sales", map[string]any{"party_id": buyer["id"], "lines": []any{map[string]any{"lot_id": lot["id"], "qty": 1, "price": 90}}}, 201)
	_, err = d.DB.Exec(ctx, `UPDATE sales SET transporter_id=$2, vehicle_no='MH01AA1111' WHERE id=$1`, old["id"], hauler["id"])
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, `INSERT INTO trips(org_id, code, farm_id, transporter_id, vehicle_no, planned_at, status, legacy_sale_id)
		SELECT s.org_id, doc_next_no(s.org_id, 'TRP', s.date), $2, s.transporter_id, s.vehicle_no, s.date::timestamptz, 'delivered', s.id FROM sales s WHERE s.id=$1`,
		old["id"], farm["id"])
	require.NoError(t, err)
	require.Len(t, req(a, "GET", "/v1/sales/"+old["id"].(string), nil, 200)["trips"], 1)

	// ---- the driver's personal data is in their export (driver linked to a user)
	driverUser := one(`SELECT u.id::text FROM users u JOIN memberships m ON m.user_id=u.id WHERE m.org_id=$1 AND u.name='Kamla'`, org)
	_, err = d.DB.Exec(ctx, `UPDATE people SET user_id=$2 WHERE id=$1`, driver["id"], driverUser)
	require.NoError(t, err)
	exp := req(keeper, "GET", "/v1/me/export", nil, 200)
	require.Contains(t, jsonText(t, exp), "MH12XY0001", "trips_driven")
}
