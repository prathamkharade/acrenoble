package server

// M7 e2e: assets, maintenance, breakdowns, meters + readings, irrigation, weather, lab tests.
// Milestone check: a maintenance plan due by hours generates exactly one service task when a
// machine-hours reading crosses (every_hours − lead_hours); doing the task restarts the interval;
// a cumulative meter's daily rollup gives use per day as deltas; the weather job (stub client)
// geocodes a farm's place to a shared rounded point, fetches it at most twice a day, falls back
// to the district centroid, and manual weather wins over the API on the same date. Also: lab
// tests refuse unknown parameters; a role without assets/energy gets 404; other org's ids 404.

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/assets"
	"app/internal/weather"
)

type stubWeather struct {
	geocodes, fetches atomic.Int32
}

func (s *stubWeather) Geocode(_ context.Context, q string) (float64, float64, bool, error) {
	s.geocodes.Add(1)
	if strings.HasPrefix(q, "Nowhere") {
		return 0, 0, false, nil
	}
	return 19.0761, 72.8777, true, nil
}

func (s *stubWeather) Daily(_ context.Context, _, _ float64) ([]weather.Day, error) {
	s.fetches.Add(1)
	f := func(x float64) *float64 { return &x }
	today := time.Now().UTC().Format("2006-01-02")
	tomorrow := time.Now().UTC().AddDate(0, 0, 1).Format("2006-01-02")
	return []weather.Day{{Date: today, TMin: f(21), TMax: f(33), RainMM: f(4), RH: f(70)},
		{Date: tomorrow, TMin: f(22), TMax: f(34), RainMM: f(0), Summary: "Clear"}}, nil
}

