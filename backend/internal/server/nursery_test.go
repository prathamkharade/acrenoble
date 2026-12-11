package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestNurseryB5 is the M13-B5 milestone check: 500 sown (5 trays × 100 cells, seed issued from stock) → 430
// germinated → 30 culled → 400 ready → 400 transplanted into a crop batch: germination 86 %, survival 93.02 %,
// seedling cost per plant = batch cost / 400, carried into the crop batch as planting material and its cost metric.
// A hail incident with impacts on the batch's two fields shows in the batch's weather loss (one typed, one estimated
// from the crop's latest sale price), with the weather days it covered and the insurance claim citing it.
// Also: seedlings sold as a lot, offline retries, count limits, delete rules (seed back to stock), money hidden
// without see_money, tenancy, permissions and the export.
func TestNurseryB5(t *testing.T) {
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
	a, b := enrol("seedlings"), enrol("rivalseedlings")
	var org uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM orgs WHERE code='seedlings'`).Scan(&org))
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_id=(SELECT id FROM plans WHERE code='large') WHERE code IN ('seedlings','rivalseedlings')`)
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
	viewer := member("Vik", "vik", "Viewer")
	metric := func(batch, key string) map[string]any {
		t.Helper()
		for _, x := range req(a, "GET", "/v1/insights/batches/"+batch, nil, 200)["metrics"].([]any) {
			if m := x.(map[string]any); m["key"] == key {
				return m
			}
		}
		t.Fatalf("metric %s missing", key)
		return nil
	}
	today := time.Now().Format("2006-01-02")
	daysAgo := func(n int) string { return time.Now().AddDate(0, 0, -n).Format("2006-01-02") }

	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	block := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"}, 201)
	f1 := req(a, "POST", "/v1/fields", map[string]any{"block_id": block["id"], "name": "North"}, 201)
	f2 := req(a, "POST", "/v1/fields", map[string]any{"block_id": block["id"], "name": "South"}, 201)
	nurseryHouse := req(a, "POST", "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "store"), "name": "Nursery"}, 201)
	store := req(a, "POST", "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "store"), "name": "Store"}, 201)
	tomato := one(`SELECT id::text FROM catalog_items WHERE kind='crop' AND name='Tomato' AND origin_org_id IS NULL`)
	grapes := one(`SELECT id::text FROM catalog_items WHERE kind='crop' AND name='Grapes' AND origin_org_id IS NULL`)
	seed := req(a, "POST", "/v1/items", map[string]any{"name": "Tomato seed", "category": lookup("item_category", "seed"), "unit": "kg"}, 201)
	seedID := seed["id"].(string)
	req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": seedID, "kind": "purchase_in", "qty": 1, "unit": "kg", "unit_cost": 2000, "store_id": store["id"]}, 201)

	// ---- sow 5 trays × 100 cells with 50 g of seed (₹100 at FIFO)
	nb := req(a, "POST", "/v1/nursery-batches", map[string]any{"farm_id": farm["id"], "feature_id": nurseryHouse["id"], "crop_id": tomato,
		"sown_on": daysAgo(40), "trays": 5, "cells_per_tray": 100, "seed_item_id": seedID, "seed_qty": 50, "seed_unit": "g", "notes": "hybrid"}, 201)
	nbID := nb["id"].(string)
	require.Regexp(t, `^NUR\d\d-0001$`, nb["code"])
	require.Equal(t, 500.0, nb["sown"])
	require.Equal(t, 100.0, nb["cost"])
	require.Equal(t, 0.95, req(a, "GET", "/v1/items/"+seedID, nil, 200)["balance"])
	logs := nb["logs"].([]any)
	require.Len(t, logs, 1)
	require.Equal(t, "input", logs[0].(map[string]any)["kind"])
	log := func(body map[string]any, want int) map[string]any {
		t.Helper()
		return req(a, "POST", "/v1/nursery-batches/"+nbID+"/logs", body, want)
	}
	log(map[string]any{"kind": "cost", "amount": 60, "date": daysAgo(30), "notes": "labour"}, 201)
	out := log(map[string]any{"kind": "germinated", "qty": 501, "date": daysAgo(32)}, 422)
	require.Equal(t, "too_many", field(out, "germinated"))
	out = log(map[string]any{"kind": "germinated", "qty": 430, "date": daysAgo(50)}, 422)
	require.Equal(t, "before_sowing", field(out, "date"))
	gid := uuid.NewString()
	log(map[string]any{"id": gid, "kind": "germinated", "qty": 430, "date": daysAgo(32)}, 201)
	nb = req(a, "POST", "/v1/nursery-batches/"+nbID+"/logs", map[string]any{"id": gid, "kind": "germinated", "qty": 430}, 200) // offline retry
	require.Len(t, nb["logs"].([]any), 3)
	log(map[string]any{"kind": "culled", "qty": 30, "date": daysAgo(20)}, 201)
	log(map[string]any{"kind": "stage", "stage": "4 true leaves", "date": daysAgo(10)}, 201)
	nb = log(map[string]any{"kind": "ready", "qty": 400, "date": daysAgo(5)}, 201)
	require.Equal(t, 86.0, nb["germination_pct"])
	require.Equal(t, 400.0, nb["alive"])
	require.Equal(t, 160.0, nb["cost"])

	// ---- transplant into a crop batch on both fields
	cb := req(a, "POST", "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": tomato, "season": lookup("season", "rabi"),
		"year": time.Now().Year(), "name": "Tomato 26", "start_date": daysAgo(5)}, 201)
	cbID := cb["id"].(string)
	req(a, "POST", "/v1/batch-areas", map[string]any{"batch_id": cbID, "field_id": f1["id"], "area_m2": 4000}, 201)
	req(a, "POST", "/v1/batch-areas", map[string]any{"batch_id": cbID, "field_id": f2["id"], "area_m2": 2000}, 201)
	other := req(a, "POST", "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": grapes, "season": lookup("season", "rabi"),
		"year": time.Now().Year(), "name": "Grapes"}, 201)
	out = log(map[string]any{"kind": "transplanted", "qty": 10, "crop_batch_id": other["id"]}, 422)
	require.Equal(t, "other_crop", field(out, "crop_batch_id"))
	out = log(map[string]any{"kind": "transplanted", "qty": 401, "crop_batch_id": cbID}, 422)
	require.Equal(t, "too_many", field(out, "qty"))
	nb = log(map[string]any{"kind": "transplanted", "qty": 400, "crop_batch_id": cbID, "date": daysAgo(4)}, 201)
	require.Equal(t, 93.02, nb["survival_pct"])
	require.Equal(t, 0.4, nb["cost_per_seedling"])
	require.Equal(t, 0.0, nb["alive"])
	cb = req(a, "GET", "/v1/crop-batches/"+cbID, nil, 200)
	pm := cb["planting_material"].(map[string]any)
	require.Equal(t, "nursery", pm["source"])
	require.Equal(t, 400.0, pm["qty"])
	require.Equal(t, 160.0, pm["cost"])
	require.Equal(t, 160.0, metric(cbID, "planting_cost")["value"])
	require.GreaterOrEqual(t, metric(cbID, "cost")["value"].(float64), 160.0)
	out = req(a, "DELETE", "/v1/nursery-batches/"+nbID, nil, 409)
	require.Equal(t, "nursery_moved", code(out))

	// ---- money hidden without see_money; viewer reads but cannot write
	vv := req(viewer, "GET", "/v1/nursery-batches/"+nbID, nil, 200)
	require.NotContains(t, vv, "cost")
	require.NotContains(t, vv, "cost_per_seedling")
	for _, l := range vv["logs"].([]any) {
		require.NotContains(t, l.(map[string]any), "amount")
	}
	req(viewer, "POST", "/v1/nursery-batches/"+nbID+"/logs", map[string]any{"kind": "stage", "stage": "x"}, 403)
	req(viewer, "POST", "/v1/nursery-batches", map[string]any{"farm_id": farm["id"], "crop_id": tomato, "sown": 10}, 403)
	list := req(viewer, "GET", "/v1/nursery-batches?filter[status]=active", nil, 200)["items"].([]any)
	require.Len(t, list, 1)
	require.NotContains(t, list[0].(map[string]any), "cost")

	// ---- seedlings sold as a lot; undoing the log removes the untouched lot
	sb := req(a, "POST", "/v1/nursery-batches", map[string]any{"farm_id": farm["id"], "crop_id": tomato, "sown": 100, "sown_on": daysAgo(30)}, 201)
	sbID := sb["id"].(string)
	req(a, "POST", "/v1/nursery-batches/"+sbID+"/logs", map[string]any{"kind": "germinated", "qty": 90}, 201)
	sb = req(a, "POST", "/v1/nursery-batches/"+sbID+"/logs", map[string]any{"kind": "sold", "qty": 50, "store_id": store["id"]}, 201)
	var soldLog map[string]any
	for _, l := range sb["logs"].([]any) {
		if l.(map[string]any)["kind"] == "sold" {
			soldLog = l.(map[string]any)
		}
	}
	lotID := soldLog["lot_id"].(string)
	lot := req(a, "GET", "/v1/lots/"+lotID, nil, 200)
	require.Equal(t, 50.0, lot["qty"])
	require.Equal(t, "pcs", lot["unit"])
	require.Equal(t, sbID, lot["nursery_batch_id"])
	sb = req(a, "DELETE", "/v1/nursery-batches/"+sbID+"/logs/"+soldLog["id"].(string), nil, 200)
	require.Equal(t, 0.0, sb["sold"])
	req(a, "GET", "/v1/lots/"+lotID, nil, 404)
	sb = req(a, "PATCH", "/v1/nursery-batches/"+sbID, map[string]any{"status": "closed", "version": sb["version"]}, 200)
	out = req(a, "POST", "/v1/nursery-batches/"+sbID+"/logs", map[string]any{"kind": "culled", "qty": 1}, 409)
	require.Equal(t, "nursery_closed", code(out))

	// ---- deleting an untouched batch returns its seed to stock
	tb := req(a, "POST", "/v1/nursery-batches", map[string]any{"farm_id": farm["id"], "crop_id": tomato, "sown": 50, "seed_item_id": seedID, "seed_qty": 10, "seed_unit": "g"}, 201)
	require.Equal(t, 0.94, req(a, "GET", "/v1/items/"+seedID, nil, 200)["balance"])
	req(a, "DELETE", "/v1/nursery-batches/"+tb["id"].(string), nil, 204)
	require.Equal(t, 0.95, req(a, "GET", "/v1/items/"+seedID, nil, 200)["balance"])

	// ---- tenancy
	req(b, "GET", "/v1/nursery-batches/"+nbID, nil, 404)
	req(b, "POST", "/v1/nursery-batches/"+nbID+"/logs", map[string]any{"kind": "stage"}, 404)
	bFarm := req(b, "POST", "/v1/farms", map[string]any{"name": "Rival"}, 201)
	out = req(a, "POST", "/v1/nursery-batches", map[string]any{"farm_id": bFarm["id"], "crop_id": tomato, "sown": 10}, 422)
	require.Equal(t, "invalid", field(out, "farm_id"))
	require.Empty(t, req(b, "GET", "/v1/nursery-batches", nil, 200)["items"])

	// ---- a sale gives tomatoes a price: 20 per kg
	hv := req(a, "POST", "/v1/lots", map[string]any{"qty": 100, "unit": "kg", "crop_batch_id": cbID, "sources": []any{map[string]any{"field_id": f1["id"]}}}, 201)
	buyer := req(a, "POST", "/v1/parties", map[string]any{"kind": "buyer", "name": "Mandi agent"}, 201)
	req(a, "POST", "/v1/sales", map[string]any{"party_id": buyer["id"], "lines": []any{map[string]any{"lot_id": hv["id"], "qty": 10, "price": 20}}}, 201)

	// ---- hail on both fields: two weather days, a claim citing it
	_, err = d.DB.Exec(ctx, `INSERT INTO weather_daily(org_id, farm_id, date, tmin, tmax, rain_mm, wind, source)
		VALUES ($1,$2,$3,18,31,22,19,'manual'), ($1,$2,$4,17,29,8,12,'manual')`, org, farm["id"], daysAgo(3), daysAgo(2))
	require.NoError(t, err)
	inc := req(a, "POST", "/v1/incidents", map[string]any{"farm_id": farm["id"], "date": daysAgo(3), "kind": "weather", "event": "hail",
		"start_on": daysAgo(3), "end_on": daysAgo(2), "severity": "high"}, 201)
	incID := inc["id"].(string)
	out = req(a, "PATCH", "/v1/incidents/"+incID, map[string]any{"end_on": daysAgo(4), "version": inc["version"]}, 422)
	require.Equal(t, "before_start", field(out, "end_on"))
	out = req(a, "POST", "/v1/incidents", map[string]any{"date": today, "kind": "weather", "event": "tornado"}, 422)
	require.NotNil(t, field(out, "event"))
	_, err = d.DB.Exec(ctx, `INSERT INTO finance_records(org_id, kind, title, incident_id, status) VALUES ($1,'insurance','PMFBY hail claim',$2,'claimed')`, org, incID)
	require.NoError(t, err)

	out = req(a, "POST", "/v1/incident-impacts", map[string]any{"incident_id": incID, "target_type": "field", "target_id": f1["id"]}, 422)
	require.Equal(t, "required", field(out, "area_pct"))
	out = req(a, "POST", "/v1/incident-impacts", map[string]any{"incident_id": incID, "target_type": "field", "target_id": f1["id"], "qty_lost": 5}, 422)
	require.Equal(t, "required", field(out, "unit"))
	imp1ID := uuid.NewString()
	imp1 := req(a, "POST", "/v1/incident-impacts", map[string]any{"id": imp1ID, "incident_id": incID, "target_type": "field", "target_id": f1["id"],
		"area_pct": 30, "qty_lost": 2, "unit": "quintal"}, 201)
	require.Equal(t, 4000.0, imp1["est_loss"], "200 kg × 20/kg")
	require.Equal(t, "sales", imp1["est_source"])
	req(a, "POST", "/v1/incident-impacts", map[string]any{"id": imp1ID, "incident_id": incID, "target_type": "field", "target_id": f1["id"], "area_pct": 30}, 200)
	imp2 := req(a, "POST", "/v1/incident-impacts", map[string]any{"incident_id": incID, "target_type": "field", "target_id": f2["id"],
		"area_pct": 10, "est_loss": 5000, "notes": "fruit bruised"}, 201)
	require.Equal(t, "typed", imp2["est_source"])
	imp1 = req(a, "PATCH", "/v1/incident-impacts/"+imp1ID, map[string]any{"qty_lost": 150, "unit": "kg", "version": imp1["version"]}, 200)
	require.Equal(t, 3000.0, imp1["est_loss"], "re-estimated from the new qty")

	dmg := req(a, "GET", "/v1/incident-impacts?incident_id="+incID, nil, 200)
	require.Len(t, dmg["items"].([]any), 2)
	require.Len(t, dmg["weather"].([]any), 2)
	require.Equal(t, "PMFBY hail claim", dmg["claims"].([]any)[0].(map[string]any)["title"])
	inc = req(a, "GET", "/v1/incidents/"+incID, nil, 200)
	require.Equal(t, 2.0, inc["impact_count"])
	require.Equal(t, 8000.0, inc["impact_loss"])
	byBatch := req(a, "GET", "/v1/incident-impacts?crop_batch_id="+cbID, nil, 200)["items"].([]any)
	require.Len(t, byBatch, 2)
	require.Empty(t, req(a, "GET", "/v1/incident-impacts?crop_batch_id="+other["id"].(string), nil, 200)["items"])
	loss := metric(cbID, "weather_loss")
	require.Equal(t, 8000.0, loss["value"])
	require.Equal(t, 1.0, loss["completeness"])
	require.Equal(t, 150.0, metric(cbID, "weather_loss_kg")["value"])

	// an impact without a price is a reason, not zero
	cattle := req(a, "POST", "/v1/incident-impacts", map[string]any{"incident_id": incID, "target_type": "crop_batch", "target_id": cbID, "area_pct": 5}, 201)
	require.Nil(t, cattle["est_loss"])
	loss = metric(cbID, "weather_loss")
	require.Equal(t, 8000.0, loss["value"])
	require.Less(t, loss["completeness"].(float64), 1.0)
	require.Equal(t, "weather_loss_unpriced", loss["missing"].([]any)[0].(map[string]any)["code"])
	req(a, "DELETE", "/v1/incident-impacts/"+cattle["id"].(string), nil, 204)

	// money and access
	vd := req(viewer, "GET", "/v1/incident-impacts?incident_id="+incID, nil, 200)
	require.NotContains(t, vd["items"].([]any)[0].(map[string]any), "est_loss")
	req(viewer, "POST", "/v1/incident-impacts", map[string]any{"incident_id": incID, "target_type": "field", "target_id": f1["id"], "area_pct": 1}, 403)
	req(b, "GET", "/v1/incident-impacts?incident_id="+incID, nil, 404)
	req(b, "PATCH", "/v1/incident-impacts/"+imp1ID, map[string]any{"area_pct": 1, "version": 1}, 404)
	req(b, "GET", "/v1/incident-impacts?crop_batch_id="+cbID, nil, 404)
	out = req(b, "POST", "/v1/incident-impacts", map[string]any{"incident_id": incID, "target_type": "field", "target_id": f1["id"], "area_pct": 1}, 422)
	require.Equal(t, "invalid", field(out, "incident_id"))
	bInc := req(b, "POST", "/v1/incidents", map[string]any{"date": today, "kind": "weather"}, 201)
	out = req(b, "POST", "/v1/incident-impacts", map[string]any{"incident_id": bInc["id"], "target_type": "field", "target_id": f1["id"], "area_pct": 1}, 422)
	require.Equal(t, "invalid", field(out, "target_id"))

	// ---- export: free text the user wrote
	ex := req(a, "GET", "/v1/me/export", nil, 200)
	require.NotEmpty(t, ex["nursery_notes"])
	require.NotEmpty(t, ex["impact_notes"])
}
