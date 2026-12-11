package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/market"
)

// TestEnergyMarketB6 is the M13-B6 milestone check: 12 monthly electricity bills (300 units, ₹2400 energy charge,
// 100 kWh exported for ₹300) and a solar plant generating 500 kWh/month (100 exported) costing ₹3,00,000 with a
// ₹90,000 subsidy and 25 years of life → tariff 8, export rate 3, savings 3500/month, payback 60 months, ROI 400 %
// (hand calc). Bills: metered units from readings, the 5 % mismatch flag, the ledger posting, payment allocation,
// no provider = paid. Market prices: manual row, CSV import (good and bad rows), sale hint converted to kg, a
// weather-damage estimate switching to the modal price, the Agmarknet job against a fake API (shared rows).
// Also see_money, tenancy and permissions.
func TestEnergyMarketB6(t *testing.T) {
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
	a, b := enrol("sunfarm"), enrol("rivalsun")
	var org uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM orgs WHERE code='sunfarm'`).Scan(&org))
	_, err := d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE id=$1)`, org)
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
	worker := member("Wen", "wen", "Field worker")

	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Sun"}, 201)
	plant := req(a, "POST", "/v1/assets", map[string]any{"type": lookup("asset_type", "tractor"), "name": "Rooftop solar 10 kW",
		"cost": 300000, "useful_life_y": 25, "farm_id": farm["id"]}, 201)
	solar := req(a, "POST", "/v1/meters", map[string]any{"kind": "solar", "name": "Solar gen", "unit": "kwh", "target_type": "asset", "target_id": plant["id"]}, 201)
	export := req(a, "POST", "/v1/meters", map[string]any{"kind": "grid_export", "name": "Export", "unit": "kwh", "target_type": "asset", "target_id": plant["id"]}, 201)
	require.Equal(t, true, export["cumulative"])
	grid := req(a, "POST", "/v1/meters", map[string]any{"kind": "electricity", "name": "Grid meter", "unit": "kwh"}, 201)

	// readings at midnight India time on the 1st of each month, 12 months back to this month
	ist := time.FixedZone("IST", 5*3600+1800)
	now := time.Now().In(ist)
	month0 := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, ist)
	for i := 12; i >= 0; i-- {
		ts := month0.AddDate(0, -i, 0)
		k := float64(12 - i)
		_, err := d.DB.Exec(ctx, `INSERT INTO readings(org_id, meter_id, ts, value) VALUES ($1,$2,$5,$6), ($1,$3,$5,$7), ($1,$4,$5,$8)`,
			org, solar["id"], export["id"], grid["id"], ts, 500*k, 100*k, 300*k)
		require.NoError(t, err)
	}

	// ---- not a solar plant yet: no subsidy, no bills → reasons, not zeros
	sol := req(a, "GET", "/v1/insights/solar/"+plant["id"].(string), nil, 200)
	require.Equal(t, true, sol["applicable"])
	require.Contains(t, sol["missing"], "tariff")
	require.Nil(t, sol["payback_months"])

	// ---- 12 bills from the power company
	board := req(a, "POST", "/v1/parties", map[string]any{"kind": "supplier", "name": "MSEDCL"}, 201)
	out := req(a, "POST", "/v1/utility-bills", map[string]any{"meter_id": solar["id"], "period_from": "2026-01-01", "period_to": "2026-01-31", "total": 1}, 422)
	require.Equal(t, "invalid", field(out, "meter_id"), "only electricity meters take bills")
	out = req(a, "POST", "/v1/utility-bills", map[string]any{"meter_id": grid["id"], "period_from": "2026-02-01", "period_to": "2026-01-31", "total": 1}, 422)
	require.Equal(t, "before_start", field(out, "period_to"))
	var bills []map[string]any
	for i := 11; i >= 0; i-- {
		from := month0.AddDate(0, -i, 0)
		to := from.AddDate(0, 1, -1)
		bills = append(bills, req(a, "POST", "/v1/utility-bills", map[string]any{"meter_id": grid["id"], "provider_id": board["id"],
			"consumer_no": "170012345678", "period_from": from.Format("2006-01-02"), "period_to": to.Format("2006-01-02"),
			"units_billed": 300, "fixed": 100, "energy": 2400, "tax": 60, "export_kwh": 100, "export_credit": 300, "total": 2260,
			"due_on": to.AddDate(0, 0, 15).Format("2006-01-02")}, 201))
	}
	bill := bills[0]
	require.Equal(t, 300.0, bill["units_metered"])
	require.Equal(t, false, bill["mismatch"])
	require.Equal(t, 8.0, bill["tariff"])
	require.Equal(t, 3.0, bill["export_rate"])
	require.Equal(t, "unpaid", bill["status"])
	require.Equal(t, "Grid meter", bill["meter_name"])
	out = req(a, "POST", "/v1/utility-bills", map[string]any{"meter_id": grid["id"], "period_from": bill["period_from"], "period_to": bill["period_to"], "total": 5}, 409)
	require.Equal(t, "already_exists", code(out))
	bill = req(a, "PATCH", "/v1/utility-bills/"+bill["id"].(string), map[string]any{"units_billed": 330, "version": bill["version"]}, 200)
	require.Equal(t, true, bill["mismatch"], "330 billed vs 300 metered = 10 %")
	require.Equal(t, 10.0, bill["mismatch_pct"])
	bill = req(a, "PATCH", "/v1/utility-bills/"+bill["id"].(string), map[string]any{"units_billed": 300, "version": bill["version"]}, 200)
	require.Equal(t, false, bill["mismatch"])
	require.Len(t, req(a, "GET", "/v1/utility-bills?status=unpaid", nil, 200)["items"].([]any), 12)

	// ledger: Dr Electricity / Cr payables of the board; trial balance at zero difference
	require.Equal(t, "27120.00", one(`SELECT sum(l.debit)::numeric(12,2)::text FROM journal_lines l JOIN accounts ac ON ac.id=l.account_id
		JOIN journal_entries e ON e.id=l.entry_id WHERE l.org_id=$1 AND ac.system_key=$2 AND e.reversed_by IS NULL AND e.reverses IS NULL`,
		org, "exp:"+lookup("expense_category", "electricity")))
	checkLedger(t, d.DB)

	// paying a bill: allocation raises paid; paid in full → paid; it then cannot be deleted
	billID := bill["id"].(string)
	out = req(a, "POST", "/v1/payments", map[string]any{"party_id": board["id"], "direction": "out", "amount": 3000, "method": "upi",
		"allocations": []any{map[string]any{"bill_id": billID, "amount": 3000}}}, 422)
	require.Equal(t, "over_open_amount", field(out, "allocations.0"))
	out = req(a, "POST", "/v1/payments", map[string]any{"party_id": board["id"], "direction": "in", "amount": 10,
		"allocations": []any{map[string]any{"bill_id": billID, "amount": 10}}}, 422)
	require.Equal(t, "invalid", field(out, "allocations.0"))
	pay := req(a, "POST", "/v1/payments", map[string]any{"party_id": board["id"], "direction": "out", "amount": 2260, "method": "upi",
		"allocations": []any{map[string]any{"bill_id": billID, "amount": 2260}}}, 201)
	bill = req(a, "GET", "/v1/utility-bills/"+billID, nil, 200)
	require.Equal(t, "paid", bill["status"])
	require.Equal(t, 2260.0, bill["paid"])
	out = req(a, "DELETE", "/v1/utility-bills/"+billID, nil, 409)
	require.Equal(t, "has_payments", code(out))
	req(a, "DELETE", "/v1/payments/"+pay["id"].(string), nil, 204)
	require.Equal(t, "unpaid", req(a, "GET", "/v1/utility-bills/"+billID, nil, 200)["status"])
	checkLedger(t, d.DB)

	// no provider: paid in cash at once
	other := req(a, "POST", "/v1/meters", map[string]any{"kind": "electricity", "name": "Pump house", "unit": "kwh"}, 201)
	cash := req(a, "POST", "/v1/utility-bills", map[string]any{"meter_id": other["id"], "period_from": "2026-01-01", "period_to": "2026-01-31",
		"units_billed": 50, "total": 450}, 201)
	require.Equal(t, "paid", cash["status"])
	require.Nil(t, cash["units_metered"], "no readings")
	require.Nil(t, cash["mismatch"])
	req(a, "DELETE", "/v1/utility-bills/"+cash["id"].(string), nil, 204)
	checkLedger(t, d.DB)

	// ---- solar economics: the hand calc
	_, err = d.DB.Exec(ctx, `INSERT INTO finance_records(org_id, kind, title, amount, asset_id, status) VALUES ($1,'subsidy','PM-KUSUM',90000,$2,'received'),
		($1,'subsidy','Rejected one',50000,$2,'rejected')`, org, plant["id"])
	require.NoError(t, err)
	sol = req(a, "GET", "/v1/insights/solar/"+plant["id"].(string), nil, 200)
	require.Equal(t, 8.0, sol["tariff"])
	require.Equal(t, 3.0, sol["export_rate"])
	require.Equal(t, 90000.0, sol["subsidy"])
	require.Equal(t, 210000.0, sol["net_cost"])
	require.Len(t, sol["months"].([]any), 12)
	require.Equal(t, 3500.0, sol["monthly_savings"], "400 × 8 + 100 × 3")
	require.Equal(t, 42000.0, sol["savings_to_date"])
	require.Equal(t, 60.0, sol["payback_months"])
	require.Equal(t, 400.0, sol["roi_pct"])
	require.Equal(t, 6000.0, sol["lifetime_kwh"])
	require.Equal(t, 150000.0, sol["projected_lifetime_kwh"])
	require.Empty(t, sol["missing"])
	vs := req(viewer, "GET", "/v1/insights/solar/"+plant["id"].(string), nil, 200)
	require.Nil(t, vs["payback_months"], "money hidden without see_money")
	require.Equal(t, 6000.0, vs["lifetime_kwh"])
	tractor := req(a, "POST", "/v1/assets", map[string]any{"type": lookup("asset_type", "tractor"), "name": "Tractor", "farm_id": farm["id"]}, 201)
	require.Equal(t, false, req(a, "GET", "/v1/insights/solar/"+tractor["id"].(string), nil, 200)["applicable"])
	req(b, "GET", "/v1/insights/solar/"+plant["id"].(string), nil, 404)

	// bills: see_money, tenancy, permissions
	vb := req(viewer, "GET", "/v1/utility-bills/"+billID, nil, 200)
	require.Nil(t, vb["total"])
	require.Equal(t, 300.0, vb["units_metered"])
	req(viewer, "POST", "/v1/utility-bills", map[string]any{"meter_id": grid["id"], "period_from": "2025-01-01", "period_to": "2025-01-31", "total": 1}, 403)
	req(worker, "GET", "/v1/utility-bills", nil, 404) // no energy.view: the module does not exist for them
	req(b, "GET", "/v1/utility-bills/"+billID, nil, 404)
	require.Empty(t, req(b, "GET", "/v1/utility-bills", nil, 200)["items"])

	// ---- market prices
	tomato := one(`SELECT id::text FROM catalog_items WHERE kind='crop' AND name='Tomato' AND origin_org_id IS NULL`)
	today := now.Format("2006-01-02")
	daysAgo := func(n int) string { return now.AddDate(0, 0, -n).Format("2006-01-02") }
	out = req(a, "POST", "/v1/market-prices", map[string]any{"crop_id": tomato, "market": "Pune", "date": today, "modal": 2500, "min": 2600}, 422)
	require.Equal(t, "invalid", field(out, "min"))
	pid := uuid.NewString()
	price := req(a, "POST", "/v1/market-prices", map[string]any{"id": pid, "crop_id": tomato, "market": "Pune", "date": daysAgo(2),
		"min": 2000, "max": 3000, "modal": 2500}, 201)
	require.Equal(t, "quintal", price["unit"])
	require.Equal(t, "manual", price["source"])
	require.Equal(t, "Tomato", price["crop_name"])
	req(a, "POST", "/v1/market-prices", map[string]any{"id": pid, "crop_id": tomato, "market": "Pune", "date": daysAgo(2), "modal": 2500}, 201) // retry
	out = req(a, "POST", "/v1/market-prices", map[string]any{"crop_id": tomato, "market": "pune", "date": daysAgo(2), "modal": 2400}, 409)
	require.Equal(t, "already_exists", code(out))
	hint := req(a, "GET", "/v1/market-prices/hint?crop_id="+tomato+"&unit=kg", nil, 200)["hint"].(map[string]any)
	require.Equal(t, 25.0, hint["per_unit"], "2500 a quintal = 25 a kg")
	require.Equal(t, "Pune", hint["market"])
	require.Nil(t, req(a, "GET", "/v1/market-prices/hint?crop_id="+tomato+"&date="+daysAgo(10), nil, 200)["hint"], "older than 7 days")

	imp := req(a, "POST", "/v1/market-prices/import", map[string]any{"csv": "Crop,Market,Date,Modal,Min,Max,Unit\n" +
		"tomato,Nashik," + now.AddDate(0, 0, -1).Format("02/01/2006") + ",2800,2500,3100,quintal\n" +
		"Tomato,Pune," + daysAgo(2) + ",2600,,,\n" +
		"Dragonfruit,Pune," + today + ",9000,,,\n" +
		"Tomato,Pune,yesterday,10,,,\n"}, 200)
	require.Equal(t, 1.0, imp["created"])
	require.Equal(t, 1.0, imp["updated"], "same crop/market/day updates")
	errs := imp["errors"].([]any)
	require.Len(t, errs, 2)
	require.Equal(t, map[string]any{"line": 4.0, "field": "crop", "code": "invalid"}, errs[0])
	require.Equal(t, "date", errs[1].(map[string]any)["field"])
	hint = req(a, "GET", "/v1/market-prices/hint?crop_id="+tomato+"&unit=kg", nil, 200)["hint"].(map[string]any)
	require.Equal(t, 28.0, hint["per_unit"], "the latest day wins")
	require.Equal(t, "import", hint["source"])
	out = req(a, "POST", "/v1/market-prices/import", map[string]any{"csv": "crop,date\n"}, 422)
	require.Equal(t, "missing_market", field(out, "csv"))

	// weather damage now takes the modal price: 100 kg × 28
	cb := req(a, "POST", "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": tomato, "season": lookup("season", "rabi"),
		"year": now.Year(), "name": "Tomato sun", "start_date": daysAgo(20)}, 201)
	inc := req(a, "POST", "/v1/incidents", map[string]any{"farm_id": farm["id"], "date": today, "kind": "weather", "event": "hail"}, 201)
	dmg := req(a, "POST", "/v1/incident-impacts", map[string]any{"incident_id": inc["id"], "target_type": "crop_batch", "target_id": cb["id"],
		"qty_lost": 100, "unit": "kg"}, 201)
	require.Equal(t, 2800.0, dmg["est_loss"])
	require.Equal(t, "market", dmg["est_source"])
	_, err = d.DB.Exec(ctx, `UPDATE market_prices SET deleted_at=now() WHERE org_id=$1`, org)
	require.NoError(t, err)
	dmg = req(a, "PATCH", "/v1/incident-impacts/"+dmg["id"].(string), map[string]any{"qty_lost": 50, "unit": "kg", "version": dmg["version"]}, 200)
	require.Nil(t, dmg["est_loss"], "no price any more, no sale either")
	_, err = d.DB.Exec(ctx, `UPDATE market_prices SET deleted_at=NULL WHERE org_id=$1`, org)
	require.NoError(t, err)

	// tenancy and permissions: rows are the org's own
	req(b, "GET", "/v1/market-prices/"+pid, nil, 404)
	req(b, "PATCH", "/v1/market-prices/"+pid, map[string]any{"crop_id": tomato, "market": "X", "date": today, "modal": 1, "version": 1}, 404)
	require.Empty(t, req(b, "GET", "/v1/market-prices", nil, 200)["items"])
	req(viewer, "GET", "/v1/market-prices", nil, 200)
	req(viewer, "POST", "/v1/market-prices", map[string]any{"crop_id": tomato, "market": "X", "date": today, "modal": 1}, 403)
	req(worker, "GET", "/v1/market-prices", nil, 404)
	price = req(a, "GET", "/v1/market-prices/"+pid, nil, 200)
	price = req(a, "PATCH", "/v1/market-prices/"+pid, map[string]any{"crop_id": tomato, "market": "Pune", "date": daysAgo(2), "modal": 2700,
		"version": price["version"]}, 200)
	require.Equal(t, 2700.0, price["modal"])
	req(a, "PATCH", "/v1/market-prices/"+pid, map[string]any{"crop_id": tomato, "market": "Pune", "date": daysAgo(2), "modal": 2700, "version": 1}, 409)

	// ---- Agmarknet: a fake data.gov.in; matched commodities become shared rows every farm sees
	grapes := one(`SELECT id::text FROM catalog_items WHERE kind='crop' AND name='Grapes' AND origin_org_id IS NULL`)
	t.Cleanup(func() { _, _ = d.DB.Exec(context.Background(), `DELETE FROM market_prices WHERE org_id IS NULL`) })
	var gotKey, gotState string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotState = r.URL.Query().Get("api-key"), r.URL.Query().Get("filters[state]")
		_ = json.NewEncoder(w).Encode(map[string]any{"total": 3, "records": []any{
			map[string]any{"state": "Maharashtra", "market": "Lasalgaon", "commodity": "Grapes", "variety": "Thompson", "grade": "FAQ",
				"arrival_date": now.Format("02/01/2006"), "min_price": "4000", "max_price": "6000", "modal_price": "5000"},
			map[string]any{"state": "Maharashtra", "market": "Lasalgaon", "commodity": "Unknown fruit", "arrival_date": now.Format("02/01/2006"),
				"modal_price": "100"},
			map[string]any{"state": "Maharashtra", "market": "Pune", "commodity": "Grapes", "arrival_date": now.Format("02/01/2006"),
				"modal_price": "NR"}}})
	}))
	defer fake.Close()
	n, err := market.Fetch(ctx, d.DB, market.NewAgmarknet("test-key", fake.URL))
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, 1)
	require.Equal(t, "test-key", gotKey)
	require.NotEmpty(t, gotState)
	require.Nil(t, market.NewAgmarknet("", fake.URL), "no key, no job")
	for _, tok := range []string{a, b} {
		h := req(tok, "GET", "/v1/market-prices/hint?crop_id="+grapes+"&unit=kg", nil, 200)["hint"].(map[string]any)
		require.Equal(t, 50.0, h["per_unit"])
		require.Equal(t, true, h["shared"])
	}
	shared := req(b, "GET", "/v1/market-prices?source=api", nil, 200)["items"].([]any)
	require.Len(t, shared, 1)
	req(b, "PATCH", "/v1/market-prices/"+shared[0].(map[string]any)["id"].(string), map[string]any{"crop_id": grapes, "market": "X",
		"date": today, "modal": 1, "version": 1}, 404)
	req(b, "DELETE", "/v1/market-prices/"+shared[0].(map[string]any)["id"].(string), nil, 404)
	n2, err := market.Fetch(ctx, d.DB, market.NewAgmarknet("test-key", fake.URL))
	require.NoError(t, err)
	require.Equal(t, n, n2)
	require.Len(t, req(b, "GET", "/v1/market-prices?source=api", nil, 200)["items"].([]any), 1, "a second fetch updates")

	// ---- export of the personal data in bills
	exp := req(a, "GET", "/v1/me/export", nil, 200)
	require.NotEmpty(t, exp["utility_bill_notes"], "consumer numbers are in the export")
}
