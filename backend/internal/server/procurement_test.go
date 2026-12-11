package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// TestProcurementB3 is the M13-B3 milestone check: a purchase request becomes an RFQ to three suppliers; three
// quotes are compared by landed cost per unit (price + tax + the freight shared by line value); awarding a quote
// that is not the lowest needs a reason; the lowest becomes a purchase order (po_no, expected date from the
// quote's delivery days); two partial goods receipts post stock and the payable per receipt; the late second
// delivery lowers the supplier's on-time score; an order can be closed short; approval rules hold a PO.
func TestProcurementB3(t *testing.T) {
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
	a, b := enrol("procure"), enrol("rivalprocure")
	var org uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM orgs WHERE code='procure'`).Scan(&org))
	req := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, "%s %s: %v", method, path, out)
		return out
	}
	balances := func() map[string]float64 {
		t.Helper()
		out := map[string]float64{}
		for _, x := range req(a, "GET", "/v1/ledger/accounts", nil, 200)["items"].([]any) {
			acc := x.(map[string]any)
			if k, _ := acc["system_key"].(string); k != "" {
				out[k] = acc["balance"].(float64)
			}
		}
		return out
	}
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	var today string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT org_today($1)::text`, org).Scan(&today))
	day := func(n int) string {
		x, _ := time.Parse("2006-01-02", today)
		return x.AddDate(0, 0, n).Format("2006-01-02")
	}

	// members: storekeeper raises requests, manager runs RFQs under an approval rule, viewer reads, worker nothing
	_, err := d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE id=$1)`, org)
	require.NoError(t, err)
	roles := req(a, "GET", "/v1/org/roles", nil, 200)["items"].([]any)
	roleID := func(name string) any {
		for _, r := range roles {
			if r.(map[string]any)["name"] == name {
				return r.(map[string]any)["id"]
			}
		}
		t.Fatalf("role %s", name)
		return nil
	}
	member := func(name, login, role string) string {
		out := req(a, "POST", "/v1/org/members", map[string]any{"name": name, "login": login, "role_id": roleID(role), "age_confirmed": true}, 201)
		uid := out["member"].(map[string]any)["id"].(string)
		_, err := d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
		require.NoError(t, err)
		tok, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
		require.NoError(t, err)
		return tok
	}
	keeper := member("Kamla", "kamla", "Storekeeper")
	keeper2 := member("Kiran", "kiran", "Storekeeper")
	manager := member("Mohan", "mohan", "Manager")
	viewer := member("Vik", "vik", "Viewer")
	worker := member("Ravi", "ravi", "Field worker")

	urea := req(a, "POST", "/v1/items", map[string]any{"name": "Urea", "category": lookup("item_category", "fertilizer"), "unit": "kg"}, 201)
	dap := req(a, "POST", "/v1/items", map[string]any{"name": "DAP", "category": lookup("item_category", "fertilizer"), "unit": "kg"}, 201)
	s1 := req(a, "POST", "/v1/parties", map[string]any{"kind": "supplier", "name": "Agro One"}, 201)
	s2 := req(a, "POST", "/v1/parties", map[string]any{"kind": "supplier", "name": "Agro Two"}, 201)
	s3 := req(a, "POST", "/v1/parties", map[string]any{"kind": "supplier", "name": "Agro Three"}, 201)

	// ---- purchase request (storekeeper): lines in any unit of the item's kind; only the requester or purchases.edit may change it
	req(keeper, "POST", "/v1/purchase-requests", map[string]any{"lines": []any{}}, 422)
	req(keeper, "POST", "/v1/purchase-requests", map[string]any{"lines": []any{map[string]any{"item_id": urea["id"], "qty": 1, "unit": "l"}}}, 422)
	pr := req(keeper, "POST", "/v1/purchase-requests", map[string]any{"need_by": day(10), "notes": "Top dressing",
		"lines": []any{map[string]any{"item_id": urea["id"], "qty": 0.1, "unit": "t"}, map[string]any{"item_id": dap["id"], "qty": 50}}}, 201)
	require.Equal(t, "open", pr["status"])
	require.Regexp(t, `^PR\d\d-0001$`, pr["no"])
	require.Equal(t, 100.0, pr["lines"].([]any)[0].(map[string]any)["qty"], "0.1 t stored as 100 kg")
	req(keeper2, "PATCH", "/v1/purchase-requests/"+pr["id"].(string), map[string]any{"notes": "x", "version": pr["version"]}, 403)
	pr = req(keeper, "PATCH", "/v1/purchase-requests/"+pr["id"].(string), map[string]any{"notes": "Top dressing, plot 3", "version": pr["version"]}, 200)
	req(keeper, "PATCH", "/v1/purchase-requests/"+pr["id"].(string), map[string]any{"notes": "y", "version": 1}, 409)
	req(a, "GET", "/v1/purchase-requests/"+pr["id"].(string), nil, 200)
	spare := req(keeper, "POST", "/v1/purchase-requests", map[string]any{"lines": []any{map[string]any{"item_id": dap["id"], "qty": 5}}}, 201)
	req(keeper, "POST", "/v1/purchase-requests/"+spare["id"].(string)+"/cancel", nil, 200)
	req(a, "DELETE", "/v1/purchase-requests/"+spare["id"].(string), nil, 204)
	require.Len(t, req(a, "GET", "/v1/purchase-requests?filter[status]=open", nil, 200)["items"], 1)

	// ---- RFQ from the request: lines copied; three suppliers invited
	req(keeper, "POST", "/v1/rfqs", map[string]any{"request_id": pr["id"], "party_ids": []any{s1["id"]}}, 403)
	req(a, "POST", "/v1/rfqs", map[string]any{"request_id": pr["id"], "party_ids": []any{}}, 422)
	rfq := req(a, "POST", "/v1/rfqs", map[string]any{"request_id": pr["id"], "title": "Fertiliser for rabi", "due_on": day(3),
		"party_ids": []any{s1["id"], s2["id"]}}, 201)
	rid := rfq["id"].(string)
	require.Len(t, rfq["lines"], 2)
	require.Equal(t, "rfq", req(a, "GET", "/v1/purchase-requests/"+pr["id"].(string), nil, 200)["status"])
	rfq = req(a, "PATCH", "/v1/rfqs/"+rid, map[string]any{"party_ids": []any{s1["id"], s2["id"], s3["id"]}, "version": rfq["version"]}, 200)
	require.Len(t, rfq["parties"], 3)
	lines := rfq["lines"].([]any)
	lu, ld := lines[0].(map[string]any)["id"], lines[1].(map[string]any)["id"]
	quote := func(party map[string]any, pu, pd float64, freight float64, days int) map[string]any {
		return req(a, "POST", "/v1/quotes", map[string]any{"rfq_id": rid, "party_id": party["id"], "valid_until": day(30), "delivery_days": days,
			"freight": freight, "terms": "30 days credit",
			"lines": []any{map[string]any{"rfq_line_id": lu, "price": pu, "tax_pct": 5}, map[string]any{"rfq_line_id": ld, "price": pd, "tax_pct": 5}}}, 201)
	}
	req(a, "POST", "/v1/quotes", map[string]any{"rfq_id": rid, "party_id": s1["id"], "lines": []any{map[string]any{"rfq_line_id": uuid.New(), "price": 1}}}, 422)
	quote(s1, 10, 30, 0, 3)
	req(a, "POST", "/v1/quotes", map[string]any{"rfq_id": rid, "party_id": s1["id"], "lines": []any{map[string]any{"rfq_line_id": lu, "price": 1}}}, 409)
	quote(s2, 9.5, 29, 300, 1) // cheaper price, but the freight makes it the dearest landed
	rfq = quote(s3, 9.8, 28, 0, 2)
	// lines cannot change once quoted
	req(a, "PATCH", "/v1/rfqs/"+rid, map[string]any{"lines": []any{map[string]any{"item_id": urea["id"], "qty": 1}}, "version": rfq["version"]}, 409)

	byParty := map[string]map[string]any{}
	for _, x := range rfq["quotes"].([]any) {
		q := x.(map[string]any)
		byParty[q["party_name"].(string)] = q
	}
	q1, q2, q3 := byParty["Agro One"], byParty["Agro Two"], byParty["Agro Three"]
	require.InDelta(t, 2625, q1["landed_total"].(float64), 0.001)
	require.InDelta(t, 2820, q2["landed_total"].(float64), 0.001)
	require.InDelta(t, 2499, q3["landed_total"].(float64), 0.001)
	ql2 := q2["lines"].([]any)[0].(map[string]any)
	require.InDelta(t, 118.75, ql2["freight_share"].(float64), 0.001, "300 shared by line value 997.5 / 2520")
	require.InDelta(t, 11.1625, ql2["landed_unit"].(float64), 0.0001)
	require.Equal(t, true, q3["lowest"])
	for _, x := range rfq["lines"].([]any) {
		require.Equal(t, q3["id"], x.(map[string]any)["best_quote_id"])
	}
	// edit a quote: landed totals re-computed
	rfq = req(a, "PATCH", "/v1/quotes/"+q1["id"].(string), map[string]any{"freight": 100, "version": q1["version"]}, 200)
	for _, x := range rfq["quotes"].([]any) {
		if q := x.(map[string]any); q["id"] == q1["id"] {
			require.InDelta(t, 2725, q["landed_total"].(float64), 0.001)
		}
	}
	// the viewer sees who quoted, not the prices
	vr := req(viewer, "GET", "/v1/rfqs/"+rid, nil, 200)
	require.NotContains(t, vr["quotes"].([]any)[0], "landed_total")
	require.NotContains(t, vr["quotes"].([]any)[0], "lines")
	req(viewer, "POST", "/v1/rfqs/"+rid+"/award", map[string]any{"quote_id": q3["id"]}, 403)

	// ---- award: not the lowest needs a reason; the lowest becomes the PO at once (owner: no approval)
	out := req(a, "POST", "/v1/rfqs/"+rid+"/award", map[string]any{"quote_id": q1["id"]}, 422)
	require.Equal(t, "required", out["error"].(map[string]any)["fields"].(map[string]any)["reason"])
	po := req(a, "POST", "/v1/rfqs/"+rid+"/award", map[string]any{"quote_id": q3["id"]}, 201)
	pid := po["id"].(string)
	require.Equal(t, "ordered", po["status"])
	require.Regexp(t, `^PO\d\d-0001$`, po["po_no"])
	require.Equal(t, day(2), po["expected_on"], "today + 2 delivery days")
	require.Equal(t, today, po["ordered_on"])
	require.InDelta(t, 2499, po["total"].(float64), 0.001)
	require.Equal(t, rfq["no"], po["rfq"].(map[string]any)["no"])
	rfq = req(a, "GET", "/v1/rfqs/"+rid, nil, 200)
	require.Equal(t, "awarded", rfq["status"])
	for _, x := range rfq["quotes"].([]any) {
		q := x.(map[string]any)
		want := "lost"
		if q["id"] == q3["id"] {
			want = "awarded"
		}
		require.Equal(t, want, q["status"])
	}
	require.Equal(t, "ordered", req(a, "GET", "/v1/purchase-requests/"+pr["id"].(string), nil, 200)["status"])
	req(a, "POST", "/v1/rfqs/"+rid+"/award", map[string]any{"quote_id": q3["id"]}, 409)
	req(a, "DELETE", "/v1/quotes/"+q3["id"].(string), nil, 409)
	req(a, "POST", "/v1/rfqs/"+rid+"/cancel", nil, 409)
	req(a, "DELETE", "/v1/rfqs/"+rid, nil, 409)

	// ---- first goods receipt on time: 60 of 100 kg urea, 50 kg DAP of which 5 rejected
	pl := po["lines"].([]any)
	plu, pld := pl[0].(map[string]any)["id"], pl[1].(map[string]any)["id"]
	req(a, "POST", "/v1/purchases/"+pid+"/receipts", map[string]any{"lines": []any{map[string]any{"purchase_line_id": plu, "qty_received": 101}}}, 422)
	req(a, "POST", "/v1/purchases/"+pid+"/receipts", map[string]any{"lines": []any{map[string]any{"purchase_line_id": plu, "qty_received": 1, "qty_rejected": 2}}}, 422)
	req(worker, "POST", "/v1/purchases/"+pid+"/receipts", map[string]any{"lines": []any{map[string]any{"purchase_line_id": plu, "qty_received": 1}}}, 404)
	g1id := uuid.New()
	g1body := map[string]any{"id": g1id, "date": today, "notes": "Truck 1", "lines": []any{
		map[string]any{"purchase_line_id": plu, "qty_received": 60},
		map[string]any{"purchase_line_id": pld, "qty_received": 50, "qty_rejected": 5, "reason": "Torn bags"}}}
	po = req(keeper, "POST", "/v1/purchases/"+pid+"/receipts", g1body, 200)
	require.Equal(t, "ordered", po["status"], "partly received")
	again := req(keeper, "POST", "/v1/purchases/"+pid+"/receipts", g1body, 200) // offline replay: no second receipt
	require.Len(t, again["receipts"], 1)
	rc := po["receipts"].([]any)[0].(map[string]any)
	require.Regexp(t, `^GRN\d\d-0001$`, rc["no"])
	rv := rc["review"].(map[string]any)
	require.Equal(t, 5.0, rv["on_time"])
	require.Equal(t, 3.0, rv["quality"], "5 of 110 rejected = 4.5 %")
	require.Equal(t, 5.0, rv["price"], "awarded the lowest landed cost")
	l0 := po["lines"].([]any)[1].(map[string]any)
	require.Equal(t, 50.0, l0["received"])
	require.Equal(t, 5.0, l0["rejected"])
	// stock and payable: 60 × 10.29 + 45 × 29.4 = 617.4 + 1323 = 1940.4
	bal := balances()
	require.InDelta(t, 1940.4, bal["stock"], 0.001)
	require.InDelta(t, 1940.4, bal["ap"], 0.001)
	var ureaBal float64
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT coalesce(sum(qty),0)::float8 FROM stock_moves WHERE item_id=$1`, urea["id"]).Scan(&ureaBal))
	require.Equal(t, 60.0, ureaBal)
	req(a, "POST", "/v1/purchases/"+pid+"/receive", nil, 409)
	req(a, "POST", "/v1/purchases/"+pid+"/cancel", nil, 409)
	// one review so far → not enough data for a score
	sc := req(a, "GET", "/v1/parties/"+s3["id"].(string), nil, 200)["score"].(map[string]any)
	require.Nil(t, sc["score"])
	require.Equal(t, 1.0, sc["reviews"])

	// ---- second receipt a week late: the rest; the purchase is received; on-time drops
	po = req(a, "POST", "/v1/purchases/"+pid+"/receipts", map[string]any{"date": day(9), "lines": []any{
		map[string]any{"purchase_line_id": plu, "qty_received": 40},
		map[string]any{"purchase_line_id": pld, "qty_received": 5}}}, 200)
	require.Equal(t, "received", po["status"])
	require.InDelta(t, 2499, po["total"].(float64), 0.001)
	rv2 := po["receipts"].([]any)[1].(map[string]any)["review"].(map[string]any)
	require.Equal(t, 7.0, rv2["days_late"])
	require.Equal(t, 2.0, rv2["on_time"])
	require.Equal(t, 5.0, rv2["quality"])
	sc = req(a, "GET", "/v1/parties/"+s3["id"].(string), nil, 200)["score"].(map[string]any)
	require.Equal(t, 3.5, sc["on_time"], "(5 + 2) / 2: the late delivery pulled it down")
	require.Equal(t, 4.0, sc["quality"])
	require.InDelta(t, 4.0, sc["score"].(float64), 0.001, "0.4 × 3.5 + 0.4 × 4 + 0.2 × 5")
	bal = balances()
	require.InDelta(t, 2499, bal["stock"], 0.001)
	require.InDelta(t, 2499, bal["ap"], 0.001)
	req(a, "POST", "/v1/purchases/"+pid+"/receipts", map[string]any{"lines": []any{map[string]any{"purchase_line_id": plu, "qty_received": 1}}}, 409)

	// correct a review by hand; a score outside 1–5 is refused
	revs := req(a, "GET", "/v1/vendor-reviews?filter[party_id]="+s3["id"].(string), nil, 200)["items"].([]any)
	require.Len(t, revs, 2)
	r0 := revs[0].(map[string]any)
	req(a, "PATCH", "/v1/vendor-reviews/"+r0["id"].(string), map[string]any{"quality": 6, "version": r0["version"]}, 422)
	r0 = req(a, "PATCH", "/v1/vendor-reviews/"+r0["id"].(string), map[string]any{"on_time": 1, "note": "Came after two calls", "version": r0["version"]}, 200)
	require.Equal(t, true, r0["edited"])
	require.Equal(t, 3.0, req(a, "GET", "/v1/parties/"+s3["id"].(string), nil, 200)["score"].(map[string]any)["on_time"])
	req(b, "PATCH", "/v1/vendor-reviews/"+r0["id"].(string), map[string]any{"note": "x", "version": r0["version"]}, 404)

	// pay it: payment allocated to the purchase clears the payable
	req(a, "POST", "/v1/payments", map[string]any{"party_id": s3["id"], "direction": "out", "amount": 2499, "method": "bank", "date": day(9),
		"allocations": []any{map[string]any{"purchase_id": pid, "amount": 2499}}}, 201)
	require.InDelta(t, 0, balances()["ap"], 0.001)
	require.Equal(t, "paid", req(a, "GET", "/v1/purchases/"+pid, nil, 200)["status"])

	// ---- approval: a manager's award over the threshold waits; the owner approves → it becomes the PO
	var ver int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT version FROM orgs WHERE id=$1`, org).Scan(&ver))
	req(a, "PATCH", "/v1/org/settings", map[string]any{"approval_enabled": true, "version": ver}, 200)
	req(a, "POST", "/v1/approval-rules", map[string]any{"kind": "purchase", "min_amount": 1000}, 201)
	rfq2 := req(manager, "POST", "/v1/rfqs", map[string]any{"title": "Seed", "party_ids": []any{s1["id"]},
		"lines": []any{map[string]any{"item_id": dap["id"], "qty": 100}}}, 201)
	rfq2 = req(manager, "POST", "/v1/quotes", map[string]any{"rfq_id": rfq2["id"], "party_id": s1["id"], "delivery_days": 5,
		"lines": []any{map[string]any{"rfq_line_id": rfq2["lines"].([]any)[0].(map[string]any)["id"], "price": 30}}}, 201)
	po2 := req(manager, "POST", "/v1/rfqs/"+rfq2["id"].(string)+"/award", map[string]any{"quote_id": rfq2["quotes"].([]any)[0].(map[string]any)["id"]}, 201)
	require.Equal(t, "pending", po2["status"])
	require.Nil(t, po2["po_no"])
	req(manager, "POST", "/v1/purchases/"+po2["id"].(string)+"/order", nil, 409)
	req(manager, "POST", "/v1/purchases/"+po2["id"].(string)+"/receipts", map[string]any{"lines": []any{
		map[string]any{"purchase_line_id": po2["lines"].([]any)[0].(map[string]any)["id"], "qty_received": 1}}}, 409)
	req(a, "POST", "/v1/approvals/"+po2["approval_id"].(string)+"/decide", map[string]any{"decision": "approve"}, 200)
	po2 = req(a, "GET", "/v1/purchases/"+po2["id"].(string), nil, 200)
	require.Equal(t, "ordered", po2["status"])
	require.Regexp(t, `^PO\d\d-0002$`, po2["po_no"])
	require.Equal(t, day(5), po2["expected_on"])
	po2 = req(a, "POST", "/v1/purchases/"+po2["id"].(string)+"/order", map[string]any{"expected_on": day(6)}, 200)
	require.Equal(t, day(6), po2["expected_on"])

	// ---- close short: 70 of 100 delivered; nothing more expected or owed
	req(manager, "POST", "/v1/purchases/"+po2["id"].(string)+"/close", nil, 409) // nothing received yet
	po2 = req(a, "POST", "/v1/purchases/"+po2["id"].(string)+"/receipts", map[string]any{"date": day(4), "lines": []any{
		map[string]any{"purchase_line_id": po2["lines"].([]any)[0].(map[string]any)["id"], "qty_received": 70}}}, 200)
	require.Equal(t, "ordered", po2["status"])
	po2 = req(manager, "POST", "/v1/purchases/"+po2["id"].(string)+"/close", nil, 200)
	require.Equal(t, "received", po2["status"])
	require.InDelta(t, 2100, po2["total"].(float64), 0.001)
	require.InDelta(t, 2100, balances()["ap"], 0.001)

	// a manual purchase is ordered by hand too (no quote → no expected date unless given)
	mp := req(a, "POST", "/v1/purchases", map[string]any{"party_id": s2["id"], "submit": true,
		"lines": []any{map[string]any{"item_id": urea["id"], "qty": 10, "price": 9, "freight": 10}}}, 201)
	require.InDelta(t, 100, mp["total"].(float64), 0.001, "90 + 10 freight")
	mp = req(a, "POST", "/v1/purchases/"+mp["id"].(string)+"/order", nil, 200)
	require.Equal(t, "ordered", mp["status"])
	require.Nil(t, mp["expected_on"])
	mp = req(a, "POST", "/v1/purchases/"+mp["id"].(string)+"/receive", nil, 200)
	require.InDelta(t, 100, balances()["stock"]-2499-2100, 0.001, "freight in the stock cost")
	asset := req(a, "POST", "/v1/purchases", map[string]any{"is_asset": true, "submit": true, "lines": []any{map[string]any{"item_id": urea["id"], "qty": 1, "price": 1}}}, 201)
	req(a, "POST", "/v1/purchases/"+asset["id"].(string)+"/receipts", map[string]any{"lines": []any{
		map[string]any{"purchase_line_id": asset["lines"].([]any)[0].(map[string]any)["id"], "qty_received": 1}}}, 409)
	req(a, "POST", "/v1/purchases/"+asset["id"].(string)+"/cancel", nil, 200)

	// ---- an RFQ that is cancelled; a quote deleted; the cancelled RFQ deleted
	rfq3 := req(a, "POST", "/v1/rfqs", map[string]any{"party_ids": []any{s1["id"]}, "lines": []any{map[string]any{"item_id": urea["id"], "qty": 5}}}, 201)
	rfq3 = req(a, "POST", "/v1/quotes", map[string]any{"rfq_id": rfq3["id"], "party_id": s2["id"],
		"lines": []any{map[string]any{"rfq_line_id": rfq3["lines"].([]any)[0].(map[string]any)["id"], "price": 9}}}, 201)
	require.Len(t, rfq3["parties"], 2, "an uninvited supplier who quotes joins the RFQ")
	rfq3 = req(a, "DELETE", "/v1/quotes/"+rfq3["quotes"].([]any)[0].(map[string]any)["id"].(string), nil, 200)
	require.Empty(t, rfq3["quotes"])
	req(a, "POST", "/v1/rfqs/"+rfq3["id"].(string)+"/cancel", nil, 200)
	req(a, "POST", "/v1/quotes", map[string]any{"rfq_id": rfq3["id"], "party_id": s2["id"],
		"lines": []any{map[string]any{"rfq_line_id": rfq3["lines"].([]any)[0].(map[string]any)["id"], "price": 9}}}, 409)
	req(a, "DELETE", "/v1/rfqs/"+rfq3["id"].(string), nil, 204)
	require.Len(t, req(a, "GET", "/v1/rfqs", nil, 200)["items"], 2)

	// ---- tenancy and access
	req(b, "GET", "/v1/rfqs/"+rid, nil, 404)
	req(b, "GET", "/v1/purchase-requests/"+pr["id"].(string), nil, 404)
	req(b, "POST", "/v1/rfqs/"+rid+"/award", map[string]any{"quote_id": q1["id"]}, 404)
	req(b, "PATCH", "/v1/quotes/"+q1["id"].(string), map[string]any{"freight": 1, "version": 1}, 404)
	req(b, "POST", "/v1/purchases/"+pid+"/receipts", map[string]any{"lines": []any{map[string]any{"purchase_line_id": plu, "qty_received": 1}}}, 404)
	req(b, "POST", "/v1/quotes", map[string]any{"rfq_id": rid, "party_id": s1["id"], "lines": []any{map[string]any{"rfq_line_id": lu, "price": 1}}}, 404)
	require.Empty(t, req(b, "GET", "/v1/vendor-reviews", nil, 200)["items"])
	req(worker, "GET", "/v1/rfqs", nil, 404)
	req(worker, "GET", "/v1/purchase-requests", nil, 404)

	// the export carries what this member raised and received
	exp := req(keeper, "GET", "/v1/me/export", nil, 200)
	require.NotEmpty(t, exp["purchase_requests_raised"])
	require.NotEmpty(t, exp["goods_received"])
	require.NotEmpty(t, req(a, "GET", "/v1/me/export", nil, 200)["rfqs_written"])
	require.NotEmpty(t, req(a, "GET", "/v1/me/export", nil, 200)["vendor_review_notes"])
	checkLedger(t, d.DB)
}
