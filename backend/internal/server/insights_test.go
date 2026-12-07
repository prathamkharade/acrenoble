package server

// M8 e2e: insights. Milestone check: a metric whose area is missing returns null with the reason
// (code area_missing, which field/plot, fix path), and a partial area says how complete it is. Also: cost/kg and
// revenue/kg from expenses and sale lines; field year-on-year; money metrics hidden without see_money; alerts
// open (low stock, over budget, overdue task), can be acknowledged (version-checked) and resolve themselves
// when the condition clears; global search respects org and permissions; CSV export with money columns hidden
// (formula escaping: unit test); another org's ids 404.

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

func rawGet(t *testing.T, app *fiber.App, path, tok string) (int, string) {
	t.Helper()
	hit(app, "GET", path)
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Client", "mobile")
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	require.NoError(t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func metric(t *testing.T, out map[string]any, key string) map[string]any {
	t.Helper()
	for _, m := range out["metrics"].([]any) {
		if mm := m.(map[string]any); mm["key"] == key {
			return mm
		}
	}
	return nil
}

func TestInsightsFlow(t *testing.T) {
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
	a, b := enrol("insight"), enrol("rivalinsight")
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
	var crop string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind='crop' AND status='approved' LIMIT 1`).Scan(&crop))
	year := time.Now().Year()
	today := time.Now().Format("2006-01-02")

	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	f1 := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"}) // no area
	p1 := post(a, "/v1/plots", map[string]any{"field_id": f1["id"], "name": "P1", "area_m2": 2023.2823})
	p2 := post(a, "/v1/plots", map[string]any{"field_id": f1["id"], "name": "P2"}) // no area
	// last year's harvest (before this batch existed; lot → batch derivation does not check dates yet)
	post(a, "/v1/lots", map[string]any{"qty": 500, "unit": "kg", "date": time.Now().AddDate(-1, 0, 0).Format("2006-01-02"),
		"sources": []any{map[string]any{"plot_id": p1["id"]}}})
	batch := post(a, "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": crop, "name": "Mango main",
		"start_date": time.Now().AddDate(0, -2, 0).Format("2006-01-02")})
	post(a, "/v1/batch-areas", map[string]any{"batch_id": batch["id"], "field_id": f1["id"]})
	bid := batch["id"].(string)

	// ---- before any harvest: kg null with no_harvest; cost/kg null
	out := get(a, "/v1/insights/batches/"+bid)
	require.Nil(t, metric(t, out, "yield_kg")["value"])
	require.Equal(t, "no_harvest", metric(t, out, "cost_per_kg")["missing"].([]any)[0].(map[string]any)["code"])

	// ---- harvest 400 kg from P1 this year, 500 kg last year; 5000 spent on the batch; 100 kg sold at 60
	lot := post(a, "/v1/lots", map[string]any{"qty": 400, "unit": "kg", "crop_batch_id": bid, "date": today,
		"sources": []any{map[string]any{"plot_id": p1["id"]}}})
	post(a, "/v1/expenses", map[string]any{"date": today, "category": lookup("expense_category", "fuel"), "amount": 5000,
		"target_type": "crop_batch", "target_id": bid})
	buyer := post(a, "/v1/parties", map[string]any{"kind": "buyer", "name": "Mandi", "credit_days": 0})
	post(a, "/v1/sales", map[string]any{"party_id": buyer["id"], "lines": []any{map[string]any{"lot_id": lot["id"], "qty": 100, "price": 60}}})

	// ---- milestone check: yield/acre null with the missing-area reason (field F1 has no area, batch area none)
	out = get(a, "/v1/insights/batches/"+bid)
	require.Equal(t, 400.0, metric(t, out, "yield_kg")["value"])
	require.Equal(t, 5000.0, metric(t, out, "cost")["value"])
	require.Equal(t, 12.5, metric(t, out, "cost_per_kg")["value"])
	require.Equal(t, 15.0, metric(t, out, "revenue_per_kg")["value"])
	require.Equal(t, 1000.0, metric(t, out, "profit")["value"])
	ypa := metric(t, out, "yield_per_acre")
	require.Nil(t, ypa["value"])
	miss := ypa["missing"].([]any)
	require.Len(t, miss, 1)
	mm := miss[0].(map[string]any)
	require.Equal(t, "area_missing", mm["code"])
	require.Equal(t, "field", mm["entity"])
	require.Equal(t, f1["id"], mm["id"])
	require.Equal(t, "Area of Field F1 not entered", mm["label"])
	require.Equal(t, "/farm/field/"+f1["id"].(string)+"/edit", mm["fix_path"])
	require.Equal(t, "no_water_records", metric(t, out, "water_per_kg")["missing"].([]any)[0].(map[string]any)["code"])

	// ---- field F1: area from plots, partial (P1 0.5 acre of 2 plots) → "based on 1 of 2 plots"
	out = get(a, "/v1/insights/fields/"+f1["id"].(string))
	fy := metric(t, out, "yield_per_acre")
	require.Equal(t, 800.0, fy["value"])
	require.Equal(t, 0.5, fy["completeness"])
	require.Equal(t, p2["id"], fy["missing"].([]any)[0].(map[string]any)["id"])

	// ---- YoY: 5 years, last two 500 and 400 kg
	out = get(a, "/v1/insights/yoy?level=field&id="+f1["id"].(string))
	years := out["years"].([]any)
	require.Len(t, years, 5)
	require.Equal(t, float64(year), years[4].(map[string]any)["year"])
	require.Equal(t, 400.0, metric(t, years[4].(map[string]any), "yield_kg")["value"])
	require.Equal(t, 500.0, metric(t, years[3].(map[string]any), "yield_kg")["value"])
	require.Nil(t, metric(t, years[0].(map[string]any), "yield_kg")["value"])

	// ---- entering the field area fills the batch metric
	st, out := call(t, app, "PATCH", "/v1/fields/"+f1["id"].(string), a, map[string]any{"area_m2": 4046.8564224, "version": f1["version"]})
	require.Equal(t, http.StatusOK, st, out)
	out = get(a, "/v1/insights/batches/"+bid)
	require.Equal(t, 400.0, metric(t, out, "yield_per_acre")["value"])
	require.Empty(t, metric(t, out, "yield_per_acre")["missing"])

	// ---- summary reads metric_facts
	sum := get(a, "/v1/insights/summary")["items"].([]any)
	require.Len(t, sum, 1)
	require.Equal(t, 12.5, sum[0].(map[string]any)["metrics"].(map[string]any)["cost_per_kg"].(map[string]any)["value"])

	// ---- viewer: no money metrics, no export, cannot change alerts
	_, err := d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE code='insight')`)
	require.NoError(t, err)
	_, roles := call(t, app, "GET", "/v1/org/roles", a, nil)
	var viewerRole any
	for _, r := range roles["items"].([]any) {
		if r.(map[string]any)["name"] == "Viewer" {
			viewerRole = r.(map[string]any)["id"]
		}
	}
	st, out = call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Vik", "login": "vik", "role_id": viewerRole, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	uid := out["member"].(map[string]any)["id"].(string)
	_, err = d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
	require.NoError(t, err)
	viewer, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
	require.NoError(t, err)
	out = get(viewer, "/v1/insights/batches/"+bid)
	require.Nil(t, metric(t, out, "cost"))
	require.Nil(t, metric(t, out, "cost_per_kg"))
	require.NotNil(t, metric(t, out, "yield_per_acre"))
	require.NotContains(t, get(viewer, "/v1/insights/summary")["items"].([]any)[0].(map[string]any)["metrics"], "cost_per_kg")

	// ---- alerts: low stock, over budget, overdue task
	item := post(a, "/v1/items", map[string]any{"name": "Urea", "category": lookup("item_category", "fertilizer"), "unit": "kg", "min_stock": 10})
	post(a, "/v1/budgets", map[string]any{"name": "Mango", "period_from": time.Now().AddDate(0, 0, -10).Format("2006-01-02"),
		"period_to": time.Now().AddDate(0, 0, 10).Format("2006-01-02"), "target_type": "crop_batch", "target_id": bid, "amount": 4000})
	post(a, "/v1/activities", map[string]any{"field_id": f1["id"], "type": lookup("activity_type", "weeding"), "title": "Weed F1",
		"due_at": time.Now().AddDate(0, 0, -3).Format(time.RFC3339)})
	get(a, "/v1/insights/summary") // GET does not run rules
	require.Empty(t, get(a, "/v1/alerts")["items"])
	st, out = call(t, app, "POST", "/v1/insights/recompute", a, nil)
	require.Equal(t, http.StatusOK, st, out)
	alerts := get(a, "/v1/alerts")["items"].([]any)
	byRule := map[string]map[string]any{}
	for _, x := range alerts {
		byRule[x.(map[string]any)["rule"].(string)] = x.(map[string]any)
	}
	require.Len(t, alerts, 3, alerts)
	require.Equal(t, "high", byRule["budget"]["severity"])
	require.Equal(t, "high", alerts[0].(map[string]any)["severity"]) // sorted by severity
	require.Equal(t, "Urea: below minimum stock", byRule["stock_low"]["title"])
	require.Equal(t, "Weed F1: overdue", byRule["task_overdue"]["title"])
	// viewer sees them but without money evidence, and cannot change them
	for _, x := range get(viewer, "/v1/alerts")["items"].([]any) {
		if x.(map[string]any)["rule"] == "budget" {
			require.Empty(t, x.(map[string]any)["params"])
		}
	}
	sl := byRule["stock_low"]
	st, _ = call(t, app, "PATCH", "/v1/alerts/"+sl["id"].(string), viewer, map[string]any{"status": "ack", "version": sl["version"]})
	require.NotEqual(t, http.StatusOK, st)
	// ack with version check; re-running keeps it acknowledged (no duplicate)
	st, out = call(t, app, "PATCH", "/v1/alerts/"+sl["id"].(string), a, map[string]any{"status": "ack", "version": sl["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "ack", out["status"])
	st, _ = call(t, app, "PATCH", "/v1/alerts/"+sl["id"].(string), a, map[string]any{"status": "muted", "version": sl["version"]})
	require.Equal(t, http.StatusConflict, st)
	call(t, app, "POST", "/v1/insights/recompute", a, nil)
	require.Len(t, get(a, "/v1/alerts")["items"].([]any), 3)
	// condition clears → resolved by itself
	st, out = call(t, app, "PATCH", "/v1/items/"+item["id"].(string), a, map[string]any{"min_stock": nil, "version": item["version"]})
	require.Equal(t, http.StatusOK, st, out)
	call(t, app, "POST", "/v1/insights/recompute", a, nil)
	require.Len(t, get(a, "/v1/alerts")["items"].([]any), 2)
	res := get(a, "/v1/alerts?status=resolved")["items"].([]any)
	require.Len(t, res, 1)
	require.Equal(t, "stock_low", res[0].(map[string]any)["rule"])

	// ---- other org: 404s, no alerts, no search hits
	st, _ = call(t, app, "GET", "/v1/insights/batches/"+bid, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "GET", "/v1/insights/yoy?level=field&id="+f1["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "PATCH", "/v1/alerts/"+sl["id"].(string), b, map[string]any{"status": "ack", "version": 2})
	require.Equal(t, http.StatusNotFound, st)
	call(t, app, "POST", "/v1/insights/recompute", b, nil)
	require.Empty(t, get(b, "/v1/alerts")["items"])
	require.Empty(t, get(b, "/v1/search?q=mango")["items"])

	// ---- search: case-insensitive, LIKE wildcards are literal
	hits := get(a, "/v1/search?q=mango")["items"].([]any)
	require.Len(t, hits, 1)
	require.Equal(t, "crop_batch", hits[0].(map[string]any)["entity"])
	require.Len(t, get(a, "/v1/search?q=ur")["items"].([]any), 1) // Urea
	require.Empty(t, get(a, "/v1/search?q=%25%25")["items"])
	st, _ = call(t, app, "GET", "/v1/search?q=x", a, nil)
	require.Equal(t, http.StatusUnprocessableEntity, st)

	// ---- CSV export
	st, body := rawGet(t, app, "/v1/export/lots.csv", a)
	require.Equal(t, http.StatusOK, st, body)
	require.True(t, strings.HasPrefix(body, "\xef\xbb\xbfid,code,date"), body)
	require.Equal(t, 3, strings.Count(body, "\n")) // header + 2 lots
	st, body = rawGet(t, app, "/v1/export/expenses.csv?from="+today+"&to="+today, a)
	require.Equal(t, http.StatusOK, st)
	require.Contains(t, body, "amount")
	require.Contains(t, body, "5000")
	st, _ = rawGet(t, app, "/v1/export/expenses.csv?from=yesterday", a)
	require.Equal(t, http.StatusUnprocessableEntity, st)
	st, _ = rawGet(t, app, "/v1/export/sales.csv", viewer) // Viewer has no export
	require.Equal(t, http.StatusNotFound, st)
	st, _ = rawGet(t, app, "/v1/export/users.csv", a)
	require.Equal(t, http.StatusNotFound, st)

	// ---- nightly job: runs each org once per local day (forced past 01:00 by clearing the guard)
	_, err = d.DB.Exec(ctx, `UPDATE orgs SET insights_run_on=NULL; DELETE FROM metric_facts`)
	require.NoError(t, err)
	var hour int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT extract(hour FROM now() AT TIME ZONE 'Asia/Kolkata')::int`).Scan(&hour))
	require.NoError(t, insights.Job(d.DB)(ctx))
	var facts, ran int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM metric_facts), (SELECT count(*) FROM orgs WHERE insights_run_on IS NOT NULL)`).Scan(&facts, &ran))
	if hour >= 1 {
		require.Positive(t, facts)
		require.Equal(t, 2, ran)
	}
}
