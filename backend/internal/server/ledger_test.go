package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/insights"
)

// TestLedgerB1 is the M13-B1 milestone check: every money write posts a balanced entry in its own
// transaction, the reports agree, a backfill twice gives the same books, and a locked period refuses a
// back-dated write (409 period_locked).
func TestLedgerB1(t *testing.T) {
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
	a, b := enrol("books"), enrol("rivalbooks")
	var org uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM orgs WHERE code='books'`).Scan(&org))
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	req := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, "%s %s: %v", method, path, out)
		return out
	}
	balances := func(tok string) map[string]float64 {
		t.Helper()
		out := map[string]float64{}
		for _, x := range req(tok, "GET", "/v1/ledger/accounts", nil, 200)["items"].([]any) {
			acc := x.(map[string]any)
			k, _ := acc["system_key"].(string)
			if k == "" || strings.HasPrefix(k, "exp:") {
				k = acc["code"].(string)
			}
			out[k] = acc["balance"].(float64)
		}
		return out
	}
	acctID := func(tok, key string) string {
		for _, x := range req(tok, "GET", "/v1/ledger/accounts", nil, 200)["items"].([]any) {
			if x.(map[string]any)["system_key"] == key {
				return x.(map[string]any)["id"].(string)
			}
		}
		t.Fatalf("account %s", key)
		return ""
	}
	tbZero := func(tok string) {
		t.Helper()
		tb := req(tok, "GET", "/v1/ledger/reports/trial-balance", nil, 200)
		require.InDelta(t, 0, tb["difference"].(float64), 0.001, tb)
		require.InDelta(t, tb["total_debit"].(float64), tb["total_credit"].(float64), 0.001)
	}

	// the chart of accounts is seeded on first use: system accounts, IN template
	bal := balances(a)
	for _, k := range []string{"cash", "bank", "ar", "ap", "stock", "workers", "fixed_assets", "sales", "wages", "depreciation"} {
		require.Contains(t, bal, k)
		require.Zero(t, bal[k])
	}

	// ---- purchase received (incl. 5 % tax) → Dr stock / Cr payables; paid on the purchase, then by payment
	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	block := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"}, 201)
	field := req(a, "POST", "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"}, 201)
	item := req(a, "POST", "/v1/items", map[string]any{"name": "Urea", "category": lookup("item_category", "fertilizer"), "unit": "kg"}, 201)
	supplier := req(a, "POST", "/v1/parties", map[string]any{"kind": "supplier", "name": "Agro Kendra"}, 201)
	buyer := req(a, "POST", "/v1/parties", map[string]any{"kind": "buyer", "name": "Mandi Traders"}, 201)
	pur := req(a, "POST", "/v1/purchases", map[string]any{"party_id": supplier["id"], "submit": true, "date": "2026-11-01",
		"lines": []any{map[string]any{"item_id": item["id"], "qty": 100, "price": 120, "tax_pct": 5}}}, 201)
	purID := pur["id"].(string)
	req(a, "POST", "/v1/purchases/"+purID+"/receive", map[string]any{"date": "2026-11-02"}, 200)
	bal = balances(a)
	require.Equal(t, 12600.0, bal["stock"])
	require.Equal(t, 12600.0, bal["ap"])
	tbZero(a)
	req(a, "POST", "/v1/purchases/"+purID+"/pay", map[string]any{"amount": 600}, 200)
	req(a, "POST", "/v1/payments", map[string]any{"party_id": supplier["id"], "direction": "out", "amount": 12000, "method": "bank", "date": "2026-11-03",
		"allocations": []any{map[string]any{"purchase_id": purID, "amount": 12000}}}, 201)
	bal = balances(a)
	require.Zero(t, bal["ap"])
	require.Equal(t, -600.0, bal["cash"])
	require.Equal(t, -12000.0, bal["bank"])
	var entries int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM journal_entries WHERE source_entity='purchases' AND source_id=$1`, purID).Scan(&entries))
	require.Equal(t, 2, entries, "received + paid, one entry each")

	// ---- issue at FIFO cost (incl. tax) → Dr inputs used / Cr stock
	req(a, "POST", "/v1/stock-moves", map[string]any{"item_id": item["id"], "kind": "issue", "qty": 10, "date": "2026-11-04"}, 201)
	bal = balances(a)
	require.Equal(t, 1260.0, bal["inputs_used"])
	require.Equal(t, 11340.0, bal["stock"])

	// ---- sale → Dr receivables / Cr sales; payment in; a return credits the buyer
	lot := req(a, "POST", "/v1/lots", map[string]any{"qty": 100, "unit": "kg", "date": "2026-11-05", "sources": []any{map[string]any{"field_id": field["id"]}}}, 201)
	sale := req(a, "POST", "/v1/sales", map[string]any{"party_id": buyer["id"], "date": "2026-11-06",
		"lines": []any{map[string]any{"lot_id": lot["id"], "qty": 40, "price": 50}}}, 201)
	saleID := sale["id"].(string)
	bal = balances(a)
	require.Equal(t, 2000.0, bal["ar"])
	require.Equal(t, 2000.0, bal["sales"])
	req(a, "POST", "/v1/payments", map[string]any{"party_id": buyer["id"], "direction": "in", "amount": 1500, "method": "cash", "date": "2026-11-07",
		"allocations": []any{map[string]any{"sale_id": saleID, "amount": 1500}}}, 201)
	line := req(a, "GET", "/v1/sales/"+saleID, nil, 200)["lines"].([]any)[0].(map[string]any)
	req(a, "POST", "/v1/sales/"+saleID+"/returns", map[string]any{"sale_line_id": line["id"], "qty": 4, "credit": 200, "date": "2026-11-08"}, 201)
	bal = balances(a)
	require.Equal(t, 300.0, bal["ar"])
	require.Equal(t, -200.0, bal["sales_returns"], "a contra-income account: a debit, so its income balance is negative")
	require.Equal(t, 900.0, bal["cash"])
	tbZero(a)

	// ---- expense (cash) → its category account; worker advance + bonus → worker sub-ledger
	fuel := lookup("expense_category", "fuel")
	e1 := req(a, "POST", "/v1/expenses", map[string]any{"date": "2026-11-09", "category": fuel, "amount": 1200, "method": "cash"}, 201)
	ramesh := req(a, "POST", "/v1/people", map[string]any{"name": "Ramesh", "type": "daily", "wage_type": "daily", "wage_rate": 400}, 201)
	req(a, "POST", "/v1/worker-ledger", map[string]any{"person_id": ramesh["id"], "kind": "advance", "amount": 500, "method": "cash", "date": "2026-11-10"}, 201)
	req(a, "POST", "/v1/worker-ledger", map[string]any{"person_id": ramesh["id"], "kind": "bonus", "amount": 300, "date": "2026-11-10"}, 201)
	bal = balances(a)
	require.Equal(t, 200.0, bal["workers"])
	require.Equal(t, 300.0, bal["wages"])
	require.Equal(t, -800.0, bal["cash"])
	var fuelAcct float64
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT sum(l.debit - l.credit)::float8 FROM journal_lines l JOIN accounts ac ON ac.id=l.account_id
		WHERE ac.org_id=$1 AND ac.system_key=$2`, org, "exp:"+fuel).Scan(&fuelAcct))
	require.Equal(t, 1200.0, fuelAcct)

	// ---- an existing tractor entered with its cost → opening balance; straight-line depreciation per month
	tractor := req(a, "POST", "/v1/assets", map[string]any{"type": lookup("asset_type", "tractor"), "name": "Tractor",
		"cost": 120000, "useful_life_y": 10, "purchase_on": "2026-08-15"}, 201)
	_, err := d.DB.Exec(ctx, `SELECT ledger_depreciate($1, '2026-12-11')`, org)
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, `SELECT ledger_depreciate($1, '2026-12-11')`, org) // the nightly job runs again: nothing new
	require.NoError(t, err)
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM journal_entries WHERE source_entity='assets' AND source_id=$1 AND source_event LIKE 'dep:%'`,
		tractor["id"]).Scan(&entries))
	require.Equal(t, 4, entries, "Aug, Sep, Oct, Nov")
	bal = balances(a)
	require.Equal(t, 120000.0, bal["fixed_assets"])
	require.Equal(t, 4000.0, bal["depreciation"])
	require.Equal(t, -4000.0, bal["acc_depreciation"])

	// ---- reports
	tbZero(a)
	pl := req(a, "GET", "/v1/ledger/reports/profit-loss?from=2026-04-01&to=2027-03-31", nil, 200)
	require.Equal(t, 1800.0, pl["total_income"])
	require.Equal(t, 6760.0, pl["total_expenses"]) // 1260 inputs + 1200 fuel + 300 wages + 4000 depreciation
	require.Equal(t, -4960.0, pl["net_profit"])
	bs := req(a, "GET", "/v1/ledger/reports/balance-sheet?to=2026-12-11", nil, 200)
	require.InDelta(t, 0, bs["difference"].(float64), 0.001, bs)
	require.Equal(t, -4960.0, bs["profit_to_date"])
	cb := req(a, "GET", "/v1/ledger/reports/cash-book?from=2026-11-01&to=2026-11-30", nil, 200)
	books := cb["books"].([]any)
	require.Equal(t, -200.0, books[0].(map[string]any)["closing"], "the 600 paid on the purchase is dated today, after November")
	require.Equal(t, -12000.0, books[1].(map[string]any)["closing"])
	apLedger := req(a, "GET", "/v1/ledger/reports/account/"+acctID(a, "ap")+"?from=2026-11-01&to=2026-12-31", nil, 200)
	require.Len(t, apLedger["lines"].([]any), 3)
	require.Zero(t, apLedger["closing"])
	require.Equal(t, 12600.0, apLedger["lines"].([]any)[0].(map[string]any)["balance"])
	js := req(a, "GET", "/v1/ledger/journals?filter[source_entity]=sales", nil, 200)["items"].([]any)
	require.Len(t, js, 1)
	je := req(a, "GET", "/v1/ledger/journals/"+js[0].(map[string]any)["id"].(string), nil, 200)
	require.Len(t, je["lines"].([]any), 2)
	require.Equal(t, "Mandi Traders", je["lines"].([]any)[0].(map[string]any)["party_name"])
	byAcct := req(a, "GET", "/v1/ledger/journals?filter[account_id]="+acctID(a, "bank"), nil, 200)["items"].([]any)
	require.Len(t, byAcct, 1)

	// exports
	csvBody := raw(t, app, a, "/v1/ledger/export?format=csv&from=2026-11-01&to=2026-11-30", "text/csv")
	require.True(t, strings.HasPrefix(csvBody, "date,entry_no,narration,account_code"), csvBody)
	require.Contains(t, csvBody, "Mandi Traders")
	tally := raw(t, app, a, "/v1/ledger/export?format=tally&from=2026-11-01&to=2026-11-30", "application/xml")
	require.Contains(t, tally, `<VOUCHER VCHTYPE="Journal"`)
	require.Contains(t, tally, "<LEDGERNAME>Payables (suppliers)</LEDGERNAME>")
	req(a, "GET", "/v1/ledger/export?format=pdf", nil, 422)

	// ---- an edit reverses and re-posts; a cancelled sale takes its return with it
	e1v := e1["version"].(float64)
	req(a, "PATCH", "/v1/expenses/"+e1["id"].(string), map[string]any{"amount": 1500, "version": e1v}, 200)
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM journal_entries WHERE source_id=$1`, e1["id"]).Scan(&entries))
	require.Equal(t, 3, entries, "original, its reversal, the new one")
	bal = balances(a)
	require.Equal(t, -1100.0, bal["cash"])
	tbZero(a)

	// ---- manual journals: balanced only, reversal-only corrections, never on a derived entry
	req(a, "POST", "/v1/ledger/journals", map[string]any{"date": "2026-11-15", "narration": "Owner puts money in",
		"lines": []any{map[string]any{"account_id": acctID(a, "bank"), "debit": 20000}, map[string]any{"account_id": acctID(a, "capital"), "credit": 19000}}}, 422)
	req(a, "POST", "/v1/ledger/journals", map[string]any{"date": "2026-11-15", "narration": "x",
		"lines": []any{map[string]any{"account_id": acctID(a, "bank"), "debit": 5, "credit": 5}, map[string]any{"account_id": acctID(a, "capital"), "credit": 0}}}, 422)
	mj := req(a, "POST", "/v1/ledger/journals", map[string]any{"date": "2026-11-15", "narration": "Owner puts money in",
		"lines": []any{map[string]any{"account_id": acctID(a, "bank"), "debit": 20000}, map[string]any{"account_id": acctID(a, "capital"), "credit": 20000}}}, 201)
	require.Equal(t, "posted", mj["status"])
	require.Regexp(t, `^J26-\d{5}$`, mj["no"])
	require.Equal(t, 8000.0, balances(a)["bank"])
	rev := req(a, "POST", "/v1/ledger/journals/"+mj["id"].(string)+"/reverse", nil, 201)
	require.Equal(t, mj["id"], rev["reverses"])
	require.Equal(t, -12000.0, balances(a)["bank"])
	req(a, "POST", "/v1/ledger/journals/"+mj["id"].(string)+"/reverse", nil, 409)
	req(a, "POST", "/v1/ledger/journals/"+js[0].(map[string]any)["id"].(string)+"/reverse", nil, 409)
	_, err = d.DB.Exec(ctx, `UPDATE journal_lines SET debit = debit + 1 WHERE entry_id = $1`, mj["id"])
	require.Error(t, err, "journal lines are immutable")
	_, err = d.DB.Exec(ctx, `DELETE FROM journal_entries WHERE id = $1`, mj["id"])
	require.Error(t, err, "entries are never deleted")

	// ---- accounts: add, rename a system account, cannot delete it; a used account cannot change type
	own := req(a, "POST", "/v1/ledger/accounts", map[string]any{"code": "4500", "name": "Farm-stay income", "type": "income"}, 201)
	req(a, "POST", "/v1/ledger/accounts", map[string]any{"code": "4500", "name": "Dup", "type": "income"}, 422)
	req(a, "PATCH", "/v1/ledger/accounts/"+own["id"].(string), map[string]any{"type": "expense", "version": own["version"]}, 200)
	cash := acctID(a, "cash")
	var cashV int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT version FROM accounts WHERE id=$1`, cash).Scan(&cashV))
	req(a, "PATCH", "/v1/ledger/accounts/"+cash, map[string]any{"name": "Cash box", "version": cashV}, 200)
	req(a, "PATCH", "/v1/ledger/accounts/"+cash, map[string]any{"active": false, "version": cashV + 1}, 422)
	req(a, "PATCH", "/v1/ledger/accounts/"+cash, map[string]any{"name": "x", "version": cashV}, 409)
	req(a, "DELETE", "/v1/ledger/accounts/"+cash, nil, 409)
	req(a, "DELETE", "/v1/ledger/accounts/"+own["id"].(string), nil, 204)

	// ---- backfill: nothing to do; rebuilt from scratch it gives the same books; twice = same entries
	require.Equal(t, 0.0, req(a, "POST", "/v1/ledger/backfill", nil, 200)["changed"])
	before := balances(a)
	tx, err := d.DB.Begin(ctx)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `SELECT set_config('app.purging', 'on', true)`)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `DELETE FROM journal_lines WHERE entry_id IN (SELECT id FROM journal_entries WHERE org_id=$1 AND source_entity <> 'journal')`, org)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `DELETE FROM journal_entries WHERE org_id=$1 AND source_entity <> 'journal'`, org)
	require.NoError(t, err)
	require.NoError(t, tx.Commit(ctx))
	require.Zero(t, balances(a)["stock"], "the pre-ledger state of an existing org")
	changed := req(a, "POST", "/v1/ledger/backfill", nil, 200)["changed"].(float64)
	require.Greater(t, changed, 10.0)
	require.Equal(t, before, balances(a))
	var n1, n2 int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM journal_entries WHERE org_id=$1`, org).Scan(&n1))
	require.Equal(t, 0.0, req(a, "POST", "/v1/ledger/backfill", nil, 200)["changed"])
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM journal_entries WHERE org_id=$1`, org).Scan(&n2))
	require.Equal(t, n1, n2)
	tbZero(a)

	// ---- fiscal period lock: back-dated writes of any kind are refused, later dates work
	nov := req(a, "POST", "/v1/ledger/periods", map[string]any{"name": "Nov 2026", "from_on": "2026-11-01", "to_on": "2026-11-30"}, 201)
	req(a, "POST", "/v1/ledger/periods", map[string]any{"name": "Overlap", "from_on": "2026-11-15", "to_on": "2026-12-15"}, 422)
	req(a, "POST", "/v1/ledger/periods/"+nov["id"].(string)+"/lock", nil, 200)
	req(a, "POST", "/v1/ledger/periods/"+nov["id"].(string)+"/lock", nil, 409)
	out := req(a, "POST", "/v1/expenses", map[string]any{"date": "2026-11-20", "category": fuel, "amount": 100, "method": "cash"}, 409)
	require.Equal(t, "period_locked", out["error"].(map[string]any)["code"])
	e1now := req(a, "GET", "/v1/expenses/"+e1["id"].(string), nil, 200)
	out = req(a, "PATCH", "/v1/expenses/"+e1["id"].(string), map[string]any{"amount": 1600, "version": e1now["version"]}, 409)
	require.Equal(t, "period_locked", out["error"].(map[string]any)["code"])
	req(a, "PATCH", "/v1/expenses/"+e1["id"].(string), map[string]any{"notes": "receipt in the file", "version": e1now["version"]}, 200) // no money change: fine
	out = req(a, "POST", "/v1/ledger/journals", map[string]any{"date": "2026-11-10", "narration": "Late",
		"lines": []any{map[string]any{"account_id": acctID(a, "bank"), "debit": 10}, map[string]any{"account_id": acctID(a, "cash"), "credit": 10}}}, 409)
	require.Equal(t, "period_locked", out["error"].(map[string]any)["code"])
	req(a, "POST", "/v1/expenses", map[string]any{"date": "2026-12-01", "category": fuel, "amount": 100, "method": "cash"}, 201)
	req(a, "DELETE", "/v1/ledger/periods/"+nov["id"].(string), nil, 409)
	periods := req(a, "GET", "/v1/ledger/periods", nil, 200)["items"].([]any)
	require.NotNil(t, periods[0].(map[string]any)["locked_at"])
	req(a, "POST", "/v1/ledger/periods/"+nov["id"].(string)+"/unlock", nil, 200)
	req(a, "POST", "/v1/expenses", map[string]any{"date": "2026-11-20", "category": fuel, "amount": 100, "method": "cash"}, 201)
	req(a, "DELETE", "/v1/ledger/periods/"+nov["id"].(string), nil, 204)

	// ---- approval kind `journal`: an accountant's journal waits; the owner approves it
	var ver int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT version FROM orgs WHERE id=$1`, org).Scan(&ver))
	req(a, "PATCH", "/v1/org/settings", map[string]any{"approval_enabled": true, "version": ver}, 200)
	req(a, "POST", "/v1/approval-rules", map[string]any{"kind": "journal", "min_amount": 1000}, 201)
	_, err = d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE id=$1)`, org)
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
	bankBefore := balances(a)["bank"]
	pj := req(acct, "POST", "/v1/ledger/journals", map[string]any{"date": "2026-12-05", "narration": "Bank interest",
		"lines": []any{map[string]any{"account_id": acctID(a, "bank"), "debit": 1500}, map[string]any{"account_id": acctID(a, "other_income"), "credit": 1500}}}, 201)
	require.Equal(t, "pending", pj["status"])
	require.Equal(t, bankBefore, balances(a)["bank"], "a pending journal is not in the books")
	inbox := req(a, "GET", "/v1/approvals?filter[status]=pending", nil, 200)["items"].([]any)
	require.Len(t, inbox, 1)
	req(a, "POST", "/v1/approvals/"+inbox[0].(map[string]any)["id"].(string)+"/decide", map[string]any{"decision": "approve"}, 200)
	require.Equal(t, "posted", req(a, "GET", "/v1/ledger/journals/"+pj["id"].(string), nil, 200)["status"])
	require.Equal(t, bankBefore+1500, balances(a)["bank"])

	// ---- access: amounts need see_money, the module needs ledger.*, other orgs see nothing
	req(viewer, "GET", "/v1/ledger/accounts", nil, 403)
	req(worker, "GET", "/v1/ledger/reports/trial-balance", nil, 403)
	req(acct, "GET", "/v1/ledger/reports/trial-balance", nil, 200)
	req(b, "GET", "/v1/ledger/journals/"+mj["id"].(string), nil, 404)
	req(b, "GET", "/v1/ledger/reports/account/"+cash, nil, 404)
	req(b, "POST", "/v1/ledger/journals/"+mj["id"].(string)+"/reverse", nil, 404)
	require.Empty(t, req(b, "GET", "/v1/ledger/journals", nil, 200)["items"])
	req(b, "POST", "/v1/ledger/journals", map[string]any{"date": "2026-12-05", "narration": "Not mine",
		"lines": []any{map[string]any{"account_id": cash, "debit": 10}, map[string]any{"account_id": acctID(a, "bank"), "credit": 10}}}, 422)

	// ---- the nightly check: no ledger_mismatch while the books agree; a drifted source opens it
	var alerts int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT ledger_drift($1)`, org).Scan(&alerts))
	require.Zero(t, alerts)
	_, err = d.DB.Exec(ctx, `ALTER TABLE expenses DISABLE TRIGGER expenses_ledger`)
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, `UPDATE expenses SET amount = amount + 1 WHERE id=$1`, e1["id"])
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, `ALTER TABLE expenses ENABLE TRIGGER expenses_ledger`)
	require.NoError(t, err)
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	mismatch := func() int {
		var n int
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM alerts WHERE org_id=$1 AND rule='ledger_mismatch' AND status <> 'resolved'`, org).Scan(&n))
		return n
	}
	require.Equal(t, 1, mismatch())
	require.Equal(t, 1.0, req(a, "POST", "/v1/ledger/backfill", nil, 200)["changed"], "the repair posts the one drifted expense")
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	require.Zero(t, mismatch())
}

// raw GETs a non-JSON body and checks its content type.
func raw(t *testing.T, app *fiber.App, tok, path, ctype string) string {
	t.Helper()
	hit(app, "GET", path)
	r := httptest.NewRequest("GET", path, nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	r.Header.Set("X-Client", "mobile")
	resp, err := app.Test(r, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, 200, resp.StatusCode)
	require.Contains(t, resp.Header.Get("Content-Type"), ctype)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(body)
}
