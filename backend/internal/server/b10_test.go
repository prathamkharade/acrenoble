package server

// M10c-B10 e2e: work & records. Items carry a pack ("bag" of 50 kg) and a density (kg per litre):
// stock moves and activity inputs may be entered in "pack" or in a unit of the other kind (l for a kg
// item); without a pack / density that is refused as unit_mismatch. Lines added to an existing task
// (energy/fuel, inputs with a unit) cost in. Per-batch weekly chart: harvested kg and direct cost per
// week; cost hidden without see_money; another org's batch → 404. Offline replays: a PATCH and a DELETE
// sent twice with the same Idempotency-Key are applied once.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

// callWithKey sends one request with an Idempotency-Key (an Outbox replay).
func callWithKey(t *testing.T, app *fiber.App, method, path, bearer string, body any, key string) (int, map[string]any) {
	t.Helper()
	var r *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	hit(app, method, path)
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Client", "mobile")
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Idempotency-Key", key)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func TestWorkRecordsB10(t *testing.T) {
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
	a, b := enrol("bten"), enrol("btenrival")
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	req := func(tok, method, path string, body map[string]any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, out)
		return out
	}
	fieldErr := func(out map[string]any, k string) string {
		e, _ := out["error"].(map[string]any)
		fs, _ := e["fields"].(map[string]any)
		s, _ := fs[k].(string)
		return s
	}

	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	block := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"}, 201)
	field := req(a, "POST", "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"}, 201)
	store := req(a, "POST", "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "store"), "name": "Store"}, 201)

	// ---- packs: urea in kg, bag of 50 kg
	urea := req(a, "POST", "/v1/items", map[string]any{"name": "Urea", "category": lookup("item_category", "fertilizer"), "unit": "kg",
		"pack_name": "bag", "pack_qty": 50}, 201)
	ureaID := urea["id"].(string)
	require.Equal(t, "bag", urea["pack_name"])
	req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": ureaID, "kind": "purchase_in", "qty": 4, "unit": "pack", "unit_cost": 6, "store_id": store["id"]}, 201)
	require.Equal(t, 200.0, req(a, "GET", "/v1/items/"+ureaID, nil, 200)["balance"], "4 bags of 50 kg")
	out := req(a, "POST", "/v1/items", map[string]any{"name": "Bad", "category": lookup("item_category", "fertilizer"), "unit": "kg", "pack_qty": -1}, 422)
	require.Equal(t, "invalid", fieldErr(out, "pack_qty"))

	// ---- density: a litre item entered in kg (1.25 kg/l); without density → unit_mismatch
	neem := req(a, "POST", "/v1/items", map[string]any{"name": "Neem oil", "category": lookup("item_category", "pesticide"), "unit": "l"}, 201)
	neemID := neem["id"].(string)
	out = req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": neemID, "kind": "purchase_in", "qty": 5, "unit": "kg", "unit_cost": 100, "store_id": store["id"]}, 422)
	require.Equal(t, "unit_mismatch", fieldErr(out, "unit"))
	out = req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": neemID, "kind": "purchase_in", "qty": 1, "unit": "pack", "unit_cost": 100, "store_id": store["id"]}, 422)
	require.Equal(t, "unit_mismatch", fieldErr(out, "unit"), "no pack defined")
	neem = req(a, "PATCH", "/v1/items/"+neemID, map[string]any{"density": 1.25, "version": neem["version"]}, 200)
	req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": neemID, "kind": "purchase_in", "qty": 5, "unit": "kg", "unit_cost": 100, "store_id": store["id"]}, 201)
	require.Equal(t, 4.0, req(a, "GET", "/v1/items/"+neemID, nil, 200)["balance"], "5 kg / 1.25 kg/l = 4 l")
	req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": neemID, "kind": "issue", "qty": 1250, "unit": "g", "store_id": store["id"]}, 201)
	require.Equal(t, 3.0, req(a, "GET", "/v1/items/"+neemID, nil, 200)["balance"], "1250 g = 1 l")

	// ---- batch with a task: lines added after the task exists (input in packs, energy), then done
	var crop string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind='crop' AND status='approved' LIMIT 1`).Scan(&crop))
	batch := req(a, "POST", "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": crop, "season": lookup("season", "kharif"),
		"year": time.Now().Year(), "name": "Onion 26"}, 201)
	batchID := batch["id"].(string)
	req(a, "POST", "/v1/batch-areas", map[string]any{"batch_id": batchID, "field_id": field["id"]}, 201)
	task := req(a, "POST", "/v1/activities", map[string]any{"field_id": field["id"], "crop_batch_id": batchID,
		"type": lookup("activity_type", "fertiliser"), "title": "Top dress"}, 201)
	taskID := task["id"].(string)
	ins := req(a, "POST", "/v1/activity-inputs/"+taskID, map[string]any{"item_id": ureaID, "qty": 1, "unit": "pack"}, 201)
	require.Equal(t, 50.0, ins["items"].([]any)[0].(map[string]any)["qty"], "one bag = 50 kg")
	lines := req(a, "POST", "/v1/activity-lines/"+taskID+"/resources", map[string]any{"kind": "fuel", "qty": 2, "unit": "l", "cost": 200}, 201)
	require.Len(t, lines["resources"], 1)
	out = req(a, "POST", "/v1/activity-lines/"+taskID+"/resources", map[string]any{"kind": "energy", "qty": 2, "unit": "l"}, 422)
	require.NotEmpty(t, out["error"])
	req(b, "POST", "/v1/activity-lines/"+taskID+"/resources", map[string]any{"kind": "energy", "qty": 1, "unit": "kwh"}, 404)
	task = req(a, "GET", "/v1/activities/"+taskID, nil, 200)

	// Offline replay: the same PATCH twice with one Idempotency-Key is applied once (no 409 on the replay).
	body := map[string]any{"status": "done", "version": task["version"]}
	st1, r1 := callWithKey(t, app, "PATCH", "/v1/activities/"+taskID, a, body, "b10-done-1")
	st2, r2 := callWithKey(t, app, "PATCH", "/v1/activities/"+taskID, a, body, "b10-done-1")
	require.Equal(t, 200, st1, r1)
	require.Equal(t, 200, st2, r2)
	require.Equal(t, r1["version"], r2["version"])
	require.Equal(t, 150.0, req(a, "GET", "/v1/items/"+ureaID, nil, 200)["balance"], "the bag was issued once")
	st3, _ := callWithKey(t, app, "DELETE", "/v1/activity-lines/"+taskID+"/resources/"+
		lines["resources"].([]any)[0].(map[string]any)["id"].(string), a, nil, "b10-del-1")
	st4, _ := callWithKey(t, app, "DELETE", "/v1/activity-lines/"+taskID+"/resources/"+
		lines["resources"].([]any)[0].(map[string]any)["id"].(string), a, nil, "b10-del-1")
	require.Equal(t, 204, st3)
	require.Equal(t, 204, st4, "replayed delete answered from the idempotency store")
	lines = req(a, "POST", "/v1/activity-lines/"+taskID+"/resources", map[string]any{"kind": "fuel", "qty": 2, "unit": "l", "cost": 200}, 201)

	// ---- per-batch weeks: harvest 120 kg + 0.5 quintal; input 300 + fuel 200 + expense 300
	req(a, "POST", "/v1/lots", map[string]any{"qty": 120, "unit": "kg", "crop_batch_id": batchID, "sources": []any{map[string]any{"field_id": field["id"]}}}, 201)
	req(a, "POST", "/v1/lots", map[string]any{"qty": 0.5, "unit": "quintal", "crop_batch_id": batchID, "sources": []any{map[string]any{"field_id": field["id"]}}}, 201)
	req(a, "POST", "/v1/expenses", map[string]any{"date": time.Now().Format("2006-01-02"), "amount": 300, "category": lookup("expense_category", "other"),
		"target_type": "crop_batch", "target_id": batchID, "farm_id": farm["id"]}, 201)
	w := req(a, "GET", "/v1/insights/batches/"+batchID+"/weeks", nil, 200)
	items := w["items"].([]any)
	require.NotEmpty(t, items)
	var kg, cost float64
	for _, x := range items {
		m := x.(map[string]any)
		kg += m["harvest_kg"].(float64)
		cost += m["cost"].(float64)
	}
	require.Equal(t, 170.0, kg)
	require.Equal(t, 800.0, cost, "bag 50 kg × 6/kg + fuel 200 + expense 300")
	req(b, "GET", "/v1/insights/batches/"+batchID+"/weeks", nil, 404)
}
