package server

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/insights"
)

// TestLoansB2 is the M13-B2 milestone check: 1,00,000 at 12 % EMI over 12 months gives a schedule whose sums
// match; the disbursement and repayments are payments allocated to the loan; a part payment pays interest
// first; a prepayment re-schedules (fewer months, same EMI); interest posts to expense and principal to the
// loan's liability account; overdue installments raise an alert; finance records remind before their due date.
func TestLoansB2(t *testing.T) {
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
	a, b := enrol("loans"), enrol("rivalloans")
	var org uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM orgs WHERE code='loans'`).Scan(&org))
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
	tbZero := func() {
		t.Helper()
		tb := req(a, "GET", "/v1/ledger/reports/trial-balance", nil, 200)
		require.InDelta(t, 0, tb["difference"].(float64), 0.001, tb)
	}
	sums := func(loan map[string]any) (p, i, pp, pi float64, n int) {
		for _, x := range loan["installments"].([]any) {
			it := x.(map[string]any)
			p += it["principal"].(float64)
			i += it["interest"].(float64)
			pp += it["paid_principal"].(float64)
			pi += it["paid_interest"].(float64)
			n++
		}
		return
	}

	// ---- preview and create: the schedule sums match the principal, interest as the annuity gives
	terms := map[string]any{"principal": 100000, "rate_pct": 12, "method": "emi", "tenure_months": 12, "start_on": "2026-01-15"}
	pv := req(a, "POST", "/v1/loans/preview", terms, 200)
	require.InDelta(t, 6618.55, pv["total_interest"].(float64), 0.05)
	require.Len(t, pv["installments"].([]any), 12)
	req(a, "POST", "/v1/loans/preview", map[string]any{"principal": 1000, "rate_pct": 12, "method": "emi", "tenure_months": 3,
		"moratorium_months": 3, "start_on": "2026-01-15"}, 422)

	lender := req(a, "POST", "/v1/parties", map[string]any{"kind": "lender", "name": "District Co-op Bank"}, 201)
	other := req(a, "POST", "/v1/parties", map[string]any{"kind": "supplier", "name": "Agro Kendra"}, 201)
	body := map[string]any{"lender_id": lender["id"], "kind": "term", "purpose": "Drip system"}
	for k, v := range terms {
		body[k] = v
	}
	req(a, "POST", "/v1/loans", map[string]any{"lender_id": lender["id"], "principal": 100000, "rate_pct": 12, "method": "emi",
		"tenure_months": 12, "moratorium_months": 12, "start_on": "2026-01-15"}, 422)
	loan := req(a, "POST", "/v1/loans", body, 201)
	id := loan["id"].(string)
	p, i, _, _, n := sums(loan)
	require.Equal(t, 12, n)
	require.InDelta(t, 100000, p, 0.001)
	require.InDelta(t, pv["total_interest"].(float64), i, 0.001)
	require.Equal(t, "overdue", loan["installments"].([]any)[0].(map[string]any)["status"], "first EMI fell due 2026-02-15")
	require.Equal(t, 0.0, loan["disbursed"])
	require.Equal(t, 100000.0, loan["outstanding"])

	// ---- disbursement: payment in from the lender → Dr bank / Cr the loan's own liability account
	req(a, "POST", "/v1/payments", map[string]any{"party_id": lender["id"], "direction": "in", "amount": 100001, "method": "bank", "date": "2026-01-15",
		"allocations": []any{map[string]any{"loan_id": id, "amount": 100001}}}, 422)
	req(a, "POST", "/v1/payments", map[string]any{"party_id": other["id"], "direction": "in", "amount": 100, "method": "bank", "date": "2026-01-15",
		"allocations": []any{map[string]any{"loan_id": id, "amount": 100}}}, 422)
	req(a, "POST", "/v1/payments", map[string]any{"party_id": lender["id"], "direction": "in", "amount": 100000, "method": "bank", "date": "2026-01-15",
		"allocations": []any{map[string]any{"loan_id": id, "amount": 100000}}}, 201)
	bal := balances()
	require.Equal(t, 100000.0, bal["bank"])
	require.Equal(t, 100000.0, bal["loan:"+id])
	require.Zero(t, bal["ap"], "a disbursement is not owed to a supplier")
	tbZero()

	// ---- part payment after the first due date: interest first (to expense), then principal (off the loan)
	part := req(a, "POST", "/v1/payments", map[string]any{"party_id": lender["id"], "direction": "out", "amount": 5000, "method": "bank", "date": "2026-02-20",
		"allocations": []any{map[string]any{"loan_id": id, "amount": 5000}}}, 201)
	al := part["allocations"].([]any)[0].(map[string]any)
	require.Equal(t, 1000.0, al["interest"])
	require.Equal(t, 4000.0, al["principal"])
	bal = balances()
	require.Equal(t, 1000.0, bal["interest"])
	require.Equal(t, 96000.0, bal["loan:"+id])
	loan = req(a, "GET", "/v1/loans/"+id, nil, 200)
	require.Equal(t, "overdue", loan["installments"].([]any)[0].(map[string]any)["status"], "part paid and past due")
	require.Equal(t, 96000.0, loan["outstanding"])

	// ---- prepayment: clears installment 1 and takes 30,000 off the principal; same EMI, fewer months
	pre := req(a, "POST", "/v1/payments", map[string]any{"party_id": lender["id"], "direction": "out", "amount": 33884.88, "method": "bank", "date": "2026-03-01",
		"allocations": []any{map[string]any{"loan_id": id, "amount": 33884.88, "prepay": true}}}, 201)
	al = pre["allocations"].([]any)[0].(map[string]any)
	require.Equal(t, 33884.88, al["principal"])
	require.Zero(t, al["interest"])
	loan = req(a, "GET", "/v1/loans/"+id, nil, 200)
	p, _, pp, _, n := sums(loan)
	require.InDelta(t, 100000, p, 0.001)
	require.InDelta(t, 37884.88, pp, 0.001)
	require.Less(t, n, 13, "12 months + the prepayment line, shortened")
	insts := loan["installments"].([]any)
	require.Equal(t, "paid", insts[0].(map[string]any)["status"])
	require.Equal(t, true, insts[1].(map[string]any)["prepayment"])
	next := insts[2].(map[string]any)
	require.InDelta(t, 8884.88, next["principal"].(float64)+next["interest"].(float64), 0.006, "same EMI")
	require.Equal(t, "2026-03-15", next["due_on"])
	require.InDelta(t, 62115.12, loan["outstanding"].(float64), 0.001)
	bal = balances()
	require.InDelta(t, 62115.12, bal["loan:"+id], 0.001)
	require.Equal(t, 1000.0, bal["interest"])
	tbZero()

	// reschedule "emi" instead: edit the payment → same months, smaller installments
	pre = req(a, "PATCH", "/v1/payments/"+pre["id"].(string), map[string]any{"version": pre["version"],
		"allocations": []any{map[string]any{"loan_id": id, "amount": 33884.88, "prepay": true, "reschedule": "emi"}}}, 200)
	loan = req(a, "GET", "/v1/loans/"+id, nil, 200)
	_, _, _, _, n = sums(loan)
	require.Equal(t, 13, n)
	next = loan["installments"].([]any)[2].(map[string]any)
	require.Less(t, next["principal"].(float64)+next["interest"].(float64), 8884.0)

	// more than the loan can take, or to someone else's loan → 422; a loan with payments cannot be deleted
	req(a, "POST", "/v1/payments", map[string]any{"party_id": lender["id"], "direction": "out", "amount": 200000, "method": "bank", "date": "2026-03-02",
		"allocations": []any{map[string]any{"loan_id": id, "amount": 200000}}}, 422)
	req(a, "DELETE", "/v1/loans/"+id, nil, 409)

	// deleting the prepayment re-builds the schedule and takes it out of the books
	req(a, "DELETE", "/v1/payments/"+pre["id"].(string), nil, 204)
	loan = req(a, "GET", "/v1/loans/"+id, nil, 200)
	require.Equal(t, 96000.0, loan["outstanding"])
	_, _, _, _, n = sums(loan)
	require.Equal(t, 12, n)
	require.Equal(t, 96000.0, balances()["loan:"+id])

	// editing the terms re-builds too (the part payment is replayed on the new schedule)
	loan = req(a, "PATCH", "/v1/loans/"+id, map[string]any{"rate_pct": 10, "version": loan["version"]}, 200)
	require.InDelta(t, 833.33, loan["installments"].([]any)[0].(map[string]any)["paid_interest"].(float64), 0.001)
	require.InDelta(t, 833.33, balances()["interest"], 0.001)
	tbZero()

	// ---- overdue alert (the next installments fell due long ago)
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	var rule string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT rule FROM alerts WHERE org_id=$1 AND entity_id=$2 AND status='open'`, org, id).Scan(&rule))
	require.Equal(t, "loan_overdue", rule)

	// ---- finance records: insurance with a due date next week → reminder; validation; claims link an incident
	var today string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT (org_today($1) + 5)::text`, org).Scan(&today))
	insurer := req(a, "POST", "/v1/parties", map[string]any{"kind": "insurer", "name": "Crop Insurance Co"}, 201)
	fr := req(a, "POST", "/v1/finance-records", map[string]any{"kind": "insurance", "title": "PMFBY kharif cover", "provider_id": insurer["id"],
		"ref_no": "POL-1", "amount": 250000, "premium": 5000, "start_on": "2026-06-01", "end_on": "2026-11-30", "due_on": today, "status": "active"}, 201)
	req(a, "POST", "/v1/finance-records", map[string]any{"kind": "insurance", "title": "x", "start_on": "2026-06-01", "end_on": "2026-05-01"}, 422)
	req(a, "POST", "/v1/finance-records", map[string]any{"kind": "lottery", "title": "x"}, 422)
	req(a, "PATCH", "/v1/finance-records/"+fr["id"].(string), map[string]any{"start_on": "2026-12-30", "version": fr["version"]}, 422)
	sub := req(a, "POST", "/v1/finance-records", map[string]any{"kind": "subsidy", "title": "Drip subsidy", "amount": 40000, "status": "applied"}, 201)
	req(b, "DELETE", "/v1/finance-records/"+sub["id"].(string), nil, 404)
	req(a, "DELETE", "/v1/finance-records/"+sub["id"].(string), nil, 204)
	req(a, "GET", "/v1/finance-records/"+sub["id"].(string), nil, 404)
	list := req(a, "GET", "/v1/finance-records?filter[kind]=insurance&q=PMFBY", nil, 200)["items"].([]any)
	require.Len(t, list, 1)
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	var n2 int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM alerts WHERE org_id=$1 AND entity_id=$2 AND status='open' AND rule IN ('finance_due','finance_overdue')`,
		org, fr["id"]).Scan(&n2))
	require.Equal(t, 2, n2, "due next week + ended (still active)")
	fr = req(a, "PATCH", "/v1/finance-records/"+fr["id"].(string), map[string]any{"status": "closed", "version": fr["version"]}, 200)
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM alerts WHERE org_id=$1 AND entity_id=$2 AND status='open'`, org, fr["id"]).Scan(&n2))
	require.Zero(t, n2)

	// ---- access: other orgs see nothing; amounts need see_money; the module needs loans.* / finance_records.*
	req(b, "GET", "/v1/loans/"+id, nil, 404)
	req(b, "PATCH", "/v1/loans/"+id, map[string]any{"rate_pct": 1, "version": loan["version"]}, 404)
	req(b, "GET", "/v1/finance-records/"+fr["id"].(string), nil, 404)
	require.Empty(t, req(b, "GET", "/v1/loans", nil, 200)["items"])
	req(b, "POST", "/v1/payments", map[string]any{"party_id": lender["id"], "direction": "out", "amount": 10, "date": "2026-03-02",
		"allocations": []any{map[string]any{"loan_id": id, "amount": 10}}}, 422)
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
	acct := member("Sunita", "sunita", "Accountant")
	viewer := member("Vik", "vik", "Viewer")
	worker := member("Ravi", "ravi", "Field worker")
	require.Len(t, req(acct, "GET", "/v1/loans", nil, 200)["items"], 1)
	vl := req(viewer, "GET", "/v1/loans/"+id, nil, 200)
	require.NotContains(t, vl, "principal")
	require.NotContains(t, vl, "installments")
	req(viewer, "POST", "/v1/loans", body, 403)
	req(worker, "GET", "/v1/loans", nil, 404) // no .view: the module does not exist for them
	req(worker, "GET", "/v1/finance-records", nil, 404)

	// the export carries what this member recorded
	exp := req(a, "GET", "/v1/me/export", nil, 200)
	require.NotEmpty(t, exp["loans_recorded"])
	require.NotEmpty(t, exp["finance_records_recorded"])
	checkLedger(t, d.DB)
}
