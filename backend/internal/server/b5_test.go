package server

// M10c-B5 e2e: stock, money and harvest backlog (TODOs 21, 25, 26, 27).
// Stock: a transfer moves stock between stores at the same cost (balance per store, total
// unchanged; more than the store holds is refused); quantities entered in g/quintal are stored
// in the item's unit (kg for a litre item refused); deleting a done activity returns its inputs.
// Purchases: an asset purchase, when received, creates the asset (no stock). Payments: one
// payment nets a supplier's purchase against their sale; editing it re-posts the allocations.
// Harvest: a lot linked to a stock item posts harvest_in / sale_out / return; a sale carries
// transport; a return puts goods back and lowers the total (credit ≤ owed); complaints open and
// resolve; two lots merge into a new one (parents kept, sources joined) and the old ones end
// `merged`. Another org's ids → 404 / invalid.

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStockMoneyHarvestB5(t *testing.T) {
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
	a, b := enrol("bfive"), enrol("bfiverival")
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
	fieldErr := func(out map[string]any, k string) string {
		e, _ := out["error"].(map[string]any)
		fs, _ := e["fields"].(map[string]any)
		s, _ := fs[k].(string)
		return s
	}

	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	field := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"})
	storeA := post(a, "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "store"), "name": "Main store"})
	storeB := post(a, "/v1/features", map[string]any{"farm_id": farm["id"], "type": lookup("feature_type", "shed"), "name": "Field shed"})
	bFarm := post(b, "/v1/farms", map[string]any{"name": "Rival"})
	bStore := post(b, "/v1/features", map[string]any{"farm_id": bFarm["id"], "type": lookup("feature_type", "store"), "name": "Rival store"})

	// ---- units: 5 quintal of urea (kg item) received into the main store at 600/quintal
	urea := post(a, "/v1/items", map[string]any{"name": "Urea", "category": lookup("item_category", "fertilizer"), "unit": "kg"})
	ureaID := urea["id"].(string)
	post(a, "/v1/stock-moves", map[string]any{"item_id": ureaID, "kind": "purchase_in", "qty": 5, "unit": "quintal", "unit_cost": 6, "store_id": storeA["id"]})
	require.Equal(t, 500.0, get(a, "/v1/items/"+ureaID)["balance"], "5 quintal = 500 kg")
	st, out := call(t, app, "POST", "/v1/stock-moves", a, map[string]any{"item_id": ureaID, "kind": "issue", "qty": 1, "unit": "l"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "unit_mismatch", fieldErr(out, "unit"))
	post(a, "/v1/stock-moves", map[string]any{"item_id": ureaID, "kind": "issue", "qty": 2500, "unit": "g", "store_id": storeA["id"]})
	require.Equal(t, 497.5, get(a, "/v1/items/"+ureaID)["balance"], "2500 g = 2.5 kg")

	// ---- transfer 100 kg main store → field shed
	st, out = call(t, app, "POST", "/v1/stock-moves", a, map[string]any{"item_id": ureaID, "kind": "transfer", "qty": 1000, "store_id": storeA["id"], "to_store_id": storeB["id"]})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "over_balance", fieldErr(out, "qty"))
	st, out = call(t, app, "POST", "/v1/stock-moves", a, map[string]any{"item_id": ureaID, "kind": "transfer", "qty": 1, "store_id": storeA["id"], "to_store_id": storeA["id"]})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "POST", "/v1/stock-moves", a, map[string]any{"item_id": ureaID, "kind": "transfer", "qty": 1, "store_id": storeA["id"], "to_store_id": bStore["id"]})
	require.Equal(t, http.StatusUnprocessableEntity, st, "another org's store")
	require.Equal(t, "invalid", fieldErr(out, "to_store_id"))
	post(a, "/v1/stock-moves", map[string]any{"item_id": ureaID, "kind": "transfer", "qty": 100, "store_id": storeA["id"], "to_store_id": storeB["id"]})
	it := get(a, "/v1/items/"+ureaID)
	require.Equal(t, 497.5, it["balance"], "a transfer keeps the total")
	stores := map[string]float64{}
	for _, s := range it["stores"].([]any) {
		sm := s.(map[string]any)
		stores[sm["store_name"].(string)] = sm["balance"].(float64)
	}
	require.Equal(t, map[string]float64{"Main store": 397.5, "Field shed": 100}, stores)
	moves := get(a, "/v1/stock-moves?filter[kind]=transfer&filter[item_id]="+ureaID)["items"].([]any)
	require.Len(t, moves, 2)
	m0, m1 := moves[0].(map[string]any), moves[1].(map[string]any)
	require.Equal(t, m0["transfer_id"], m1["transfer_id"])
	require.Equal(t, m0["unit_cost"], m1["unit_cost"], "same cost on both legs")
	require.InDelta(t, 6.0, m0["unit_cost"].(float64), 1e-9)

	// ---- a done activity with 10 kg input; deleting it returns the input
	act := post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "fertiliser"), "title": "Top dress",
		"inputs": []any{map[string]any{"item_id": ureaID, "qty": 10000, "unit": "g"}}})
	st, out = call(t, app, "PATCH", "/v1/activities/"+act["id"].(string), a, map[string]any{"status": "done", "version": act["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 487.5, get(a, "/v1/items/"+ureaID)["balance"], "10 000 g issued")
	st, _ = call(t, app, "DELETE", "/v1/activities/"+act["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, 497.5, get(a, "/v1/items/"+ureaID)["balance"], "deleted activity returned its input")

	// ---- asset purchase → asset on receive (no stock)
	sprayer := post(a, "/v1/items", map[string]any{"name": "Battery sprayer", "category": lookup("item_category", "tool"), "unit": "pcs"})
	supplier := post(a, "/v1/parties", map[string]any{"kind": "supplier", "name": "Agro Mart"})
	pur := post(a, "/v1/purchases", map[string]any{"party_id": supplier["id"], "is_asset": true, "submit": true,
		"lines": []any{map[string]any{"item_id": sprayer["id"], "qty": 2, "price": 3000, "tax_pct": 18}}})
	st, out = call(t, app, "POST", "/v1/purchases/"+pur["id"].(string)+"/receive", a, map[string]any{})
	require.Equal(t, http.StatusOK, st, out)
	var assetName string
	var assetCost float64
	var pooled int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT name, cost::float8, pooled_qty FROM assets WHERE purchase_id=$1`, pur["id"]).Scan(&assetName, &assetCost, &pooled))
	require.Equal(t, "Battery sprayer", assetName)
	require.Equal(t, 7080.0, assetCost)
	require.Equal(t, 2, pooled)
	require.Equal(t, 0.0, get(a, "/v1/items/"+sprayer["id"].(string))["balance"], "assets are not stock")

	// ---- harvest lot linked to a stock item; sale with transport; return; complaint
	onion := post(a, "/v1/items", map[string]any{"name": "Onion (harvest)", "category": lookup("item_category", "other"), "unit": "kg"})
	onionID := onion["id"].(string)
	st, out = call(t, app, "POST", "/v1/lots", a, map[string]any{"qty": 10, "unit": "kg", "item_id": ureaID + "x", "sources": []any{map[string]any{"field_id": field["id"]}}})
	require.Equal(t, http.StatusBadRequest, st, out)
	lot1 := post(a, "/v1/lots", map[string]any{"qty": 2, "unit": "quintal", "item_id": onionID, "sources": []any{map[string]any{"field_id": field["id"]}}})
	require.Equal(t, 200.0, get(a, "/v1/items/"+onionID)["balance"], "harvest_in 2 quintal = 200 kg")
	buyer := post(a, "/v1/parties", map[string]any{"kind": "buyer", "name": "Agro Mart Retail"})
	transporter := post(a, "/v1/parties", map[string]any{"kind": "transporter", "name": "Speed Roadways"})
	sale := post(a, "/v1/sales", map[string]any{"party_id": buyer["id"], "invoice_no": "S-1", "discount": 0,
		"transporter_id": transporter["id"], "vehicle_no": "MH15AB1234", "freight": 500, "freight_by": "buyer",
		"lines": []any{map[string]any{"lot_id": lot1["id"], "qty": 1.5, "price": 2000}}})
	// since M13-B4 the transporter and vehicle live on trips: the sale ignores them (TestTripsB4)
	require.Nil(t, sale["transporter_name"])
	require.Equal(t, "", sale["vehicle_no"])
	_ = transporter
	require.Equal(t, 3000.0, sale["total"])
	require.Equal(t, 50.0, get(a, "/v1/items/"+onionID)["balance"], "sale_out 1.5 quintal")
	lineID := sale["lines"].([]any)[0].(map[string]any)["id"].(string)
	saleID := sale["id"].(string)
	st, out = call(t, app, "POST", "/v1/sales/"+saleID+"/returns", a, map[string]any{"sale_line_id": lineID, "qty": 2, "credit": 0})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "over_sold", fieldErr(out, "qty"))
	st, out = call(t, app, "POST", "/v1/sales/"+saleID+"/returns", a, map[string]any{"sale_line_id": lineID, "qty": 0.5, "credit": 3500})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	sale = post(a, "/v1/sales/"+saleID+"/returns", map[string]any{"sale_line_id": lineID, "qty": 0.25, "credit": 500, "restock": true, "reason": "Soft bulbs"})
	require.Equal(t, 2500.0, sale["total"])
	require.Equal(t, 500.0, sale["returned"])
	require.Len(t, sale["returns"], 1)
	require.Equal(t, 0.75, get(a, "/v1/lots/"+lot1["id"].(string))["qty_left"], "0.25 back on the lot")
	require.Equal(t, 75.0, get(a, "/v1/items/"+onionID)["balance"], "and back in stock")
	post(a, "/v1/sales/"+saleID+"/returns", map[string]any{"sale_line_id": lineID, "qty": 0.25, "credit": 0, "restock": false, "reason": "Rotten"})
	require.Equal(t, 0.75, get(a, "/v1/lots/"+lot1["id"].(string))["qty_left"], "written off: not back on the lot")

	cmp := post(a, "/v1/sale-complaints", map[string]any{"sale_id": saleID, "lot_id": lot1["id"], "kind": "quality", "details": "Some bulbs soft"})
	require.Equal(t, "open", cmp["status"])
	require.Equal(t, 1.0, get(a, "/v1/sales/"+saleID)["open_complaints"])
	st, out = call(t, app, "POST", "/v1/sale-complaints", a, map[string]any{"sale_id": saleID, "kind": "smell"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "PATCH", "/v1/sale-complaints/"+cmp["id"].(string), a, map[string]any{"status": "resolved", "resolution": "Credit note given", "version": cmp["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "resolved", out["status"])
	st, _ = call(t, app, "PATCH", "/v1/sale-complaints/"+cmp["id"].(string), b, map[string]any{"status": "open", "version": 2})
	require.Equal(t, http.StatusNotFound, st, "another org's complaint")
	// B9: list by sale, then delete
	st, out = call(t, app, "GET", "/v1/sale-complaints?filter[sale_id]="+saleID, a, nil)
	require.Equal(t, http.StatusOK, st, out)
	require.Len(t, out["items"], 1)
	st, _ = call(t, app, "DELETE", "/v1/sale-complaints/"+cmp["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	st, out = call(t, app, "POST", "/v1/sale-complaints", b, map[string]any{"sale_id": saleID, "kind": "quality"})
	require.Equal(t, http.StatusUnprocessableEntity, st, "another org's sale")

	// ---- payment nets a purchase (owed to Agro Mart) against a sale (owed by Agro Mart Retail = other party) → same party needed
	// Agro Mart is both: a stock purchase of 1000 and a sale of 400 to it.
	pur2 := post(a, "/v1/purchases", map[string]any{"party_id": supplier["id"], "submit": true,
		"lines": []any{map[string]any{"item_id": ureaID, "qty": 100, "price": 10}}})
	require.Equal(t, "approved", pur2["status"])
	lot2 := post(a, "/v1/lots", map[string]any{"qty": 100, "unit": "kg", "sources": []any{map[string]any{"field_id": field["id"]}}})
	sale2 := post(a, "/v1/sales", map[string]any{"party_id": supplier["id"], "lines": []any{map[string]any{"lot_id": lot2["id"], "qty": 20, "price": 20}}})
	st, out = call(t, app, "POST", "/v1/payments", a, map[string]any{"party_id": supplier["id"], "direction": "out", "amount": 500, "method": "upi",
		"allocations": []any{map[string]any{"purchase_id": pur2["id"], "amount": 1000}, map[string]any{"sale_id": sale2["id"], "amount": 400}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, "net 600 > 500")
	require.Equal(t, "over_amount", fieldErr(out, "allocations"))
	st, out = call(t, app, "POST", "/v1/payments", a, map[string]any{"party_id": supplier["id"], "direction": "out", "amount": 100,
		"allocations": []any{map[string]any{"sale_id": sale2["id"], "amount": 400}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, "net negative")
	pay := post(a, "/v1/payments", map[string]any{"party_id": supplier["id"], "direction": "out", "amount": 600, "method": "upi",
		"allocations": []any{map[string]any{"purchase_id": pur2["id"], "amount": 1000}, map[string]any{"sale_id": sale2["id"], "amount": 400}}})
	require.Equal(t, "posted", pay["status"])
	require.Equal(t, 1000.0, get(a, "/v1/purchases/"+pur2["id"].(string))["paid"])
	s2 := get(a, "/v1/sales/"+sale2["id"].(string))
	require.Equal(t, 400.0, s2["paid"])
	require.Equal(t, "paid", s2["status"])
	// edit: only 300 of the purchase this time, no sale
	st, out = call(t, app, "PATCH", "/v1/payments/"+pay["id"].(string), a, map[string]any{"amount": 300, "version": pay["version"],
		"allocations": []any{map[string]any{"purchase_id": pur2["id"], "amount": 300}}})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 300.0, out["amount"])
	require.Equal(t, 300.0, get(a, "/v1/purchases/"+pur2["id"].(string))["paid"], "old allocations taken back")
	s2 = get(a, "/v1/sales/"+sale2["id"].(string))
	require.Equal(t, 0.0, s2["paid"])
	require.Equal(t, "confirmed", s2["status"])
	st, out = call(t, app, "PATCH", "/v1/payments/"+pay["id"].(string), a, map[string]any{"amount": 200, "version": pay["version"]})
	require.Equal(t, http.StatusConflict, st, "stale version")
	st, _ = call(t, app, "PATCH", "/v1/payments/"+pay["id"].(string), b, map[string]any{"amount": 200, "version": 2})
	require.Equal(t, http.StatusNotFound, st)

	// ---- merge: two lots of the same field → new lot
	lot3 := post(a, "/v1/lots", map[string]any{"qty": 30, "unit": "kg", "sources": []any{map[string]any{"field_id": field["id"]}}})
	st, out = call(t, app, "POST", "/v1/lots/merge", a, map[string]any{"lot_ids": []any{lot2["id"], lot1["id"]}})
	require.Equal(t, http.StatusUnprocessableEntity, st, "different unit/item")
	require.Equal(t, "not_alike", fieldErr(out, "lot_ids"))
	merged := post(a, "/v1/lots/merge", map[string]any{"lot_ids": []any{lot2["id"], lot3["id"]}, "grade": lookup("grade", "b")})
	require.Equal(t, 110.0, merged["qty"], "80 left + 30")
	require.Len(t, merged["parent_ids"], 2)
	require.NotEmpty(t, merged["sources"])
	require.Equal(t, "merged", get(a, "/v1/lots/"+lot3["id"].(string))["status"])
	l2 := get(a, "/v1/lots/"+lot2["id"].(string))
	require.Equal(t, "merged", l2["status"])
	require.Equal(t, 0.0, l2["qty_left"])
	st, _ = call(t, app, "POST", "/v1/lots/merge", b, map[string]any{"lot_ids": []any{lot2["id"], lot3["id"]}})
	require.Equal(t, http.StatusUnprocessableEntity, st, "another org's lots")
	tr := get(a, "/v1/lots/"+merged["id"].(string)+"/trace")
	require.NotEmpty(t, tr)
}
