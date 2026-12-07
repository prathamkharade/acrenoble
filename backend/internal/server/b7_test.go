package server

// M10c-B7 e2e: asset valuation (straight-line book value, hidden without see_money), a late manual reading on a
// frozen day folds into reading_daily (and out again on delete), readings + reading_daily CSV export (Data Act)
// gated per meter kind's module; other org 404.

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRecordsAssetsSensorsB7(t *testing.T) {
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
	a, b := enrol("bseven"), enrol("bsevenrival")
	post := func(tok, path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, tok, body)
		require.Equal(t, http.StatusCreated, st, out)
		return out
	}
	var tractorType string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key='asset_type' AND code='tractor'`).Scan(&tractorType))
	post(a, "/v1/farms", map[string]any{"name": "Home"})

	// Valuation: 100000 over 10 years, bought ~2 years ago → book ≈ 80000.
	bought := time.Now().AddDate(-2, 0, 0).Format("2006-01-02")
	tr := post(a, "/v1/assets", map[string]any{"type": tractorType, "name": "Tractor", "cost": 100000, "useful_life_y": 10, "purchase_on": bought})
	require.EqualValues(t, 10000, tr["depreciation_per_year"])
	bv := tr["book_value"].(float64)
	require.InDelta(t, 80000, bv, 200)
	st, _ := call(t, app, "GET", "/v1/assets/"+tr["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)

	// Late manual reading 120 days ago, on a day the job froze: folds into reading_daily.
	m := post(a, "/v1/meters", map[string]any{"kind": "water_level", "name": "Tank level", "unit": "m"})
	mid := m["id"].(string)
	old := time.Now().AddDate(0, 0, -120)
	day := old.Format("2006-01-02")
	_, err := d.DB.Exec(ctx, `INSERT INTO reading_daily(org_id, meter_id, day, min, max, avg, sum, count, first, last)
		SELECT org_id, id, $2::date, 2, 4, 3, 6, 2, 2, 4 FROM meters WHERE id=$1`, mid, day)
	require.NoError(t, err)
	r := post(a, "/v1/readings", map[string]any{"meter_id": mid, "value": 9, "ts": old.UTC().Format(time.RFC3339)})
	var mn, mx, sum, avg float64
	var n int
	q := `SELECT min, max, sum, avg, count FROM reading_daily WHERE meter_id=$1 AND day=$2::date`
	require.NoError(t, d.DB.QueryRow(ctx, q, mid, day).Scan(&mn, &mx, &sum, &avg, &n))
	require.Equal(t, []float64{2, 9, 15, 5}, []float64{mn, mx, sum, avg})
	require.Equal(t, 3, n)
	roll := callOK(t, app, "GET", "/v1/meters/"+mid+"/rollup?from="+day+"&to="+day, a, nil)
	require.EqualValues(t, 9, roll["items"].([]any)[0].(map[string]any)["max"])
	st, _ = call(t, app, "DELETE", "/v1/readings/"+r["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.NoError(t, d.DB.QueryRow(ctx, q, mid, day).Scan(&mn, &mx, &sum, &avg, &n))
	require.Equal(t, 2, n)
	require.EqualValues(t, 6, sum)

	// A reading on a day with no rollup row and old enough: a row is made.
	older := time.Now().AddDate(0, 0, -150)
	post(a, "/v1/readings", map[string]any{"meter_id": mid, "value": 7, "ts": older.UTC().Format(time.RFC3339)})
	require.NoError(t, d.DB.QueryRow(ctx, q, mid, older.Format("2006-01-02")).Scan(&mn, &mx, &sum, &avg, &n))
	require.Equal(t, 1, n)

	// Data Act export: readings and reading_daily as CSV; the rival sees nothing of ours.
	st, body := rawGet(t, app, "/v1/export/readings.csv", a)
	require.Equal(t, http.StatusOK, st)
	require.Contains(t, body, "Tank level")
	require.Contains(t, body, "manual")
	st, body = rawGet(t, app, "/v1/export/reading_daily.csv", a)
	require.Equal(t, http.StatusOK, st)
	require.Contains(t, body, day)
	st, body = rawGet(t, app, "/v1/export/readings.csv", b)
	require.Equal(t, http.StatusOK, st)
	require.False(t, strings.Contains(body, "Tank level"))
}
