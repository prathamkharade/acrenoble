package server

// M5 e2e: people (phone encrypted at rest), the worker ledger and approvals.
// Milestone check: advance 5000 (an accountant's, waits for the manager's approval and does
// not count until then) → repay 2000 → balance 3000, every entry kept; a reversal appends an
// adjustment instead of deleting; settle_all crosses off only at zero balance. Attendance is
// an upsert per person/day and daily wages are computed from it once per range. Expenses and
// outgoing payments over a rule wait for approval; a posted payment allocated to a purchase
// marks it paid; budgets show posted expenses as actual. Money is hidden without see_money; a
// role without money modules gets 404 on them (APP.md TODO 1); another org's ids → 404.

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestMoneyFlow(t *testing.T) {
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
	a, b := enrol("mango"), enrol("rivalmango")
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

	// ---- members: accountant reports to a manager; a field worker; a viewer
	_, err := d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE code='mango')`)
	require.NoError(t, err)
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
	member := func(name, login, role string, extra map[string]any) (string, any) {
		body := map[string]any{"name": name, "login": login, "role_id": roleID(role), "age_confirmed": true}
		for k, v := range extra {
			body[k] = v
		}
		st, out := call(t, app, "POST", "/v1/org/members", a, body)
		require.Equal(t, http.StatusCreated, st, out)
		// The sign-in flow is covered by TestTenancyFlow; minting tokens here keeps this test under
		// the auth rate limit (10/min per IP).
		uid := out["member"].(map[string]any)["id"].(string)
		_, err := d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
		require.NoError(t, err)
		tok, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
		require.NoError(t, err)
		return tok, uid
	}
	manager, mgrID := member("Meena", "meena", "Manager", nil)
	acct, _ := member("Sunita", "sunita", "Accountant", map[string]any{"reports_to": mgrID})
	worker, workerID := member("Ravi", "ravi", "Field worker", nil)
	viewer, _ := member("Vik", "vik", "Viewer", nil)

	// ---- people
	st, out := call(t, app, "POST", "/v1/people", a, map[string]any{"name": " "})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	ramesh := post(a, "/v1/people", map[string]any{"name": "Ramesh", "type": "daily", "phone": "+91 99887 77665",
		"job": lookup("job", "labourer"), "skills": []any{lookup("skill", "pruning")}, "wage_type": "daily", "wage_rate": 400})
	pid := ramesh["id"].(string)
	require.Equal(t, "+91 99887 77665", ramesh["phone"])
	require.Equal(t, 0.0, ramesh["balance"])
	var enc []byte
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT phone_enc FROM people WHERE id=$1`, pid).Scan(&enc))
	require.NotContains(t, string(enc), "99887")
	var hist string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT diff::text FROM record_history WHERE entity='people' AND entity_id=$1`, pid).Scan(&hist))
	require.NotContains(t, hist, "99887")
	st, _ = call(t, app, "GET", "/v1/people/"+pid, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	vp := get(viewer, "/v1/people/"+pid)
	require.NotContains(t, vp, "balance")
	require.NotContains(t, vp, "wage_rate")

	// ---- approvals on; worker_advance rule ≥ 1000 (approver: requester's manager)
	var ver int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT version FROM orgs WHERE code='mango'`).Scan(&ver))
	st, out = call(t, app, "PATCH", "/v1/org/settings", a, map[string]any{"approval_enabled": true, "version": ver})
	require.Equal(t, http.StatusOK, st, out)
	post(a, "/v1/approval-rules", map[string]any{"kind": "worker_advance", "min_amount": 1000})
	post(a, "/v1/approval-rules", map[string]any{"kind": "expense", "min_amount": 5000})
	post(a, "/v1/approval-rules", map[string]any{"kind": "payment", "min_amount": 10000})

	balance := func() float64 { t.Helper(); return get(a, "/v1/people/"+pid)["balance"].(float64) }
	decide := func(tok, entityID, decision string) {
		t.Helper()
		_, inbox := call(t, app, "GET", "/v1/approvals?mine=true&filter[status]=pending", tok, nil)
		for _, x := range inbox["items"].([]any) {
			if ap := x.(map[string]any); ap["entity_id"] == entityID {
				require.Equal(t, true, ap["can_decide"])
				st, out := call(t, app, "POST", "/v1/approvals/"+ap["id"].(string)+"/decide", tok, map[string]any{"decision": decision})
				require.Equal(t, http.StatusOK, st, out)
				return
			}
		}
		t.Fatalf("no pending approval for %s", entityID)
	}

	// ---- milestone check: advance 5000 → repay 2000 → balance 3000, history intact
	adv := post(acct, "/v1/worker-ledger", map[string]any{"person_id": pid, "kind": "advance", "amount": 5000, "method": "cash"})
	require.Equal(t, "pending", adv["status"])
	require.Equal(t, 0.0, balance()) // pending does not count
	st, _ = call(t, app, "POST", "/v1/worker-ledger", worker, map[string]any{"person_id": pid, "kind": "advance", "amount": 10})
	require.Equal(t, http.StatusForbidden, st) // field worker: no worker_money.create
	decide(manager, adv["id"].(string), "approve")
	require.Equal(t, 5000.0, balance())
	rep := post(acct, "/v1/worker-ledger", map[string]any{"person_id": pid, "kind": "repayment", "amount": 2000})
	require.Equal(t, "posted", rep["status"])
	require.Equal(t, -2000.0, rep["effect"])
	require.Equal(t, 3000.0, balance())
	list := get(a, "/v1/worker-ledger?filter[person_id]="+pid)["items"].([]any)
	require.Len(t, list, 2)

	// a wrong entry is reversed, not deleted; reversing twice is refused
	rev := post(acct, "/v1/worker-ledger/"+rep["id"].(string)+"/reverse", map[string]any{"notes": "typed twice"})
	require.Equal(t, "adjustment", rev["kind"])
	require.Equal(t, rep["id"], rev["reverses"])
	require.Equal(t, 5000.0, balance())
	st, out = call(t, app, "POST", "/v1/worker-ledger/"+rep["id"].(string)+"/reverse", acct, map[string]any{})
	require.Equal(t, http.StatusConflict, st)
	require.Equal(t, "cannot_reverse", errCode(out))
	post(acct, "/v1/worker-ledger", map[string]any{"person_id": pid, "kind": "repayment", "amount": 2000})
	require.Equal(t, 3000.0, balance())
	require.Len(t, get(a, "/v1/worker-ledger?filter[person_id]="+pid)["items"].([]any), 4)
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE entity='worker_ledger'`).Scan(&n))
	require.GreaterOrEqual(t, n, 4)
	st, _ = call(t, app, "DELETE", "/v1/people/"+pid, a, nil)
	require.Equal(t, http.StatusConflict, st) // money history keeps the worker

	// settle: only at zero; then everything open is crossed off (rows stay)
	st, out = call(t, app, "POST", "/v1/worker-ledger", acct, map[string]any{"person_id": pid, "kind": "repayment", "amount": 1000, "settle_all": true})
	require.Equal(t, http.StatusConflict, st)
	require.Equal(t, "balance_not_zero", errCode(out))
	post(acct, "/v1/worker-ledger", map[string]any{"person_id": pid, "kind": "repayment", "amount": 3000, "settle_all": true})
	require.Equal(t, 0.0, balance())
	require.Empty(t, get(a, "/v1/worker-ledger?open=true&filter[person_id]="+pid)["items"].([]any))
	require.Len(t, get(a, "/v1/worker-ledger?filter[person_id]="+pid)["items"].([]any), 5)

	// rejected advance never counts
	adv2 := post(acct, "/v1/worker-ledger", map[string]any{"person_id": pid, "kind": "advance", "amount": 1500})
	decide(manager, adv2["id"].(string), "reject")
	require.Equal(t, "rejected", get(a, "/v1/worker-ledger/"+adv2["id"].(string))["status"])
	require.Equal(t, 0.0, balance())

	// ---- attendance: upsert per day; field worker may mark; wages computed once per range
	st, out = call(t, app, "PUT", "/v1/attendance/day", worker, map[string]any{"date": "2026-11-02",
		"entries": []any{map[string]any{"person_id": pid, "status": "present", "overtime_h": 2}}})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "POST", "/v1/attendance", worker, map[string]any{"person_id": pid, "date": "2026-11-03", "status": "absent"})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "POST", "/v1/attendance", worker, map[string]any{"person_id": pid, "date": "2026-11-03", "status": "half"})
	require.Equal(t, http.StatusOK, st, out) // same day → updated, not duplicated
	require.Equal(t, 2.0, out["version"])
	require.Len(t, get(a, "/v1/attendance?filter[person_id]="+pid)["items"].([]any), 2)
	st, out = call(t, app, "PUT", "/v1/attendance/day", worker, map[string]any{"date": "2026-11-04",
		"entries": []any{map[string]any{"person_id": pid, "status": "sleeping"}}})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "invalid", out["error"].(map[string]any)["fields"].(map[string]any)["entries.0.status"])
	w := post(a, "/v1/people/"+pid+"/wages", map[string]any{"from": "2026-11-01", "to": "2026-11-07"})
	require.Equal(t, 700.0, w["amount"]) // 1.5 days × 400 + 2 h overtime × 50
	require.Equal(t, "wage_earned", w["kind"])
	require.Equal(t, -700.0, balance())
	st, out = call(t, app, "POST", "/v1/people/"+pid+"/wages", a, map[string]any{"from": "2026-11-05", "to": "2026-11-10"})
	require.Equal(t, http.StatusConflict, st)
	require.Equal(t, "wages_overlap", errCode(out))
	_, out = call(t, app, "GET", "/v1/people?owing=true", a, nil)
	require.Len(t, out["items"].([]any), 1)

	// ---- expenses + budget (actual = posted expenses)
	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	field := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"})
	fuel := lookup("expense_category", "fuel")
	bud := post(a, "/v1/budgets", map[string]any{"name": "Fuel Nov", "period_from": "2026-11-01", "period_to": "2026-11-30",
		"category": fuel, "target_type": "farm", "target_id": farm["id"], "amount": 10000})
	require.Equal(t, 0.0, bud["actual"])
	st, out = call(t, app, "POST", "/v1/expenses", acct, map[string]any{"date": "2026-11-05", "amount": 100})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "required", out["error"].(map[string]any)["fields"].(map[string]any)["category"])
	e1 := post(acct, "/v1/expenses", map[string]any{"date": "2026-11-05", "category": fuel, "amount": 1200, "method": "cash",
		"target_type": "field", "target_id": field["id"]})
	require.Equal(t, "posted", e1["status"])
	require.Equal(t, farm["id"], e1["farm_id"]) // derived from the field
	e2 := post(acct, "/v1/expenses", map[string]any{"date": "2026-11-06", "category": fuel, "amount": 6000, "target_type": "farm", "target_id": farm["id"]})
	require.Equal(t, "pending", e2["status"])
	require.Equal(t, 1200.0, get(a, "/v1/budgets/"+bud["id"].(string))["actual"])
	decide(manager, e2["id"].(string), "approve")
	require.Equal(t, 7200.0, get(a, "/v1/budgets/"+bud["id"].(string))["actual"])
	st, out = call(t, app, "PATCH", "/v1/expenses/"+e1["id"].(string), acct, map[string]any{"amount": 1300, "version": 99})
	require.Equal(t, http.StatusConflict, st, out) // stale version
	cur := get(acct, "/v1/expenses/"+e1["id"].(string))
	st, out = call(t, app, "PATCH", "/v1/expenses/"+e1["id"].(string), acct, map[string]any{"amount": 1300, "version": cur["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 7300.0, get(a, "/v1/budgets/"+bud["id"].(string))["actual"])
	require.Len(t, get(a, "/v1/expenses?filter[status]=posted")["items"].([]any), 2)
	ve := get(viewer, "/v1/expenses/"+e1["id"].(string))
	require.NotContains(t, ve, "amount")

	// ---- payments: an outgoing payment over the rule waits; once approved it pays the purchase
	item := post(a, "/v1/items", map[string]any{"name": "Urea", "category": lookup("item_category", "fertilizer"), "unit": "kg"})
	party := post(a, "/v1/parties", map[string]any{"kind": "supplier", "name": "Agro Kendra"})
	pur := post(a, "/v1/purchases", map[string]any{"party_id": party["id"], "submit": true,
		"lines": []any{map[string]any{"item_id": item["id"], "qty": 100, "price": 120}}})
	st, out = call(t, app, "POST", "/v1/purchases/"+pur["id"].(string)+"/receive", a, map[string]any{})
	require.Equal(t, http.StatusOK, st, out)
	pay := get(a, "/v1/payables")["items"].([]any)
	require.Len(t, pay, 1)
	require.Equal(t, 12000.0, pay[0].(map[string]any)["owed"])
	st, out = call(t, app, "POST", "/v1/payments", acct, map[string]any{"party_id": party["id"], "direction": "out", "amount": 12000,
		"allocations": []any{map[string]any{"purchase_id": pur["id"], "amount": 13000}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	pm := post(acct, "/v1/payments", map[string]any{"party_id": party["id"], "direction": "out", "amount": 12000, "method": "upi",
		"allocations": []any{map[string]any{"purchase_id": pur["id"], "amount": 12000}}})
	require.Equal(t, "pending", pm["status"])
	require.Equal(t, "received", get(a, "/v1/purchases/"+pur["id"].(string))["status"])
	decide(manager, pm["id"].(string), "approve")
	p2 := get(a, "/v1/purchases/"+pur["id"].(string))
	require.Equal(t, "paid", p2["status"])
	require.Equal(t, 12000.0, p2["paid"])
	require.Empty(t, get(a, "/v1/payables")["items"].([]any))
	st, _ = call(t, app, "DELETE", "/v1/payments/"+pm["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st) // takes the allocation back
	require.Equal(t, "received", get(a, "/v1/purchases/"+pur["id"].(string))["status"])
	small := post(a, "/v1/payments", map[string]any{"party_id": party["id"], "direction": "in", "amount": 50})
	require.Equal(t, "posted", small["status"])

	// ---- a role without money modules: 404 on money (TODO 1); another org's ids: 404
	for _, p := range []string{"/v1/expenses", "/v1/payments", "/v1/budgets", "/v1/worker-ledger", "/v1/payables",
		"/v1/expenses/" + e1["id"].(string), "/v1/people/" + pid} {
		st, _ = call(t, app, "GET", p, worker, nil)
		require.Equal(t, http.StatusNotFound, st, p)
	}
	for _, p := range []string{"/v1/people/" + pid, "/v1/expenses/" + e1["id"].(string), "/v1/payments/" + small["id"].(string),
		"/v1/budgets/" + bud["id"].(string), "/v1/worker-ledger/" + rep["id"].(string)} {
		st, _ = call(t, app, "GET", p, b, nil)
		require.Equal(t, http.StatusNotFound, st, p)
	}
	st, _ = call(t, app, "POST", "/v1/worker-ledger/"+adv["id"].(string)+"/reverse", b, map[string]any{})
	require.Equal(t, http.StatusNotFound, st)
	st, out = call(t, app, "POST", "/v1/worker-ledger", b, map[string]any{"person_id": pid, "kind": "advance", "amount": 10})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "POST", "/v1/attendance", b, map[string]any{"person_id": pid, "status": "present"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	_, out = call(t, app, "GET", "/v1/attendance", b, nil)
	require.Empty(t, out["items"].([]any))

	// ---- the field worker sees only attendance they marked; their linked worker record is in their export
	require.Len(t, get(worker, "/v1/attendance")["items"].([]any), 2)
	cur = get(a, "/v1/people/"+pid)
	st, out = call(t, app, "PATCH", "/v1/people/"+pid, a, map[string]any{"user_id": workerID, "version": cur["version"]})
	require.Equal(t, http.StatusOK, st, out)
	exp := get(worker, "/v1/me/export")
	require.Len(t, exp["worker_record"].([]any), 1)
	require.Len(t, exp["worker_ledger"].([]any), 7)
	require.Len(t, exp["attendance"].([]any), 2)
}