func TestAssetsEnvFlow(t *testing.T) {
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
	a, b := enrol("machines"), enrol("rivalmachines")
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
	farm := post(a, "/v1/farms", map[string]any{"name": "Home", "place_text": "Alibag"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	field := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"})
	well := post(a, "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "borewell"), "name": "Borewell 1"})

	// ---- asset + plan every 250 h (lead 10 h): nothing due at 0 h
	tractor := post(a, "/v1/assets", map[string]any{"type": lookup("asset_type", "tractor"), "name": "Tractor 575", "cost": 650000})
	require.Equal(t, farm["id"], tractor["farm_id"], "defaults to the only farm")
	require.Equal(t, false, tractor["service_due"])
	plan := post(a, "/v1/maintenance-plans", map[string]any{"asset_id": tractor["id"], "name": "Oil change", "every_hours": 250, "lead_hours": 10,
		"checklist": []any{"Engine oil", "Oil filter"}})
	require.Nil(t, plan["open_activity_id"])
	st, out := call(t, app, "POST", "/v1/maintenance-plans", a, map[string]any{"asset_id": tractor["id"], "name": "No interval"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)

	hours := post(a, "/v1/meters", map[string]any{"kind": "machine_hours", "name": "Tractor hours", "unit": "h",
		"target_type": "asset", "target_id": tractor["id"]})
	require.Equal(t, true, hours["cumulative"])
	post(a, "/v1/readings", map[string]any{"meter_id": hours["id"], "value": 120})
	require.Nil(t, get(a, "/v1/maintenance-plans/"+plan["id"].(string))["open_activity_id"], "120 h: not due")

	// 245 h ≥ 250 − 10 → one service task, assigned to nobody, due now, with the checklist
	post(a, "/v1/readings", map[string]any{"meter_id": hours["id"], "value": 245})
	p := get(a, "/v1/maintenance-plans/"+plan["id"].(string))
	require.Equal(t, true, p["due"])
	taskID, ok := p["open_activity_id"].(string)
	require.True(t, ok, "service task generated: %v", p)
	task := get(a, "/v1/activities/"+taskID)
	require.Equal(t, "todo", task["status"])
	require.Equal(t, lookup("activity_type", "maintenance"), task["type"])
	require.Contains(t, task["title"], "Oil change")
	require.Contains(t, task["notes"], "Oil filter")
	require.Equal(t, "normal", task["priority"], "inside the lead window, not overdue")
	asset := get(a, "/v1/assets/"+tractor["id"].(string))
	require.Equal(t, 245.0, asset["hour_meter"])
	require.Equal(t, true, asset["service_due"])
	// more hours and the periodic job do not open a second task
	post(a, "/v1/readings", map[string]any{"meter_id": hours["id"], "value": 251})
	require.NoError(t, assets.GenerateAll(d.DB)(ctx))
	var open int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM activities WHERE maintenance_plan_id=$1`, plan["id"]).Scan(&open))
	require.Equal(t, 1, open)
	due := get(a, "/v1/assets?service_due=true")
	require.Len(t, due["items"], 1)
	// doing the task restarts the interval from the current hours
	st, out = call(t, app, "PATCH", "/v1/activities/"+taskID, a, map[string]any{"status": "done", "version": task["version"]})
	require.Equal(t, http.StatusOK, st, out)
	asset = get(a, "/v1/assets/"+tractor["id"].(string)) // reconciles
	require.Equal(t, false, asset["service_due"])
	p = get(a, "/v1/maintenance-plans/"+plan["id"].(string))
	require.Nil(t, p["open_activity_id"])
	require.Equal(t, 251.0, p["last_done_hours"])
	// a days-based plan already past due opens its own task; "done" by hand closes it
	dayPlan := post(a, "/v1/maintenance-plans", map[string]any{"asset_id": tractor["id"], "name": "Greasing", "every_days": 7, "last_done_on": time.Now().AddDate(0, 0, -10).Format("2006-01-02")})
	require.NotNil(t, dayPlan["open_activity_id"])
	st, out = call(t, app, "POST", "/v1/maintenance-plans/"+dayPlan["id"].(string)+"/done", a, map[string]any{})
	require.Equal(t, http.StatusOK, st, out)
	require.Nil(t, out["open_activity_id"])
	require.Equal(t, "done", get(a, "/v1/activities/"+dayPlan["open_activity_id"].(string))["status"])

	// ---- breakdown that stops the machine → in_repair + repair task; fixed → active
	bd := post(a, "/v1/breakdowns", map[string]any{"asset_id": tractor["id"], "description": "Hydraulic leak", "severity": "stopped", "create_task": true})
	require.NotNil(t, bd["activity_id"])
	require.Equal(t, "in_repair", get(a, "/v1/assets/"+tractor["id"].(string))["status"])
	st, out = call(t, app, "PATCH", "/v1/breakdowns/"+bd["id"].(string), a, map[string]any{"status": "fixed", "repair_cost": 4500, "version": bd["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.NotNil(t, out["fixed_on"])
	require.Equal(t, "active", get(a, "/v1/assets/"+tractor["id"].(string))["status"])

	// ---- reading rollup: electricity counter, 3 days → use per day as deltas
	pump := post(a, "/v1/meters", map[string]any{"kind": "electricity", "name": "Pump meter", "unit": "kWh", "target_type": "feature", "target_id": well["id"]})
	day := func(n int, h int) string {
		return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -n).Add(time.Duration(h) * time.Hour).Format(time.RFC3339)
	}
	for _, r := range []struct {
		ts string
		v  float64
	}{{day(3, 6), 1000}, {day(2, 6), 1010}, {day(2, 7), 1012}, {day(1, 6), 1030}, {day(1, 7), 1031}} {
		post(a, "/v1/readings", map[string]any{"meter_id": pump["id"], "ts": r.ts, "value": r.v})
	}
	from := time.Now().UTC().AddDate(0, 0, -2).Format("2006-01-02")
	roll := get(a, "/v1/meters/"+pump["id"].(string)+"/rollup?bucket=day&from="+from)
	items := roll["items"].([]any)
	require.Len(t, items, 2, "%v", roll)
	require.Equal(t, 12.0, items[0].(map[string]any)["delta"], "1012 − last before from (1000)")
	require.Equal(t, 19.0, items[1].(map[string]any)["delta"])
	require.Equal(t, 31.0, roll["total"])
	require.Equal(t, 1031.0, get(a, "/v1/meters/"+pump["id"].(string))["last_value"])
	ws := get(a, "/v1/water-sources")["items"].([]any)
	require.Len(t, ws, 1)
	require.Len(t, ws[0].(map[string]any)["meters"], 1)
	st, out = call(t, app, "POST", "/v1/readings", a, map[string]any{"meter_id": pump["id"], "value": 1, "ts": time.Now().Add(72 * time.Hour).Format(time.RFC3339)})
	require.Equal(t, http.StatusUnprocessableEntity, st, "future reading")

	// ---- irrigation: 2 kl on F1 from the borewell
	irr := post(a, "/v1/irrigation", map[string]any{"field_id": field["id"], "qty": 2, "unit": "kl", "hours": 1.5, "feature_id": well["id"]})
	require.Equal(t, 2000.0, irr["litres"])
	list := get(a, "/v1/irrigation?field_id="+field["id"].(string))
	require.Equal(t, 2000.0, list["total_litres"])
	st, _ = call(t, app, "POST", "/v1/irrigation", a, map[string]any{"field_id": field["id"], "qty": 2, "unit": "kg"})
	require.Equal(t, http.StatusUnprocessableEntity, st, "volume units only")

	// ---- lab tests
	soil := post(a, "/v1/lab-tests", map[string]any{"kind": "soil", "target_type": "field", "target_id": field["id"], "results": map[string]any{"ph": 7.8, "oc": 0.42}})
	require.Equal(t, farm["id"], soil["farm_id"])
	require.Equal(t, "F1", soil["target_name"])
	st, out = call(t, app, "POST", "/v1/lab-tests", a, map[string]any{"kind": "soil", "target_type": "field", "target_id": field["id"], "results": map[string]any{"magic": 1}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Len(t, get(a, "/v1/lab-tests?target_id="+field["id"].(string))["items"], 1)

	// ---- weather: stub client; place → rounded shared point; second farm same place shares it
	stub := &stubWeather{}
	farmB := post(b, "/v1/farms", map[string]any{"name": "Rival", "place_text": "alibag"})
	require.NoError(t, weather.Job(d.DB, stub)(ctx))
	var pa, pb string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT weather_point_id::text FROM farms WHERE id=$1`, farm["id"]).Scan(&pa))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT weather_point_id::text FROM farms WHERE id=$1`, farmB["id"]).Scan(&pb))
	require.Equal(t, pa, pb, "same place → one shared point")
	require.Equal(t, int32(1), stub.geocodes.Load(), "geocoded once (case-insensitive cache)")
	require.Equal(t, int32(1), stub.fetches.Load())
	var lat float64
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT lat FROM weather_points WHERE id=$1`, pa).Scan(&lat))
	require.Equal(t, 19.1, lat, "rounded to 0.1°")
	var cached int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM weather_geocodes`).Scan(&cached))
	require.Equal(t, 1, cached)
	// a second run inside 11 h fetches nothing (≤ 2 fetches/day)
	require.NoError(t, weather.Job(d.DB, stub)(ctx))
	require.Equal(t, int32(1), stub.fetches.Load())
	w := get(a, "/v1/weather?farm_id="+farm["id"].(string))
	days := w["days"].([]any)
	require.Len(t, days, 1)
	require.Equal(t, "api", days[0].(map[string]any)["source"])
	require.Equal(t, 4.0, days[0].(map[string]any)["rain_mm"])
	require.Len(t, w["forecast"], 2)
	// manual rain gauge wins on that date; posting again replaces it
	today := days[0].(map[string]any)["date"].(string)
	post(a, "/v1/weather", map[string]any{"farm_id": farm["id"], "date": today, "rain_mm": 9})
	man := post(a, "/v1/weather", map[string]any{"farm_id": farm["id"], "date": today, "rain_mm": 11})
	w = get(a, "/v1/weather?farm_id="+farm["id"].(string))
	days = w["days"].([]any)
	require.Len(t, days, 1)
	require.Equal(t, "manual", days[0].(map[string]any)["source"])
	require.Equal(t, 11.0, days[0].(map[string]any)["rain_mm"])
	st, _ = call(t, app, "GET", "/v1/weather?farm_id="+farm["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "DELETE", "/v1/weather/"+man["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	// unknown place → district centroid, no API point
	var district string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO regions(country_code, parent_id, level, code, name, forecast_lat, forecast_lon)
		VALUES ('IN', $1, 'district', 'IN-MH-RGD', 'Raigad', 18.52, 73.18) RETURNING id::text`, state).Scan(&district))
	farm2 := post(a, "/v1/farms", map[string]any{"name": "Hill", "place_text": "Nowhere", "district_id": district})
	_ = farm2
	require.NoError(t, weather.Resolve(ctx, d.DB, stub))
	var plat, plon float64
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT p.lat, p.lon FROM farms f JOIN weather_points p ON p.id=f.weather_point_id WHERE f.id=$1`, farm2["id"]).Scan(&plat, &plon))
	require.Equal(t, []float64{18.5, 73.2}, []float64{plat, plon})

	// ---- tenancy and permissions
	for _, path := range []string{"/v1/assets/" + tractor["id"].(string), "/v1/meters/" + pump["id"].(string), "/v1/lab-tests/" + soil["id"].(string),
		"/v1/maintenance-plans/" + plan["id"].(string), "/v1/breakdowns/" + bd["id"].(string)} {
		st, _ = call(t, app, "GET", path, b, nil)
		require.Equal(t, http.StatusNotFound, st, path)
	}
	st, out = call(t, app, "POST", "/v1/readings", b, map[string]any{"meter_id": pump["id"], "value": 5})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Len(t, get(b, "/v1/meters")["items"], 0)
	// a role with only weather: no assets, no energy meters
	role := post(a, "/v1/org/roles", map[string]any{"name": "Weather watcher", "permissions": []any{"weather.view", "weather.create"}})
	st, out = call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Watcher", "login": "watcher", "role_id": role["id"], "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	uid := out["member"].(map[string]any)["id"].(string)
	_, err := d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
	require.NoError(t, err)
	watcher, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
	require.NoError(t, err)
	st, _ = call(t, app, "GET", "/v1/assets", watcher, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "GET", "/v1/meters/"+pump["id"].(string), watcher, nil)
	require.Equal(t, http.StatusNotFound, st, "energy meter")
	require.Len(t, get(watcher, "/v1/meters")["items"], 0, "only weather kinds listed")
	get(watcher, "/v1/weather?farm_id="+farm["id"].(string))
}
