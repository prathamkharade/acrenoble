package server

// M11: demo org. Milestone check (demo login smoke test): the seed builds three seasons through the API,
// demo.reviewer and demo.worker sign in with DEMO_PASSWORD without a forced change and cannot change it,
// the farm has yields for three years, open tasks and alerts. A second reset gives the same data (fixed seed)
// and leaves no row of the old org; other orgs are untouched; admins cannot enrol the reserved code.

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"app/internal/demo"
	"app/internal/orgs"
)

func TestDemoSeedM11(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	const pw = "demo-password-for-tests"
	d.Cfg.DemoPassword = pw

	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "demo", "name": "Fake", "country_code": "IN",
		"region_id": state, "owner": map[string]any{"name": "O", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusConflict, st, out)
	st, out = call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "otherfarm", "name": "Other", "country_code": "IN",
		"region_id": state, "owner": map[string]any{"name": "O", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	other := signInFirstTime(t, app, out["owner"].(map[string]any)["username"].(string), out["owner"].(map[string]any)["temporary_password"].(string))
	st, _ = call(t, app, "POST", "/v1/farms", other, map[string]any{"name": "Kept"})
	require.Equal(t, http.StatusCreated, st)

	due, err := demo.Due(ctx, d, time.Now())
	require.NoError(t, err)
	require.True(t, due, "no demo org yet")

	start := time.Now()
	require.NoError(t, DemoReset(ctx, d))
	t.Logf("demo seed took %s", time.Since(start))

	// ---- smoke test: both accounts sign in straight away
	login := func(u string) string {
		st, tok := call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": u, "password": pw})
		require.Equal(t, http.StatusOK, st, tok)
		require.False(t, tok["user"].(map[string]any)["must_change_password"].(bool))
		return tok["access_token"].(string)
	}
	rev, wk := login("demo.reviewer"), login("demo.worker")
	st, out = call(t, app, "POST", "/v1/auth/password/change", rev, map[string]any{"current_password": pw, "new_password": "something-else-123"})
	require.Equal(t, http.StatusForbidden, st)
	require.Equal(t, "demo_account", out["error"].(map[string]any)["code"])

	get := func(tok, path string) map[string]any {
		st, out := call(t, app, "GET", path, tok, nil)
		require.Equal(t, http.StatusOK, st, out)
		return out
	}
	fields := get(rev, "/v1/fields")["items"].([]any)
	require.Len(t, fields, 2)
	var orchard string
	for _, f := range fields {
		if f.(map[string]any)["name"] == "Mango orchard" {
			orchard = f.(map[string]any)["id"].(string)
		}
	}
	years := get(rev, "/v1/insights/yoy?level=field&id="+orchard)["years"].([]any)
	withYield := 0
	for _, y := range years {
		if v := metric(t, y.(map[string]any), "yield_kg")["value"]; v != nil && v.(float64) > 0 {
			withYield++
		}
	}
	require.GreaterOrEqual(t, withYield, 3, "three seasons of mango")
	require.NotEmpty(t, get(rev, "/v1/alerts")["items"])
	// M12-B5: the small dairy and layer flock, with their alerts
	rules := map[string]bool{}
	for _, x := range get(rev, "/v1/alerts?module=livestock")["items"].([]any) {
		rules[x.(map[string]any)["rule"].(string)] = true
	}
	for _, r := range []string{"milk_drop", "no_heat", "birth_due", "dose_due"} {
		require.True(t, rules[r], "demo shows %s", r)
	}
	require.Len(t, get(rev, "/v1/animal-groups")["items"], 2)
	require.NotEmpty(t, get(rev, "/v1/sales")["items"])
	require.NotEmpty(t, get(wk, "/v1/activities?filter[status]=todo")["items"])

	// ---- determinism: same counts and quantities after a second reset; old org fully gone
	snapshot := func() (map[string]int, float64, string) {
		var org string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM orgs WHERE is_demo`).Scan(&org))
		counts := map[string]int{}
		for _, tbl := range orgTables(t, ctx, d.DB) {
			var n int
			require.NoError(t, d.DB.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE org_id=$1`, pgx.Identifier{tbl}.Sanitize()), org).Scan(&n))
			if n > 0 {
				counts[tbl] = n
			}
		}
		var kg float64
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT coalesce(sum(qty),0)::float8 FROM lots WHERE org_id=$1`, org).Scan(&kg))
		return counts, kg, org
	}
	c1, kg1, org1 := snapshot()
	require.Greater(t, c1["activities"], 100)
	require.NoError(t, DemoReset(ctx, d))
	c2, kg2, org2 := snapshot()
	require.NotEqual(t, org1, org2)
	require.Equal(t, kg1, kg2)
	delete(c1, "record_history") // history also holds login/recompute entries; everything else must match
	delete(c2, "record_history")
	delete(c1, "alerts") // alerts and metric_facts are derived; the reads above add facts
	delete(c1, "metric_facts")
	delete(c2, "metric_facts")
	delete(c2, "alerts")
	require.Equal(t, c1, c2)
	for _, tbl := range orgTables(t, ctx, d.DB) {
		var n int
		require.NoError(t, d.DB.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE org_id=$1`, pgx.Identifier{tbl}.Sanitize()), org1).Scan(&n))
		require.Zero(t, n, tbl)
	}
	var users int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE username LIKE 'demo.%'`).Scan(&users))
	require.Equal(t, 2, users)
	require.Len(t, get(other, "/v1/farms")["items"].([]any), 1, "other orgs untouched")

	due, err = demo.Due(ctx, d, time.Now())
	require.NoError(t, err)
	require.False(t, due, "built today")
}

func orgTables(t *testing.T, ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) []string {
	rows, err := q.Query(ctx, `SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		JOIN pg_attribute a ON a.attrelid=c.oid AND a.attname='org_id' AND NOT a.attisdropped
		WHERE n.nspname='public' AND c.relkind IN ('r','p') AND NOT c.relispartition ORDER BY 1`)
	require.NoError(t, err)
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return out
}

// Store readiness: an owner deletes the whole farm (typed code, 30-day grace, cancel), then the hourly job
// purges it; members cannot ask; the demo farm cannot be deleted.
func TestOrgDeletionM11(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	enrol := func(code string) string {
		st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": code, "name": "Farm " + code, "country_code": "IN",
			"region_id": state, "owner": map[string]any{"name": "O", "login": "own"}, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		return signInFirstTime(t, app, out["owner"].(map[string]any)["username"].(string), out["owner"].(map[string]any)["temporary_password"].(string))
	}
	a, b := enrol("goner"), enrol("stayer")
	st, _ := call(t, app, "POST", "/v1/farms", a, map[string]any{"name": "Old farm"})
	require.Equal(t, http.StatusCreated, st)
	st, _ = call(t, app, "POST", "/v1/farms", b, map[string]any{"name": "Kept"})
	require.Equal(t, http.StatusCreated, st)

	// a member (not owner) cannot ask
	var viewerRole string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT r.id::text FROM roles r JOIN orgs o ON o.id=r.org_id WHERE o.code='goner' AND r.name='Viewer'`).Scan(&viewerRole))
	st, out := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Vik", "login": "vik", "role_id": viewerRole, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	viewer := signInFirstTime(t, app, out["member"].(map[string]any)["username"].(string), out["temporary_password"].(string))
	st, _ = call(t, app, "POST", "/v1/org/deletion", viewer, map[string]any{"confirm": "goner"})
	require.Equal(t, http.StatusForbidden, st)

	st, out = call(t, app, "POST", "/v1/org/deletion", a, map[string]any{"confirm": "stayer"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "POST", "/v1/org/deletion", a, map[string]any{"confirm": "GONER"})
	require.Equal(t, http.StatusAccepted, st, out)
	_, info := call(t, app, "GET", "/v1/org", a, nil)
	require.NotNil(t, info["deletion_purge_at"])
	st, _ = call(t, app, "DELETE", "/v1/org/deletion", a, nil)
	require.Equal(t, http.StatusNoContent, st)
	_, info = call(t, app, "GET", "/v1/org", a, nil)
	require.Nil(t, info["deletion_purge_at"])

	// asked again; not due yet → nothing happens; 31 days later → purged, the other farm stays
	st, _ = call(t, app, "POST", "/v1/org/deletion", a, map[string]any{"confirm": "goner"})
	require.Equal(t, http.StatusAccepted, st)
	purge := orgs.PurgeDue(d)
	require.NoError(t, purge(ctx))
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM orgs WHERE code='goner'`).Scan(&n))
	require.Equal(t, 1, n)
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET deletion_requested_at=now()-interval '31 days' WHERE code='goner'`)
	require.NoError(t, err)
	require.NoError(t, purge(ctx))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM orgs WHERE code='goner'`).Scan(&n))
	require.Zero(t, n)
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE username LIKE 'goner.%'`).Scan(&n))
	require.Zero(t, n)
	st, _ = call(t, app, "GET", "/v1/farms", a, nil)
	require.NotEqual(t, http.StatusOK, st, "deleted farm's token no longer reaches data")
	_, farms := call(t, app, "GET", "/v1/farms", b, nil)
	require.Len(t, farms["items"].([]any), 1)

	// the demo farm cannot be deleted
	d.Cfg.DemoPassword = "demo-password-for-tests"
	require.NoError(t, DemoReset(ctx, d))
	_, tok := call(t, app, "POST", "/v1/auth/login", "", map[string]any{"username": "demo.reviewer", "password": "demo-password-for-tests"})
	st, out = call(t, app, "POST", "/v1/org/deletion", tok["access_token"].(string), map[string]any{"confirm": "demo"})
	require.Equal(t, http.StatusForbidden, st, out)
	require.Equal(t, "demo_account", out["error"].(map[string]any)["code"])
}
