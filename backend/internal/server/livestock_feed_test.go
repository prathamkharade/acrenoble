package server

// M12-B4 e2e: feed, fodder & grazing. Feed given to a group is an activity with inputs (FIFO cost when done); feed
// cost per litre / per dozen carries missing-data reasons (no feed, no milk, a fodder without a price); a ration
// schedule gives each generated task its feed lines (per head × the group's head count); a fodder crop's harvest
// goes into the fodder stock item; grazing moves take the group off its last pasture and pastures show rest days;
// other orgs get 404 / invalid.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLivestockFeedB4(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	newOrg := func(code string) string {
		st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
			"code": code, "name": code, "country_code": "IN", "region_id": state,
			"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		o := out["owner"].(map[string]any)
		tok := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
		_, org := call(t, app, "GET", "/v1/org", tok, nil)
		st, out = call(t, app, "PATCH", "/v1/org/settings", tok, map[string]any{"modules_on": []string{"livestock"}, "version": org["version"]})
		require.Equal(t, http.StatusOK, st, out)
		return tok
	}
	a, b := newOrg("feedfarm"), newOrg("otherfeed")
	req := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, out)
		return out
	}
	fields := func(out map[string]any) map[string]any {
		return out["error"].(map[string]any)["fields"].(map[string]any)
	}
	one := func(kind, name string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind=$1 AND name=$2`, kind, name).Scan(&id))
		return id
	}
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	var today string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT org_today(id)::text FROM orgs WHERE code='feedfarm'`).Scan(&today))
	day := func(n int) string {
		t0, _ := time.Parse("2006-01-02", today)
		return t0.AddDate(0, 0, n).Format("2006-01-02")
	}
	metrics := func(tok, group string) map[string]map[string]any {
		out := req(tok, "GET", "/v1/insights/animal-groups/"+group, nil, 200)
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

	cattle := one("species", "Cattle")
	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	farm2 := req(a, "POST", "/v1/farms", map[string]any{"name": "Far"}, 201)
	block := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"}, 201)
	field := req(a, "POST", "/v1/fields", map[string]any{"block_id": block["id"], "name": "Napier plot"}, 201)
	block2 := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farm2["id"], "name": "B2"}, 201)
	field2 := req(a, "POST", "/v1/fields", map[string]any{"block_id": block2["id"], "name": "Far field"}, 201)
	herd := req(a, "POST", "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "herd", "species_id": cattle, "name": "Milking"}, 201)
	cows := []map[string]any{}
	for _, tag := range []string{"C-1", "C-2", "C-3"} {
		cows = append(cows, req(a, "POST", "/v1/animals", map[string]any{"group_id": herd["id"], "species_id": cattle, "tag": tag, "sex": "f"}, 201))
	}
	feeding := lookup("activity_type", "feeding")

	// ---- nothing recorded: every ratio is empty with its reasons
	m := metrics(a, herd["id"].(string))
	require.Nil(t, m["feed_cost_per_litre"]["value"])
	require.ElementsMatch(t, []string{"no_feed", "no_milk"}, codes(m["feed_cost_per_litre"]))

	// ---- concentrate bought at 30/kg; 20 kg fed (activity on the group, farm from the group) → cost 600
	conc := req(a, "POST", "/v1/items", map[string]any{"name": "Cattle feed", "category": lookup("item_category", "feed"), "unit": "kg"}, 201)
	req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": conc["id"], "kind": "purchase_in", "qty": 100, "unit_cost": 30}, 201)
	fed := req(a, "POST", "/v1/activities", map[string]any{"animal_group_id": herd["id"], "status": "done",
		"inputs": []any{map[string]any{"item_id": conc["id"], "qty": 20}}}, 201)
	require.Equal(t, farm["id"], fed["farm_id"])
	require.Equal(t, "Milking", fed["group_name"])
	require.Equal(t, feeding, fed["type"]) // type defaults to feeding on a group
	require.EqualValues(t, 80, req(a, "GET", "/v1/items/"+conc["id"].(string), nil, 200)["balance"])
	m = metrics(a, herd["id"].(string))
	require.EqualValues(t, 600, m["feed_cost"]["value"])
	require.Equal(t, []string{"no_milk"}, codes(m["feed_cost_per_litre"]))
	list := req(a, "GET", "/v1/activities?filter[animal_group_id]="+herd["id"].(string), nil, 200)
	require.Len(t, list["items"], 1)
	// a group on another farm than the activity's place is refused
	out := req(a, "POST", "/v1/activities", map[string]any{"field_id": field2["id"], "animal_group_id": herd["id"], "type": feeding}, 422)
	require.Equal(t, "other_farm", fields(out)["animal_group_id"])

	// ---- 30 L of milk → 20 per litre
	req(a, "POST", "/v1/production-bulk", map[string]any{"date": today, "session": "am", "product": "milk", "rows": []any{
		map[string]any{"animal_id": cows[0]["id"], "qty": 12}, map[string]any{"animal_id": cows[1]["id"], "qty": 10},
		map[string]any{"animal_id": cows[2]["id"], "qty": 8}}}, 200)
	m = metrics(a, herd["id"].(string))
	require.EqualValues(t, 30, m["milk_l"]["value"])
	require.EqualValues(t, 20, m["feed_cost_per_litre"]["value"])
	require.EqualValues(t, 1, m["feed_cost_per_litre"]["completeness"])
	require.Equal(t, []string{"no_eggs"}, codes(m["feed_cost_per_dozen"]))

	// ---- fodder crop: its harvest goes into the fodder item (no price yet)
	fodder := req(a, "POST", "/v1/items", map[string]any{"name": "Green fodder", "category": lookup("item_category", "fodder"), "unit": "kg"}, 201)
	batch := req(a, "POST", "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": one("crop", "Napier grass (hybrid)"),
		"name": "Napier 2026", "fodder_item_id": fodder["id"]}, 201)
	require.Len(t, req(a, "GET", "/v1/crop-batches?filter[fodder]=true", nil, 200)["items"], 1)
	req(a, "POST", "/v1/lots", map[string]any{"crop_batch_id": batch["id"], "qty": 5, "unit": "quintal",
		"sources": []any{map[string]any{"field_id": field["id"]}}}, 201)
	require.EqualValues(t, 500, req(a, "GET", "/v1/items/"+fodder["id"].(string), nil, 200)["balance"])
	// fed without a price: the cost is incomplete and says why
	green := req(a, "POST", "/v1/activities", map[string]any{"animal_group_id": herd["id"], "type": feeding, "status": "done",
		"inputs": []any{map[string]any{"item_id": fodder["id"], "qty": 100}}}, 201)
	m = metrics(a, herd["id"].(string))
	require.EqualValues(t, 0.5, m["feed_cost"]["completeness"])
	require.Contains(t, codes(m["feed_cost_per_litre"]), "feed_cost_missing")
	// a price on the fodder; reopening and finishing the task issues it again at that price → (600 + 200) / 30
	fi := req(a, "GET", "/v1/items/"+fodder["id"].(string), nil, 200)
	req(a, "PATCH", "/v1/items/"+fodder["id"].(string), map[string]any{"default_price": 2, "version": fi["version"]}, 200)
	green = req(a, "PATCH", "/v1/activities/"+green["id"].(string), map[string]any{"status": "todo", "version": green["version"]}, 200)
	req(a, "PATCH", "/v1/activities/"+green["id"].(string), map[string]any{"status": "done", "version": green["version"]}, 200)
	m = metrics(a, herd["id"].(string))
	require.EqualValues(t, 800, m["feed_cost"]["value"])
	require.EqualValues(t, 26.667, m["feed_cost_per_litre"]["value"])
	require.Empty(t, codes(m["feed_cost_per_litre"]))
	require.EqualValues(t, 400, req(a, "GET", "/v1/items/"+fodder["id"].(string), nil, 200)["balance"])
	// period outside the feeding → no feed again; bad period refused
	out = req(a, "GET", "/v1/insights/animal-groups/"+herd["id"].(string)+"?from="+day(-60)+"&to="+day(-40), nil, 200)
	require.Contains(t, codes(out["metrics"].([]any)[0].(map[string]any)), "no_feed")
	req(a, "GET", "/v1/insights/animal-groups/"+herd["id"].(string)+"?from="+day(1)+"&to="+day(0), nil, 422)

	// ---- ration: 2 kg per head per day → each generated task carries 6 kg (3 cows)
	out = req(a, "POST", "/v1/schedules", map[string]any{"animal_group_id": herd["id"], "title": "Morning ration", "type": feeding,
		"rrule": map[string]any{"freq": "daily"}, "next_run": today, "ration": []any{map[string]any{"item_id": conc["id"], "qty": 0}}}, 422)
	require.Equal(t, "invalid", fields(out)["ration"])
	sched := req(a, "POST", "/v1/schedules", map[string]any{"animal_group_id": herd["id"], "title": "Morning ration", "type": feeding,
		"rrule": map[string]any{"freq": "daily"}, "next_run": today,
		"ration": []any{map[string]any{"item_id": conc["id"], "qty": 2, "per_head": true}, map[string]any{"item_id": fodder["id"], "qty": 0.5, "unit": "quintal"}}}, 201)
	require.Equal(t, farm["id"], sched["farm_id"])
	tasks := req(a, "GET", "/v1/activities?filter[schedule_id]="+sched["id"].(string), nil, 200)["items"].([]any)
	require.NotEmpty(t, tasks)
	task := tasks[0].(map[string]any)
	require.Equal(t, herd["id"], task["animal_group_id"])
	var concQty, fodderQty float64
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT sum(qty) FILTER (WHERE item_id=$2), sum(qty) FILTER (WHERE item_id=$3)
		FROM activity_inputs WHERE activity_id=$1 AND deleted_at IS NULL`, task["id"], conc["id"], fodder["id"]).Scan(&concQty, &fodderQty))
	require.EqualValues(t, 6, concQty)
	require.EqualValues(t, 50, fodderQty)
	// done → issued from stock
	req(a, "PATCH", "/v1/activities/"+task["id"].(string), map[string]any{"status": "done", "version": task["version"]}, 200)
	require.EqualValues(t, 74, req(a, "GET", "/v1/items/"+conc["id"].(string), nil, 200)["balance"])

	// ---- grazing: pasture P1 ten days ago, then the field three days ago → P1 rests 3 days
	pasture := req(a, "POST", "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "pasture"), "name": "P1"}, 201)
	shed := req(a, "POST", "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "shed"), "name": "Shed"}, 201)
	out = req(a, "POST", "/v1/grazing-moves", map[string]any{"group_id": herd["id"], "feature_id": shed["id"]}, 422)
	require.Equal(t, "not_pasture", fields(out)["feature_id"])
	out = req(a, "POST", "/v1/grazing-moves", map[string]any{"group_id": herd["id"], "feature_id": pasture["id"], "field_id": field["id"]}, 422)
	require.Equal(t, "one_place", fields(out)["feature_id"])
	out = req(a, "POST", "/v1/grazing-moves", map[string]any{"group_id": herd["id"]}, 422)
	require.Equal(t, "required", fields(out)["feature_id"])
	out = req(a, "POST", "/v1/grazing-moves", map[string]any{"group_id": herd["id"], "field_id": field2["id"]}, 422)
	require.Equal(t, "other_farm", fields(out)["group_id"])
	g1 := req(a, "POST", "/v1/grazing-moves", map[string]any{"group_id": herd["id"], "feature_id": pasture["id"], "in_on": day(-10)}, 201)
	require.EqualValues(t, 3, g1["head_count"])
	require.Equal(t, "P1", g1["place_name"])
	out = req(a, "POST", "/v1/grazing-moves", map[string]any{"group_id": herd["id"], "field_id": field["id"], "in_on": day(-11)}, 422)
	require.Equal(t, "before_current", fields(out)["in_on"])
	g2 := req(a, "POST", "/v1/grazing-moves", map[string]any{"group_id": herd["id"], "field_id": field["id"], "in_on": day(-3)}, 201)
	g1 = req(a, "GET", "/v1/grazing-moves/"+g1["id"].(string), nil, 200)
	require.Equal(t, day(-3), g1["out_on"])
	past := map[string]map[string]any{}
	for _, x := range req(a, "GET", "/v1/pastures?farm_id="+farm["id"].(string), nil, 200)["items"].([]any) {
		p := x.(map[string]any)
		past[p["name"].(string)] = p
	}
	require.EqualValues(t, 3, past["P1"]["rest_days"])
	require.Len(t, past["Napier plot"]["on_now"], 1)
	require.Nil(t, past["Napier plot"]["rest_days"])
	// out before in refused; reopening P1 while the herd is on the field → 409; taking it off today → rests 0 days
	req(a, "PATCH", "/v1/grazing-moves/"+g2["id"].(string), map[string]any{"out_on": day(-5), "version": g2["version"]}, 422)
	out = req(a, "PATCH", "/v1/grazing-moves/"+g1["id"].(string), map[string]any{"out_on": nil, "version": g1["version"]}, 409)
	require.Equal(t, "already_grazing", out["error"].(map[string]any)["code"])
	req(a, "PATCH", "/v1/grazing-moves/"+g2["id"].(string), map[string]any{"group_id": herd["id"], "version": g2["version"]}, 422)
	g2 = req(a, "PATCH", "/v1/grazing-moves/"+g2["id"].(string), map[string]any{"out_on": today, "version": g2["version"]}, 200)
	require.Len(t, req(a, "GET", "/v1/grazing-moves?filter[group_id]="+herd["id"].(string)+"&filter[open]=true", nil, 200)["items"], 0)
	require.Len(t, req(a, "GET", "/v1/grazing-moves?filter[group_id]="+herd["id"].(string), nil, 200)["items"], 2)

	// ---- another org: 404 / invalid
	req(b, "GET", "/v1/grazing-moves/"+g1["id"].(string), nil, 404)
	req(b, "GET", "/v1/insights/animal-groups/"+herd["id"].(string), nil, 404)
	out = req(b, "POST", "/v1/grazing-moves", map[string]any{"group_id": herd["id"], "feature_id": pasture["id"]}, 422)
	require.Equal(t, "invalid", fields(out)["group_id"])
	require.Len(t, req(b, "GET", "/v1/pastures", nil, 200)["items"], 0)

	// ---- delete
	req(a, "DELETE", "/v1/grazing-moves/"+g2["id"].(string), nil, 204)
	req(a, "GET", "/v1/grazing-moves/"+g2["id"].(string), nil, 404)

	// ---- a spray's re-entry interval keeps people out of the sprayed field, not away from the herd in its shed
	// (M13-B1 Android e2e: feeding was refused with rei_active for 24 h after any spray on the farm)
	var product string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO catalog_items(kind, name, attrs, reg_status, status)
		VALUES ('pesticide','Shedsafe 5% EC','{"phi_days":7,"rei_hours":24}','registered','approved') RETURNING id::text`).Scan(&product))
	sp := req(a, "POST", "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "spray"), "title": "Spray",
		"chem": map[string]any{"product_id": product, "dose": 1}}, 201)
	req(a, "PATCH", "/v1/activities/"+sp["id"].(string), map[string]any{"status": "done", "version": sp["version"],
		"chem": map[string]any{"product_id": product, "dose": 1, "ppe_confirmed": true, "phi_days": 7, "rei_hours": 24}}, 200)
	req(a, "POST", "/v1/activities", map[string]any{"animal_group_id": herd["id"], "status": "done",
		"inputs": []any{map[string]any{"item_id": conc["id"], "qty": 1}}}, 201)
	out = req(a, "POST", "/v1/activities", map[string]any{"field_id": field["id"], "type": feeding, "title": "Cut fodder", "status": "done"}, 422)
	require.Equal(t, "rei_active", fields(out)["status"], "work in the sprayed field is still refused")
	out = req(a, "POST", "/v1/activities", map[string]any{"field_id": field["id"], "animal_group_id": herd["id"], "status": "done"}, 422)
	require.Equal(t, "rei_active", fields(out)["status"], "the herd taken into the sprayed field is refused too")
}
