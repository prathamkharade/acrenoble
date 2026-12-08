package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/insights"
	"app/internal/sensors/sim"
)

// M12-B5: livestock metrics, alerts and sensors (RULES §16). Milestone check: the simulator's collar spike opens a
// heat alert within the ingest job, barn THI and collar illness too; every nightly livestock rule fires on its case.
func TestLivestockInsightsB5(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	newOrg := func(code string, on bool) string {
		st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
			"code": code, "name": code, "country_code": "IN", "region_id": state,
			"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		o := out["owner"].(map[string]any)
		tok := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
		if on {
			_, org := call(t, app, "GET", "/v1/org", tok, nil)
			st, out = call(t, app, "PATCH", "/v1/org/settings", tok, map[string]any{"modules_on": []string{"livestock"}, "version": org["version"]})
			require.Equal(t, http.StatusOK, st, out)
		}
		return tok
	}
	a, b := newOrg("herdinsight", true), newOrg("otherinsight", true)
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_id=(SELECT id FROM plans WHERE code='large') WHERE code IN ('herdinsight','otherinsight')`)
	require.NoError(t, err)
	orgA := uuid.MustParse(orgOf(t, d, "herdinsight"))
	req := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, out)
		return out
	}
	post := func(path string, body any) map[string]any { return req(a, "POST", path, body, 201) }
	one := func(q string, args ...any) string {
		var v string
		require.NoError(t, d.DB.QueryRow(ctx, q, args...).Scan(&v))
		return v
	}
	lookup := func(list, code string) string {
		return one(`SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code)
	}
	today := one(`SELECT org_today(id)::text FROM orgs WHERE code='herdinsight'`)
	day := func(n int) string {
		t0, _ := time.Parse("2006-01-02", today)
		return t0.AddDate(0, 0, n).Format("2006-01-02")
	}
	metrics := func(path string) map[string]map[string]any {
		out := req(a, "GET", path, nil, 200)
		m := map[string]map[string]any{}
		for _, x := range out["metrics"].([]any) {
			mm := x.(map[string]any)
			m[mm["key"].(string)] = mm
		}
		return m
	}
	codes := func(m map[string]any) []string {
		var out []string
		for _, x := range m["missing"].([]any) {
			out = append(out, x.(map[string]any)["code"].(string))
		}
		return out
	}
	alerts := func(rule string) []map[string]any {
		var out []map[string]any
		for _, x := range req(a, "GET", "/v1/alerts?rule="+rule, nil, 200)["items"].([]any) {
			if al := x.(map[string]any); al["status"] != "resolved" {
				out = append(out, al)
			}
		}
		return out
	}

	cattle := one(`SELECT id::text FROM catalog_items WHERE kind='species' AND name='Cattle'`)
	poultry := one(`SELECT id::text FROM catalog_items WHERE kind='species' AND name='Poultry'`)
	farm := post("/v1/farms", map[string]any{"name": "Dairy"})
	shed := post("/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "shed"), "name": "Cow shed"})
	herd := post("/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "herd", "species_id": cattle, "name": "Milking"})
	cow := func(tag string) map[string]any {
		return post("/v1/animals", map[string]any{"group_id": herd["id"], "species_id": cattle, "tag": tag, "sex": "f"})
	}
	gauri, ganga, kamdhenu, laxmi := cow("G-1"), cow("G-2"), cow("K-3"), cow("L-4")
	bull := post("/v1/animals", map[string]any{"group_id": herd["id"], "species_id": cattle, "tag": "B-1", "sex": "m"})

	// ---- breeding history: Gauri calved 400 and 40 days ago; 2 services before her last calving, 1 took
	post("/v1/animal-events", map[string]any{"animal_id": gauri["id"], "kind": "birth", "date": day(-400),
		"measures": map[string]any{"offspring": []any{map[string]any{"tag": "G-1-a", "sex": "m"}}}})
	post("/v1/animal-events", map[string]any{"animal_id": gauri["id"], "kind": "service", "date": day(-340),
		"measures": map[string]any{"method": "bull", "sire_id": bull["id"]}})
	post("/v1/animal-events", map[string]any{"animal_id": gauri["id"], "kind": "pregnancy_check", "date": day(-300), "result": "open"})
	post("/v1/animal-events", map[string]any{"animal_id": gauri["id"], "kind": "service", "date": day(-320),
		"measures": map[string]any{"method": "ai"}})
	post("/v1/animal-events", map[string]any{"animal_id": gauri["id"], "kind": "pregnancy_check", "date": day(-250), "result": "pregnant"})
	post("/v1/animal-events", map[string]any{"animal_id": gauri["id"], "kind": "birth", "date": day(-40),
		"measures": map[string]any{"offspring": []any{map[string]any{"tag": "G-1-b", "sex": "f"}}}})
	// milk: 12 L every morning for 6 days, 8 L this morning (−33 %)
	for n := -6; n <= 0; n++ {
		qty := 12.0
		if n == 0 {
			qty = 8
		}
		req(a, "POST", "/v1/production-bulk", map[string]any{"date": day(n), "session": "am", "product": "milk", "rows": []any{
			map[string]any{"animal_id": gauri["id"], "qty": qty}, map[string]any{"animal_id": ganga["id"], "qty": 10}}}, 200)
	}
	// an evening on the day before only for Gauri: today (am only) is still compared morning with morning
	req(a, "POST", "/v1/production-bulk", map[string]any{"date": day(-1), "session": "pm", "product": "milk", "rows": []any{
		map[string]any{"animal_id": gauri["id"], "qty": 9}}}, 200)

	// ---- animal metrics
	m := metrics("/v1/insights/animals/" + gauri["id"].(string))
	require.EqualValues(t, 12.714, m["milk_per_day"]["value"], "(6·12 + 9 + 8) L ÷ 7 days")
	require.EqualValues(t, 40, m["days_in_milk"]["value"])
	require.EqualValues(t, 89, m["lactation_yield"]["value"], "everything since the last calving")
	require.EqualValues(t, 360, m["calving_interval"]["value"])
	require.EqualValues(t, 50, m["conception_rate"]["value"], "2 services, the second took")
	m = metrics("/v1/insights/animals/" + kamdhenu["id"].(string))
	require.Nil(t, m["milk_per_day"]["value"])
	require.Equal(t, []string{"no_milk"}, codes(m["milk_per_day"]))
	require.Equal(t, []string{"no_birth"}, codes(m["days_in_milk"]))
	require.Equal(t, []string{"one_birth"}, codes(m["calving_interval"]))
	require.Equal(t, []string{"no_services"}, codes(m["conception_rate"]))
	req(b, "GET", "/v1/insights/animals/"+gauri["id"].(string), nil, 404)
	req(a, "GET", "/v1/insights/animals/"+gauri["id"].(string)+"?from="+day(1)+"&to="+day(0), nil, 422)

	// ---- birth due: Kamdhenu served 280 days ago, confirmed → calves in 3 days; Laxmi calved 70 days ago, no heat since
	post("/v1/animal-events", map[string]any{"animal_id": kamdhenu["id"], "kind": "service", "date": day(-280), "measures": map[string]any{"method": "ai"}})
	post("/v1/animal-events", map[string]any{"animal_id": kamdhenu["id"], "kind": "pregnancy_check", "date": day(-200), "result": "pregnant"})
	post("/v1/animal-events", map[string]any{"animal_id": laxmi["id"], "kind": "birth", "date": day(-70),
		"measures": map[string]any{"offspring": []any{map[string]any{"tag": "L-4-a", "sex": "m"}}}})

	// ---- layers: a count flock of 500 → 10 dead today (2 %), eggs, feed and sample weighings, a vaccine due tomorrow
	layers := post("/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "flock", "species_id": poultry, "name": "Layers", "head_count": 500})
	post("/v1/animal-events", map[string]any{"group_id": layers["id"], "kind": "death", "date": today, "measures": map[string]any{"count": 10}})
	for n := -9; n <= 0; n++ {
		req(a, "POST", "/v1/production-bulk", map[string]any{"date": day(n), "product": "eggs", "rows": []any{
			map[string]any{"group_id": layers["id"], "qty": 441}}}, 200)
	}
	feed := post("/v1/items", map[string]any{"name": "Layer mash", "category": lookup("item_category", "feed"), "unit": "quintal"})
	post("/v1/stock-moves", map[string]any{"item_id": feed["id"], "kind": "purchase_in", "qty": 20, "unit_cost": 2500})
	post("/v1/activities", map[string]any{"animal_group_id": layers["id"], "status": "done",
		"inputs": []any{map[string]any{"item_id": feed["id"], "qty": 4.9}}}) // 490 kg
	post("/v1/animal-events", map[string]any{"group_id": layers["id"], "kind": "weight", "date": day(-20), "measures": map[string]any{"weight_kg": 1.5}})
	post("/v1/animal-events", map[string]any{"group_id": layers["id"], "kind": "weight", "date": day(-1), "measures": map[string]any{"weight_kg": 2}})
	vaccine := post("/v1/items", map[string]any{"name": "RD vaccine", "category": lookup("item_category", "vaccine"), "unit": "ml"})
	post("/v1/stock-moves", map[string]any{"item_id": vaccine["id"], "kind": "purchase_in", "qty": 1000, "unit_cost": 1})
	post("/v1/animal-events", map[string]any{"group_id": layers["id"], "kind": "vaccination", "item_id": vaccine["id"], "qty": 500,
		"date": day(-27), "next_due_on": day(1)})

	m = metrics("/v1/insights/animal-groups/" + layers["id"].(string) + "?from=" + day(-9))
	require.EqualValues(t, 90, m["eggs_per_hen_day"]["value"], "4,410 eggs ÷ (490 birds × 10 days)")
	require.EqualValues(t, 2, m["mortality_pct"]["value"], "10 of 500")
	require.EqualValues(t, 245, m["weight_gain"]["value"], "0.5 kg × 490 birds")
	require.EqualValues(t, 2, m["fcr"]["value"], "490 kg feed ÷ 245 kg gained")
	require.EqualValues(t, 50, m["feed_cost_per_kg_gain"]["value"], "12,250 ÷ 245")
	require.Equal(t, []string{"no_milk"}, codes(m["milk_per_animal_day"]))
	m = metrics("/v1/insights/animal-groups/" + herd["id"].(string))
	require.EqualValues(t, 11.357, m["milk_per_animal_day"]["value"], "(89 + 70) L ÷ 14 cow-days")
	require.EqualValues(t, 0, m["mortality_pct"]["value"])
	require.Equal(t, []string{"no_feed"}, codes(m["fcr"]))
	require.Equal(t, []string{"no_weights"}, codes(m["weight_gain"]))

	// ---- withheld product: 15 of this morning's 18 L sold, then Ganga's treatment dated this morning → the lot keeps
	// what was sold and is flagged (sold during a withdrawal)
	dairy := post("/v1/parties", map[string]any{"kind": "buyer", "name": "Village dairy"})
	lot := one(`SELECT id::text FROM lots WHERE animal_group_id=$1 AND product='milk' AND date=$2::date`, herd["id"], today)
	post("/v1/sales", map[string]any{"party_id": dairy["id"], "date": today, "lines": []any{map[string]any{"lot_id": lot, "qty": 15, "price": 40}}})
	drug := post("/v1/items", map[string]any{"name": "Oxytet", "category": lookup("item_category", "vet_medicine"), "unit": "ml", "milk_withdrawal_days": 3})
	post("/v1/stock-moves", map[string]any{"item_id": drug["id"], "kind": "purchase_in", "qty": 100, "unit_cost": 2})
	post("/v1/animal-events", map[string]any{"animal_id": ganga["id"], "kind": "treatment", "date": today, "item_id": drug["id"], "qty": 10})

	// ---- the nightly rules
	require.NoError(t, insights.RunAlerts(ctx, d.DB, orgA))
	drop := alerts("milk_drop")
	require.Len(t, drop, 1)
	require.Equal(t, gauri["id"], drop[0]["entity_id"])
	require.Equal(t, "animals", drop[0]["entity"])
	require.Contains(t, drop[0]["title"], "G-1: milk 33% below")
	due := alerts("birth_due")
	require.Len(t, due, 1)
	require.Equal(t, "K-3: birth expected in 3 days", due[0]["title"])
	heat := alerts("no_heat")
	require.Len(t, heat, 1, "Gauri calved only 40 days ago")
	require.Equal(t, laxmi["id"], heat[0]["entity_id"])
	dose := alerts("dose_due")
	require.Len(t, dose, 1)
	require.Equal(t, "Layers: RD vaccine due tomorrow", dose[0]["title"])
	mort := alerts("flock_mortality")
	require.Len(t, mort, 1)
	require.Equal(t, "high", mort[0]["severity"])
	withheld := alerts("withheld_sale")
	require.Len(t, withheld, 1)
	require.Equal(t, "lots", withheld[0]["entity"])
	require.Contains(t, withheld[0]["title"], "milk sold to Village dairy inside a withdrawal period")

	// a heat seen clears no_heat on the next run; the module switched off resolves every livestock alert
	post("/v1/animal-events", map[string]any{"animal_id": laxmi["id"], "kind": "heat", "date": today})
	require.NoError(t, insights.RunAlerts(ctx, d.DB, orgA))
	require.Empty(t, alerts("no_heat"))
	require.Len(t, alerts("milk_drop"), 1)

	// ---- sensors: collars on Gauri and Ganga, barn climate in the shed (placements on animals are new in B5)
	modelID := func(code string) string { return one(`SELECT id::text FROM sensor_models WHERE code=$1`, code) }
	out := req(b, "POST", "/v1/devices", map[string]any{"model_id": modelID("livestock_collar"), "ext_id": "c011a40000000009", "name": "Theirs",
		"target_type": "animal", "target_id": gauri["id"]}, 422)
	require.Equal(t, "invalid", out["error"].(map[string]any)["fields"].(map[string]any)["target_id"], "another org's cow")
	collar := post("/v1/devices", map[string]any{"model_id": modelID("livestock_collar"), "ext_id": "c011a40000000001", "name": "Collar G-1",
		"target_type": "animal", "target_id": gauri["id"]})
	require.Equal(t, farm["id"], collar["farm_id"], "farm from the cow")
	collar2 := post("/v1/devices", map[string]any{"model_id": modelID("livestock_collar"), "ext_id": "c011a40000000002", "name": "Collar G-2",
		"target_type": "animal", "target_id": ganga["id"]})
	barn := post("/v1/devices", map[string]any{"model_id": modelID("barn_climate"), "ext_id": "ba4e000000000001", "name": "Shed climate",
		"target_type": "feature", "target_id": shed["id"]})
	var meterKinds []string
	rows, err := d.DB.Query(ctx, `SELECT kind || ':' || target_type FROM meters WHERE device_id=$1 ORDER BY kind`, collar["id"])
	require.NoError(t, err)
	for rows.Next() {
		var k string
		require.NoError(t, rows.Scan(&k))
		meterKinds = append(meterKinds, k)
	}
	rows.Close()
	require.Equal(t, []string{"activity:animal", "rumination:animal"}, meterKinds)

	now := time.Now().UTC().Truncate(time.Minute)
	at := func(dur time.Duration) func() time.Time { return func() time.Time { return now.Add(dur) } }
	runSensorJobs(t, d) // drop jobs queued so far
	for _, dv := range []map[string]any{collar, collar2} {
		res, err := sim.Run(simClient(t, app, dv["token"].(string)), sim.Options{N: 60, Every: 0, Now: at(-3 * time.Hour),
			Set: map[string]float64{"activity": 300, "rumination": 30}})
		require.NoError(t, err)
		require.Equal(t, 120, res.Accepted)
	}
	require.Positive(t, runSensorJobs(t, d), "livestock readings queue the sensor alerts")
	require.Empty(t, alerts("collar_heat"), "a normal baseline is no alert")
	// milestone check: Gauri's activity jumps (heat); Ganga stops ruminating (ill)
	_, err = sim.Run(simClient(t, app, collar["token"].(string)), sim.Options{N: 4, Now: at(0), Set: map[string]float64{"activity": 750, "rumination": 28}})
	require.NoError(t, err)
	_, err = sim.Run(simClient(t, app, collar2["token"].(string)), sim.Options{N: 4, Now: at(0), Set: map[string]float64{"activity": 290, "rumination": 12}})
	require.NoError(t, err)
	require.Equal(t, 1, runSensorJobs(t, d), "two collars reporting: one queued run for the org")
	ch := alerts("collar_heat")
	require.Len(t, ch, 1)
	require.Equal(t, gauri["id"], ch[0]["entity_id"])
	require.Equal(t, "G-1: activity up 150%, check for heat", ch[0]["title"])
	ill := alerts("collar_illness")
	require.Len(t, ill, 1)
	require.Equal(t, ganga["id"], ill[0]["entity_id"])
	require.Equal(t, "high", ill[0]["severity"])
	require.Contains(t, ill[0]["title"], "G-2: rumination down 60%")
	// barn: 34 °C at 60 % → THI 85.4 → high; cool air resolves it
	_, err = sim.Run(simClient(t, app, barn["token"].(string)), sim.Options{N: 1, Now: at(0), Set: map[string]float64{"temp": 34, "humidity": 60}})
	require.NoError(t, err)
	runSensorJobs(t, d)
	thi := alerts("barn_thi")
	require.Len(t, thi, 1)
	require.Equal(t, "high", thi[0]["severity"])
	require.Contains(t, thi[0]["title"], "THI 85")
	_, err = sim.Run(simClient(t, app, barn["token"].(string)), sim.Options{N: 1, Now: at(time.Minute), Set: map[string]float64{"temp": 22, "humidity": 50}})
	require.NoError(t, err)
	runSensorJobs(t, d)
	require.Empty(t, alerts("barn_thi"))
	require.Len(t, alerts("collar_heat"), 1, "a sensor run keeps the other sensor alerts")
	require.Len(t, alerts("milk_drop"), 1, "and never touches the nightly ones")

	// ---- thresholds: livestock keys are validated and used
	out = req(a, "PUT", "/v1/insights/settings", map[string]any{"thresholds": map[string]any{"thi_max": 40}}, 422)
	require.Contains(t, out["error"].(map[string]any)["fields"], "thresholds.thi_max")
	req(a, "PUT", "/v1/insights/settings", map[string]any{"thresholds": map[string]any{"milk_drop_pct": 40}}, 200)
	require.NoError(t, insights.RunAlerts(ctx, d.DB, orgA))
	require.Empty(t, alerts("milk_drop"), "33 % is under 40 %")

	// module off: no livestock rule runs and live livestock alerts resolve
	_, org := call(t, app, "GET", "/v1/org", a, nil)
	req(a, "PATCH", "/v1/org/settings", map[string]any{"modules_on": []string{}, "version": org["version"]}, 200)
	require.NoError(t, insights.RunAlerts(ctx, d.DB, orgA))
	for _, r := range []string{"birth_due", "dose_due", "flock_mortality", "withheld_sale", "collar_heat", "collar_illness"} {
		var n int
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM alerts WHERE org_id=$1 AND rule=$2 AND status <> 'resolved'`, orgA, r).Scan(&n))
		require.Zero(t, n, r)
	}
}
