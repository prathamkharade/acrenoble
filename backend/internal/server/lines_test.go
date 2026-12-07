package server

// M10c-B4 e2e: activity lines, costs and the new alert rules. A multi-place record carries its inputs, labour,
// machine and energy lines in one request (offline-safe); when done, input cost is FIFO, labour and machine costs
// are frozen, piece-rate labour posts wage_earned (reversed when reopened, deleted or the line removed), the
// tractor's hour meter moves on. Cost of production adds labour, machine, energy and a share of the farm's
// overheads; season and month facts are stored; batch YoY by season. PHI covers every place of a multi-place
// spray. Alerts: input overuse, PHI window, REI running, no attendance, worker owed, warranty and test due, solar
// low. Settings (thresholds + cost rates) are validated and need settings.edit. Lots join a batch only inside its
// dates. Another org's activity → 404.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestActivityLinesFlow(t *testing.T) {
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
	a, b := enrol("lines"), enrol("rivallines")
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	post := func(tok, path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, tok, body)
		require.Equal(t, http.StatusCreated, st, out)
		return out
	}
	get := func(tok, path string) map[string]any {
		t.Helper()
		st, out := call(t, app, "GET", path, tok, nil)
		require.Equal(t, http.StatusOK, st, out)
		return out
	}
	balance := func(person string) float64 {
		var bal float64
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT coalesce(sum(effect),0) FROM worker_ledger WHERE person_id=$1 AND status='posted'`, person).Scan(&bal))
		return bal
	}
	var crop, product string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind='crop' AND status='approved' LIMIT 1`).Scan(&crop))
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO catalog_items(kind, name, attrs, reg_status, status)
		VALUES ('pesticide','Linesprid 5% EC','{"phi_days":7,"rei_hours":12,"dose_max":2,"dose_unit":"ml/l"}','registered','approved') RETURNING id::text`).Scan(&product))
	today := time.Now().Format("2006-01-02")

	// ---- places: F1 = P1 + P2 (half an acre each); a second farm
	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	other := post(a, "/v1/farms", map[string]any{"name": "Hill"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	f1 := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1", "area_m2": 4046.8564224})
	p1 := post(a, "/v1/plots", map[string]any{"field_id": f1["id"], "name": "P1", "area_m2": 2023.4282112})
	p2 := post(a, "/v1/plots", map[string]any{"field_id": f1["id"], "name": "P2", "area_m2": 2023.4282112})
	ob := post(a, "/v1/blocks", map[string]any{"farm_id": other["id"], "name": "H1"})
	of := post(a, "/v1/fields", map[string]any{"block_id": ob["id"], "name": "Hill field"})
	batch := post(a, "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": crop, "name": "Mango",
		"season": lookup("season", "kharif"), "start_date": time.Now().AddDate(0, -2, 0).Format("2006-01-02")})
	post(a, "/v1/batch-areas", map[string]any{"batch_id": batch["id"], "field_id": f1["id"]})
	bid := batch["id"].(string)

	// ---- stock, people, machine, cost rates
	urea := post(a, "/v1/items", map[string]any{"name": "Urea", "category": lookup("item_category", "fertilizer"), "unit": "kg"})
	post(a, "/v1/stock-moves", map[string]any{"item_id": urea["id"], "kind": "purchase_in", "qty": 200, "unit_cost": 10})
	ravi := post(a, "/v1/people", map[string]any{"name": "Ravi", "type": "seasonal", "wage_type": "piece", "wage_rate": 5})
	sita := post(a, "/v1/people", map[string]any{"name": "Sita", "type": "daily", "wage_type": "daily", "wage_rate": 400})
	tractor := post(a, "/v1/assets", map[string]any{"farm_id": farm["id"], "type": lookup("asset_type", "tractor"), "name": "Tractor",
		"hourly_rate": 600, "hour_meter": 100, "warranty_until": time.Now().AddDate(0, 0, 10).Format("2006-01-02")})
	require.Equal(t, 600.0, tractor["hourly_rate"])

	st, out := call(t, app, "PUT", "/v1/insights/settings", a, map[string]any{"costs": map[string]any{"energy_rate": -1, "machine_hours_per_year": 500}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "invalid", errFields(out)["costs.energy_rate"])
	set := get(a, "/v1/insights/settings")
	require.Equal(t, 18.0, set["thresholds"].(map[string]any)["attendance_hour"])
	st, out = call(t, app, "PUT", "/v1/insights/settings", a, map[string]any{"costs": map[string]any{"energy_rate": 8, "fuel_rate": 90,
		"overheads_share": true, "machine_hours_per_year": 500}})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 90.0, out["costs"].(map[string]any)["fuel_rate"])

	// ---- one multi-place record (P1 + P2) with every kind of line, already done
	weed := lookup("activity_type", "weeding")
	act := post(a, "/v1/activities", map[string]any{"plot_id": p1["id"], "type": weed, "title": "Weed and feed", "status": "done",
		"targets":   []any{map[string]any{"plot_id": p2["id"]}, map[string]any{"plot_id": p1["id"]}}, // the primary place is not repeated
		"inputs":    []any{map[string]any{"item_id": urea["id"], "qty": 20}},
		"labour":    []any{map[string]any{"person_id": ravi["id"], "units": 40}, map[string]any{"person_id": sita["id"], "hours": 4}},
		"machine":   []any{map[string]any{"asset_id": tractor["id"], "meter_start": 100, "meter_end": 102, "fuel_l": 5}},
		"resources": []any{map[string]any{"kind": "energy", "qty": 10, "unit": "kwh"}}})
	aid := act["id"].(string)
	require.Equal(t, bid, act["crop_batch_id"])
	lines := get(a, "/v1/activity-lines/"+aid)
	require.Len(t, lines["targets"], 1)
	require.Equal(t, p2["id"], lines["targets"].([]any)[0].(map[string]any)["plot_id"])
	lab := lines["labour"].([]any)
	require.Len(t, lab, 2)
	require.Equal(t, 200.0, lab[0].(map[string]any)["cost"]) // 40 units × 5
	require.NotNil(t, lab[0].(map[string]any)["ledger_id"])  // piece rate → wage posted
	require.Equal(t, 200.0, lab[1].(map[string]any)["cost"]) // 4 h of a 400/day wage
	require.Nil(t, lab[1].(map[string]any)["ledger_id"])     // daily → paid from attendance
	require.Equal(t, "Sita", lab[1].(map[string]any)["person_name"])
	require.Equal(t, 1650.0, lines["machine"].([]any)[0].(map[string]any)["cost"]) // 2 h × 600 + 5 l × 90
	require.Equal(t, -200.0, balance(ravi["id"].(string)))
	require.Equal(t, 102.0, get(a, "/v1/assets/"+tractor["id"].(string))["hour_meter"])
	// M10c-B11: a place filter matches any place of the record (P2 is its second place) …
	byP2 := get(a, "/v1/activities?filter[plot_id]="+p2["id"].(string))["items"].([]any)
	require.Contains(t, func() []any {
		var ids []any
		for _, x := range byP2 {
			ids = append(ids, x.(map[string]any)["id"])
		}
		return ids
	}(), aid)
	// … and /v1/work-sync carries the record's targets and lines (offline task page)
	var synced map[string]any
	for _, x := range get(a, "/v1/work-sync")["activities"].([]any) {
		if x.(map[string]any)["id"] == aid {
			synced = x.(map[string]any)
		}
	}
	require.NotNil(t, synced)
	sl := synced["lines"].(map[string]any)
	require.Len(t, sl["targets"], 1)
	require.Len(t, sl["labour"], 2)
	require.Len(t, sl["machine"], 1)
	require.Len(t, sl["resources"], 1)

	// ---- bad lines are refused whole (nothing written)
	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"plot_id": p1["id"], "type": weed,
		"targets": []any{map[string]any{"field_id": of["id"]}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "other_farm", errFields(out)["targets.0"])
	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"plot_id": p1["id"], "type": weed,
		"labour": []any{map[string]any{"person_id": uuid.NewString(), "hours": 30}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "invalid", errFields(out)["labour.0.hours"])
	require.Equal(t, "invalid", errFields(out)["labour.0.person_id"])

	// ---- cost of production: inputs 200 + labour 400 + machine 1650 + energy 80 (+ overheads below)
	m := get(a, "/v1/insights/batches/"+bid)
	require.Equal(t, 2330.0, metric(t, m, "cost")["value"])
	require.Equal(t, 400.0, metric(t, m, "labour_cost")["value"])
	require.Equal(t, 1650.0, metric(t, m, "machine_cost")["value"])
	require.Equal(t, 80.0, metric(t, m, "resource_cost")["value"])
	require.Equal(t, 4.0, metric(t, m, "labour_hours")["value"])
	require.Equal(t, 10.0, metric(t, m, "energy_kwh")["value"])
	require.Equal(t, 5.0, metric(t, m, "fuel_per_acre")["value"])
	require.Equal(t, 0.0, metric(t, m, "overheads")["value"])
	post(a, "/v1/expenses", map[string]any{"date": today, "category": lookup("expense_category", "fuel"), "amount": 1000,
		"target_type": "farm", "target_id": farm["id"]})
	m = get(a, "/v1/insights/batches/"+bid)
	require.Equal(t, 1000.0, metric(t, m, "overheads")["value"]) // the batch covers the whole farm area
	require.Equal(t, 3330.0, metric(t, m, "cost")["value"])

	// ---- reopen → wage reversed, costs cleared; done again → posted again; removing the line reverses it
	st, out = call(t, app, "PATCH", "/v1/activities/"+aid, a, map[string]any{"status": "todo", "version": act["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 0.0, balance(ravi["id"].(string)))
	require.Nil(t, get(a, "/v1/activity-lines/"+aid)["labour"].([]any)[0].(map[string]any)["cost"])
	st, out = call(t, app, "PATCH", "/v1/activities/"+aid, a, map[string]any{"status": "done", "version": out["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, -200.0, balance(ravi["id"].(string)))
	labID := get(a, "/v1/activity-lines/"+aid)["labour"].([]any)[0].(map[string]any)["id"].(string)
	st, _ = call(t, app, "DELETE", "/v1/activity-lines/"+aid+"/labour/"+labID, a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, 0.0, balance(ravi["id"].(string)))
	lines = post(a, "/v1/activity-lines/"+aid+"/labour", map[string]any{"person_id": ravi["id"], "units": 10})
	require.Equal(t, 50.0, lines["labour"].([]any)[1].(map[string]any)["cost"])
	require.Equal(t, -50.0, balance(ravi["id"].(string)))
	st, _ = call(t, app, "DELETE", "/v1/activities/"+aid, a, nil) // deleting the record reverses its wages too
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, 0.0, balance(ravi["id"].(string)))

	// ---- another org cannot see or add lines
	st, _ = call(t, app, "GET", "/v1/activity-lines/"+aid, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	act2 := post(a, "/v1/activities", map[string]any{"plot_id": p1["id"], "type": weed})
	st, _ = call(t, app, "POST", "/v1/activity-lines/"+act2["id"].(string)+"/labour", b, map[string]any{"person_id": ravi["id"], "hours": 1})
	require.Equal(t, http.StatusNotFound, st)

	// ---- input overuse: three uses of 10 kg/acre, then 40 kg/acre (before the spray: its REI would block work on P1)
	for range 3 {
		post(a, "/v1/activities", map[string]any{"plot_id": p1["id"], "type": weed, "status": "done",
			"inputs": []any{map[string]any{"item_id": urea["id"], "qty": 5}}})
	}
	heavy := post(a, "/v1/activities", map[string]any{"plot_id": p1["id"], "type": weed, "status": "done", "title": "Heavy feed",
		"inputs": []any{map[string]any{"item_id": urea["id"], "qty": 20}}})

	// ---- PHI covers every place of a multi-place spray: spray P1 + P2, harvest on P2 refused
	sprayType := lookup("activity_type", "spray")
	sp := post(a, "/v1/activities", map[string]any{"plot_id": p1["id"], "type": sprayType, "title": "Spray",
		"targets": []any{map[string]any{"plot_id": p2["id"]}}, "chem": map[string]any{"product_id": product, "dose": 1}})
	st, out = call(t, app, "PATCH", "/v1/activities/"+sp["id"].(string), a, map[string]any{"status": "done", "version": sp["version"],
		"chem": map[string]any{"product_id": product, "dose": 1, "ppe_confirmed": true, "phi_days": 7, "rei_hours": 12}})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"plot_id": p2["id"], "type": lookup("activity_type", "harvest"),
		"due_at": time.Now().Add(24 * time.Hour).Format(time.RFC3339)})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "phi_active", errCode(out))
	st, out = call(t, app, "POST", "/v1/lots", a, map[string]any{"qty": 10, "sources": []any{map[string]any{"plot_id": p2["id"]}}})
	require.Equal(t, "phi_active", errCode(out), out)
	// a harvest planned before the spray is now inside its PHI → alert (writes no longer see it)
	_, err := d.DB.Exec(ctx, `INSERT INTO activities(org_id, farm_id, block_id, field_id, plot_id, type, title, due_at, status)
		SELECT org_id, farm_id, block_id, field_id, id, $2, 'Pick P2', now() + interval '2 days', 'todo' FROM plots WHERE id=$1`,
		p2["id"], lookup("activity_type", "harvest"))
	require.NoError(t, err)

	// ---- worker owed > 7 days' wage; a soil test due; a solar meter with a bad day
	post(a, "/v1/worker-ledger", map[string]any{"person_id": sita["id"], "kind": "wage_earned", "amount": 3000})
	soil := post(a, "/v1/lab-tests", map[string]any{"kind": "soil", "target_type": "field", "target_id": f1["id"],
		"results": map[string]any{"ph": 7.1}, "next_due": time.Now().AddDate(0, 0, -1).Format("2006-01-02")})
	solar := post(a, "/v1/meters", map[string]any{"kind": "solar", "name": "Roof solar", "unit": "kWh", "farm_id": farm["id"]})
	for i := 1; i <= 8; i++ {
		gen := 30.0
		if i == 1 {
			gen = 12
		}
		_, err := d.DB.Exec(ctx, `INSERT INTO reading_daily(org_id, meter_id, day, min, max, avg, sum, count, first, last)
			SELECT o.id, $1, (now() AT TIME ZONE 'Asia/Kolkata')::date - $2::int, 1000, 1000 + $3::numeric, 0, 0, 2, 1000, 1000 + $3::numeric
			FROM orgs o WHERE o.code='lines'`, solar["id"], i, gen)
		require.NoError(t, err)
	}

	// ---- lot → batch by date: a lot dated before the batch started does not join it
	early := post(a, "/v1/lots", map[string]any{"qty": 50, "unit": "kg", "date": time.Now().AddDate(0, -6, 0).Format("2006-01-02"),
		"sources": []any{map[string]any{"field_id": f1["id"]}}})
	require.Nil(t, early["crop_batch_id"])

	// ---- recompute: alerts, season and month facts
	st, out = call(t, app, "POST", "/v1/insights/recompute", a, nil)
	require.Equal(t, http.StatusOK, st, out)
	byRule := map[string][]map[string]any{}
	for _, x := range get(a, "/v1/alerts")["items"].([]any) {
		x := x.(map[string]any)
		byRule[x["rule"].(string)] = append(byRule[x["rule"].(string)], x)
	}
	require.Len(t, byRule["input_overuse"], 1, byRule)
	require.Equal(t, heavy["id"], byRule["input_overuse"][0]["entity_id"])
	require.Len(t, byRule["phi_window"], 1)
	require.Equal(t, "high", byRule["phi_window"][0]["severity"])
	require.Len(t, byRule["rei_active"], 1)
	require.Equal(t, sp["id"], byRule["rei_active"][0]["entity_id"])
	require.Len(t, byRule["attendance_missing"], 1)
	require.Len(t, byRule["worker_owed"], 1)
	require.Equal(t, sita["id"], byRule["worker_owed"][0]["entity_id"])
	require.Len(t, byRule["test_due"], 1)
	require.Equal(t, soil["id"], byRule["test_due"][0]["entity_id"])
	require.Len(t, byRule["expiring"], 1)
	require.Equal(t, "Tractor: warranty ends "+time.Now().AddDate(0, 0, 10).Format("2006-01-02"), byRule["expiring"][0]["title"])
	require.Len(t, byRule["solar_low"], 1)
	require.Equal(t, "Roof solar: 40% of usual generation yesterday", byRule["solar_low"][0]["title"])

	// attendance recorded for that day clears it on the next run
	day := byRule["attendance_missing"][0]["params"].(map[string]any)["date"].(string)
	st, out = call(t, app, "POST", "/v1/attendance", a, map[string]any{"person_id": sita["id"], "date": day, "status": "present"})
	require.Equal(t, http.StatusOK, st, out) // an upsert
	st, _ = call(t, app, "POST", "/v1/insights/recompute", a, nil)
	require.Equal(t, http.StatusOK, st)
	for _, x := range get(a, "/v1/alerts")["items"].([]any) {
		require.NotEqual(t, "attendance_missing", x.(map[string]any)["rule"])
	}

	var seasons int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM metric_facts WHERE period='season' AND entity_id=$1 AND period_key=$2`,
		bid, time.Now().Format("2006")+"-kharif").Scan(&seasons))
	require.Positive(t, seasons)
	months := get(a, "/v1/insights/months")["items"].([]any)
	require.NotEmpty(t, months)
	cur := months[len(months)-1].(map[string]any)
	require.Equal(t, time.Now().Format("2006-01"), cur["month"])
	require.Positive(t, cur["metrics"].(map[string]any)["cost"].(map[string]any)["value"])
	yoy := get(a, "/v1/insights/yoy?level=batch&id="+bid)["years"].([]any)
	require.Len(t, yoy, 1)
	require.Equal(t, bid, yoy[0].(map[string]any)["batch_id"])

	// ---- thresholds: invalid refused; another org's settings untouched
	st, out = call(t, app, "PUT", "/v1/insights/settings", a, map[string]any{"thresholds": map[string]any{"input_over_pct": 50}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	th := set["thresholds"].(map[string]any)
	th["worker_owed_days"] = 10.0
	st, out = call(t, app, "PUT", "/v1/insights/settings", a, map[string]any{"thresholds": th})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 10.0, out["thresholds"].(map[string]any)["worker_owed_days"])
	require.Equal(t, 7.0, get(b, "/v1/insights/settings")["thresholds"].(map[string]any)["worker_owed_days"])
	st, out = call(t, app, "POST", "/v1/insights/recompute", a, nil) // 3000 owed is 7.5 days: below 10 now
	require.Equal(t, http.StatusOK, st, out)
	for _, x := range get(a, "/v1/alerts")["items"].([]any) {
		require.NotEqual(t, "worker_owed", x.(map[string]any)["rule"])
	}
}
