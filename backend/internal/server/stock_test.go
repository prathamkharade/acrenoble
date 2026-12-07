package server

// M4 e2e: items + parties (phone encrypted at rest); approvals on, purchase rule ≥ 10 000:
// a storekeeper's small purchase is approved at once, a large one waits; receiving it is
// refused until the storekeeper's manager approves from the inbox; received purchases
// post FIFO stock layers. Activity inputs are issued from stock at FIFO cost when the
// spray is done (PPE required) and returned when it is reopened. A done spray blocks a
// harvest on the same field inside its PHI with the reason and the safe date, but not on
// another field; REI blocks other work; a banned product and an over-label dose are
// refused; a chemical_application rule holds a member's spray until approved. Money is
// hidden without see_money; another org's ids → 404.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStockFlow(t *testing.T) {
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
	a, b := enrol("spices"), enrol("rivalspice")
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	var product, banned string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO catalog_items(kind, name, attrs, reg_status, status)
		VALUES ('pesticide','Testacloprid 10% SL','{"phi_days":7,"rei_hours":24,"dose_max":2,"dose_unit":"ml/l"}','registered','approved') RETURNING id::text`).Scan(&product))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE name='Endosulfan'`).Scan(&banned))
	post := func(tok, path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, tok, body)
		require.Equal(t, http.StatusCreated, st, out)
		return out
	}
	balance := func(tok, item string) float64 {
		t.Helper()
		st, out := call(t, app, "GET", "/v1/items/"+item, tok, nil)
		require.Equal(t, http.StatusOK, st, out)
		return out["balance"].(float64)
	}

	// ---- items + parties
	st, out := call(t, app, "POST", "/v1/items", a, map[string]any{"name": "Spray oil"})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "required", out["error"].(map[string]any)["fields"].(map[string]any)["category"])
	item := post(a, "/v1/items", map[string]any{"name": "Testacloprid", "category": lookup("item_category", "pesticide"), "unit": "l",
		"catalog_id": product, "min_stock": 5, "default_price": 90})
	itemID := item["id"].(string)
	require.Equal(t, 0.0, item["balance"])
	require.Equal(t, true, item["low"])
	party := post(a, "/v1/parties", map[string]any{"kind": "supplier", "name": "Agro Kendra", "contact_name": "Suresh", "phone": "+91 98220 12345", "gstin": "27abcde1234f1z5"})
	require.Equal(t, "+91 98220 12345", party["phone"])
	require.Equal(t, "27ABCDE1234F1Z5", party["gstin"])
	var enc []byte
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT phone_enc FROM parties WHERE id=$1`, party["id"]).Scan(&enc))
	require.NotContains(t, string(enc), "98220")
	st, _ = call(t, app, "GET", "/v1/parties/"+party["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "GET", "/v1/items/"+itemID, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	_, out = call(t, app, "GET", "/v1/items?low_stock=true", a, nil)
	require.Len(t, out["items"].([]any), 1)

	// ---- members: storekeeper reports to a manager
	_, roles := call(t, app, "GET", "/v1/org/roles", a, nil)
	roleID := func(name string) any {
		for _, r := range roles["items"].([]any) {
			if r.(map[string]any)["name"] == name {
				return r.(map[string]any)["id"]
			}
		}
		t.Fatalf("role %s", name)
		return nil
	}
	st, mgr := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Meena", "login": "meena", "role_id": roleID("Manager"), "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, mgr)
	mgrID := mgr["member"].(map[string]any)["id"]
	manager := signInFirstTime(t, app, "spices.meena", mgr["temporary_password"].(string))
	st, sk := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Sanjay", "login": "sanjay", "role_id": roleID("Storekeeper"),
		"age_confirmed": true, "reports_to": mgrID})
	require.Equal(t, http.StatusCreated, st, sk)
	keeper := signInFirstTime(t, app, "spices.sanjay", sk["temporary_password"].(string))

	// ---- approvals on; purchase rule ≥ 10 000 (approver: requester's manager)
	var ver int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT version FROM orgs WHERE code='spices'`).Scan(&ver))
	st, out = call(t, app, "PATCH", "/v1/org/settings", a, map[string]any{"approval_enabled": true, "version": ver})
	require.Equal(t, http.StatusOK, st, out)
	st, _ = call(t, app, "POST", "/v1/approval-rules", manager, map[string]any{"kind": "purchase", "min_amount": 10000})
	require.Equal(t, http.StatusForbidden, st) // Manager lacks settings.edit
	rule := post(a, "/v1/approval-rules", map[string]any{"kind": "purchase", "min_amount": 10000})
	require.Equal(t, 10000.0, rule["min_amount"])

	small := post(keeper, "/v1/purchases", map[string]any{"party_id": party["id"], "submit": true,
		"lines": []any{map[string]any{"item_id": itemID, "qty": 2, "price": 100}}})
	require.Equal(t, "approved", small["status"])
	require.NotContains(t, small, "total") // storekeeper has no see_money

	// B9: a draft is edited, submitted and cancelled; a cancelled purchase can be deleted; the list shows them
	draftBody := map[string]any{"party_id": party["id"], "lines": []any{map[string]any{"item_id": itemID, "qty": 1, "price": 10}}}
	draft := post(a, "/v1/purchases", draftBody)
	require.Equal(t, "draft", draft["status"])
	draftID := draft["id"].(string)
	st, out = call(t, app, "PATCH", "/v1/purchases/"+draftID, a, map[string]any{"party_id": party["id"], "invoice_no": "D-1",
		"lines": []any{map[string]any{"item_id": itemID, "qty": 2, "price": 10}}, "version": draft["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 20.0, out["total"])
	st, out = call(t, app, "POST", "/v1/purchases/"+draftID+"/submit", a, map[string]any{})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "approved", out["status"], "under the rule's amount")
	st, out = call(t, app, "POST", "/v1/purchases/"+draftID+"/cancel", a, map[string]any{})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "cancelled", out["status"])
	st, out = call(t, app, "GET", "/v1/purchases?filter[status]=cancelled", a, nil)
	require.Equal(t, http.StatusOK, st, out)
	require.Len(t, out["items"], 1)
	st, _ = call(t, app, "DELETE", "/v1/purchases/"+draftID, b, nil)
	require.Equal(t, http.StatusNotFound, st, "another org's purchase")
	st, _ = call(t, app, "DELETE", "/v1/purchases/"+small["id"].(string), a, nil)
	require.Equal(t, http.StatusConflict, st, "an approved purchase stays")
	st, _ = call(t, app, "DELETE", "/v1/purchases/"+draftID, a, nil)
	require.Equal(t, http.StatusNoContent, st)
	big := post(keeper, "/v1/purchases", map[string]any{"party_id": party["id"], "submit": true,
		"lines": []any{map[string]any{"item_id": itemID, "qty": 100, "price": 150}}})
	require.Equal(t, "pending", big["status"])
	bigID := big["id"].(string)
	_, out = call(t, app, "GET", "/v1/purchases/"+bigID, a, nil)
	require.Equal(t, 15000.0, out["total"])
	st, out = call(t, app, "POST", "/v1/purchases/"+bigID+"/receive", keeper, map[string]any{})
	require.Equal(t, http.StatusConflict, st)
	require.Equal(t, "approval_pending", errCode(out))
	st, _ = call(t, app, "GET", "/v1/approvals", keeper, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, out = call(t, app, "GET", "/v1/purchases/"+bigID, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	_, inbox := call(t, app, "GET", "/v1/approvals?mine=true&filter[status]=pending", manager, nil)
	require.Len(t, inbox["items"].([]any), 1)
	ap := inbox["items"].([]any)[0].(map[string]any)
	require.Equal(t, bigID, ap["entity_id"])
	require.Equal(t, true, ap["can_decide"])
	require.Equal(t, 15000.0, ap["amount"])
	st, out = call(t, app, "POST", "/v1/approvals/"+ap["id"].(string)+"/decide", b, map[string]any{"decision": "approve"})
	require.Equal(t, http.StatusNotFound, st, out)
	st, out = call(t, app, "POST", "/v1/approvals/"+ap["id"].(string)+"/decide", manager, map[string]any{"decision": "approve", "comment": "ok"})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "POST", "/v1/approvals/"+ap["id"].(string)+"/decide", manager, map[string]any{"decision": "reject"})
	require.Equal(t, http.StatusConflict, st)

	// receive both: FIFO layers 2 @ 100, then 100 @ 150
	for _, id := range []string{small["id"].(string), bigID} {
		st, out = call(t, app, "POST", "/v1/purchases/"+id+"/receive", keeper, map[string]any{})
		require.Equal(t, http.StatusOK, st, out)
		require.Equal(t, "received", out["status"])
	}
	require.Equal(t, 102.0, balance(a, itemID))
	st, _ = call(t, app, "POST", "/v1/purchases/"+bigID+"/receive", keeper, map[string]any{})
	require.Equal(t, http.StatusConflict, st)
	st, out = call(t, app, "POST", "/v1/purchases/"+bigID+"/pay", a, map[string]any{"amount": 15000})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "paid", out["status"])

	// ---- spray with inputs, issued at FIFO cost when done
	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	f1 := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"})
	f2 := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F2"})
	plot := post(a, "/v1/plots", map[string]any{"field_id": f1["id"], "name": "P1"})
	sprayType, harvestType := lookup("activity_type", "spray"), lookup("activity_type", "harvest")

	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"field_id": f1["id"], "type": sprayType, "chem": map[string]any{"product_id": banned}})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "product_banned", errCode(out))
	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"field_id": f1["id"], "type": sprayType, "chem": map[string]any{"product_id": product, "dose": 3}})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "dose_above_max", errCode(out))

	spray := post(a, "/v1/activities", map[string]any{"field_id": f1["id"], "type": sprayType, "title": "Spray F1",
		"chem": map[string]any{"product_id": product, "dose": 1.5}})
	sprayID := spray["id"].(string)
	chem := spray["chem"].(map[string]any)
	require.Equal(t, 7.0, chem["phi_days"]) // copied from the label
	require.Equal(t, 24.0, chem["rei_hours"])
	st, out = call(t, app, "POST", "/v1/activity-inputs/"+sprayID, a, map[string]any{"item_id": itemID, "qty": 10})
	require.Equal(t, http.StatusCreated, st, out)
	// B9: an input added by mistake is removed before the work is done
	st, extra := call(t, app, "POST", "/v1/activity-inputs/"+sprayID, a, map[string]any{"item_id": itemID, "qty": 3})
	require.Equal(t, http.StatusCreated, st, extra)
	var extraID string
	for _, x := range extra["items"].([]any) { // the answer is the activity's input list
		if x.(map[string]any)["qty"] == 3.0 {
			extraID = x.(map[string]any)["id"].(string)
		}
	}
	require.NotEmpty(t, extraID, extra)
	st, _ = call(t, app, "DELETE", "/v1/activity-inputs/"+sprayID+"/"+extraID, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, out = call(t, app, "DELETE", "/v1/activity-inputs/"+sprayID+"/"+extraID, a, nil)
	require.Contains(t, []int{http.StatusOK, http.StatusNoContent}, st, out)
	_, out = call(t, app, "GET", "/v1/activity-inputs/"+sprayID, a, nil)
	require.Len(t, out["items"], 1)
	require.Equal(t, 102.0, balance(a, itemID)) // not issued until done
	st, out = call(t, app, "PATCH", "/v1/activities/"+sprayID, a, map[string]any{"status": "done", "version": spray["version"]})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "ppe_required", errCode(out))
	st, out = call(t, app, "PATCH", "/v1/activities/"+sprayID, a, map[string]any{"status": "done", "version": spray["version"],
		"chem": map[string]any{"product_id": product, "dose": 1.5, "ppe_confirmed": true, "phi_days": 7, "rei_hours": 24}})
	require.Equal(t, http.StatusOK, st, out)
	sprayVer := out["version"]
	require.Equal(t, 92.0, balance(a, itemID))
	_, out = call(t, app, "GET", "/v1/activity-inputs/"+sprayID, a, nil)
	in0 := out["items"].([]any)[0].(map[string]any)
	require.Equal(t, true, in0["issued"])
	require.InDelta(t, 2*100+8*150, in0["cost"], 0.001) // FIFO: 2 @ 100 then 8 @ 150
	_, out = call(t, app, "GET", "/v1/stock-moves?filter[item_id]="+itemID+"&filter[kind]=issue", a, nil)
	require.Len(t, out["items"].([]any), 1)

	// ---- PHI: harvest on the same field (plot inside it) is blocked with a reason; another field is fine
	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"plot_id": plot["id"], "type": harvestType, "title": "Pick P1",
		"due_at": time.Now().Add(48 * time.Hour).Format(time.RFC3339)})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "phi_active", errCode(out))
	fields := out["error"].(map[string]any)["fields"].(map[string]any)
	require.Equal(t, time.Now().AddDate(0, 0, 7).Format("2006-01-02"), fields["safe_from"])
	require.Contains(t, out["error"].(map[string]any)["message"], "Testacloprid")
	// PHI counts org-local days: a harvest planned for today 18:00 is inside the PHI of a spray done today
	// at 19:00 (the Record form plans harvests at 18:00; found by the Android e2e run in the evening).
	var origDone time.Time
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT done_at FROM activities WHERE id=$1`, sprayID).Scan(&origDone))
	var at18 string
	require.NoError(t, d.DB.QueryRow(ctx, `WITH day AS (SELECT date_trunc('day', now() AT TIME ZONE 'Asia/Kolkata') AS d)
		UPDATE activities SET done_at = ((SELECT d FROM day) + interval '19 hours') AT TIME ZONE 'Asia/Kolkata' WHERE id=$1
		RETURNING to_char((((SELECT d FROM day) + interval '18 hours') AT TIME ZONE 'Asia/Kolkata') AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`, sprayID).Scan(&at18))
	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"plot_id": plot["id"], "type": harvestType, "title": "Pick P1 tonight", "due_at": at18})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "phi_active", errCode(out))
	_, err := d.DB.Exec(ctx, `UPDATE activities SET done_at=$2 WHERE id=$1`, sprayID, origDone)
	require.NoError(t, err)
	post(a, "/v1/activities", map[string]any{"field_id": f2["id"], "type": harvestType, "title": "Pick F2",
		"due_at": time.Now().Add(48 * time.Hour).Format(time.RFC3339)})
	post(a, "/v1/activities", map[string]any{"field_id": f1["id"], "type": harvestType, "title": "Pick F1 later",
		"due_at": time.Now().AddDate(0, 0, 8).Format(time.RFC3339)})

	// REI: other work on F1 right now is blocked; planned work is fine
	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"field_id": f1["id"], "type": lookup("activity_type", "weeding"), "status": "in_progress"})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "rei_active", errCode(out))

	// a second spray on F2 while a harvest is planned there inside its PHI → refused
	st, out = call(t, app, "POST", "/v1/activities", a, map[string]any{"field_id": f2["id"], "type": sprayType, "chem": map[string]any{"product_id": product}})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "harvest_in_phi", errCode(out))

	// reopening the spray returns its inputs to stock
	st, out = call(t, app, "PATCH", "/v1/activities/"+sprayID, a, map[string]any{"status": "todo", "version": sprayVer})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 102.0, balance(a, itemID))

	// ---- chemical_application rule: a manager's spray waits for the owner's approval
	post(a, "/v1/approval-rules", map[string]any{"kind": "chemical_application"})
	f3 := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F3"})
	ms := post(manager, "/v1/activities", map[string]any{"field_id": f3["id"], "type": sprayType, "chem": map[string]any{"product_id": product}})
	require.Equal(t, "pending", ms["approval_status"])
	st, out = call(t, app, "PATCH", "/v1/activities/"+ms["id"].(string), manager, map[string]any{"status": "in_progress", "version": ms["version"]})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "approval_pending", errCode(out))
	_, inbox = call(t, app, "GET", "/v1/approvals?mine=true", manager, nil)
	require.Empty(t, inbox["items"].([]any)) // cannot approve their own
	_, inbox = call(t, app, "GET", "/v1/approvals?mine=true", a, nil)
	require.Len(t, inbox["items"].([]any), 1)
	st, out = call(t, app, "POST", "/v1/approvals/"+inbox["items"].([]any)[0].(map[string]any)["id"].(string)+"/decide", a, map[string]any{"decision": "approve"})
	require.Equal(t, http.StatusOK, st, out)
	_, cur := call(t, app, "GET", "/v1/activities/"+ms["id"].(string), manager, nil)
	require.Equal(t, "approved", cur["approval_status"])
	st, out = call(t, app, "PATCH", "/v1/activities/"+ms["id"].(string), manager, map[string]any{"status": "in_progress", "version": cur["version"]})
	require.Equal(t, http.StatusOK, st, out)

	// ---- history and manual stock moves
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE entity='purchases' AND entity_id=$1`, bigID).Scan(&n))
	require.GreaterOrEqual(t, n, 3) // create, receive, pay
	st, out = call(t, app, "POST", "/v1/stock-moves", keeper, map[string]any{"item_id": itemID, "kind": "damage", "qty": 2})
	require.Equal(t, http.StatusCreated, st, out)
	require.Equal(t, 100.0, out["balance"])
	st, _ = call(t, app, "POST", "/v1/stock-moves", keeper, map[string]any{"item_id": itemID, "kind": "sale_out", "qty": 2})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	st, _ = call(t, app, "DELETE", "/v1/items/"+itemID, a, nil)
	require.Equal(t, http.StatusConflict, st) // stock on hand
}
