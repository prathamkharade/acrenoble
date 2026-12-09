package server

// Every /v1/admin route × every platform role (super_admin, support, catalog_editor) and a farm owner: each is
// allowed exactly for the roles its RequireRole names. Routes are read from the live router, so a new admin route
// that is not in platformRules fails this test until it is classified.

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"app/internal/platform/secure"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// platformRules: the first rule whose method (or "*") and path prefix match gives the allowed platform roles.
var platformRules = []struct {
	method, prefix string
	roles          []string
}{
	{"*", "/v1/admin/catalog", []string{"super_admin", "catalog_editor"}},
	{"POST", "/v1/admin/demo/reset", []string{"super_admin"}},
	{"GET", "/v1/admin/demo", []string{"super_admin", "support"}},
	{"PUT", "/v1/admin/legal", []string{"super_admin"}},
	{"*", "/v1/admin/legal", []string{"super_admin", "support"}},
	{"PATCH", "/v1/admin/orgs/:id", []string{"super_admin"}},
	{"*", "/v1/admin/orgs", []string{"super_admin", "support"}},
	{"GET", "/v1/admin/plans", []string{"super_admin", "support"}},
	{"*", "/v1/admin/plans", []string{"super_admin"}},
	{"*", "/v1/admin/lookups", []string{"super_admin", "catalog_editor"}},
	{"*", "/v1/admin/lookup-values", []string{"super_admin", "catalog_editor"}},
	{"*", "/v1/admin/countries", []string{"super_admin", "catalog_editor"}},
	{"*", "/v1/admin/regions", []string{"super_admin", "catalog_editor"}},
	{"*", "/v1/admin/units", []string{"super_admin", "catalog_editor"}},
	{"*", "/v1/admin/sensor-models", []string{"super_admin", "catalog_editor"}},
}

func TestPlatformRoles(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	mk := func(role string) string {
		hash, err := secure.HashPassword("platform-password-123")
		require.NoError(t, err)
		secret := secure.NewTOTPSecret()
		enc, err := d.Keys.Encrypt([]byte(secret))
		require.NoError(t, err)
		_, err = d.DB.Exec(ctx, `INSERT INTO users(username, name, password_hash, platform_role, totp_secret_enc)
			VALUES ($1,$2,$3,$4,$5)`, "pr"+strings.ReplaceAll(role, "_", ""), role, hash, role, enc)
		require.NoError(t, err)
		return adminLogin(t, app, "pr"+strings.ReplaceAll(role, "_", ""), "platform-password-123", secret)
	}
	tokens := map[string]string{}
	for _, r := range []string{"super_admin", "support", "catalog_editor"} {
		tokens[r] = mk(r)
	}
	// a farm owner holds every org permission but no platform role
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	st, out := call(t, app, "POST", "/v1/admin/orgs", tokens["super_admin"], map[string]any{
		"code": "platfarm", "name": "Farm platfarm", "country_code": "IN", "region_id": state,
		"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	tokens["farm owner"] = signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))

	type rt struct{ method, path string }
	var routes []rt
	seen := map[rt]bool{}
	for _, r := range app.GetRoutes(true) {
		p := strings.TrimSuffix(r.Path, "/")
		k := rt{r.Method, p}
		if !strings.HasPrefix(p, "/v1/admin/") || r.Method == "HEAD" || r.Method == "OPTIONS" || seen[k] {
			continue
		}
		seen[k] = true
		routes = append(routes, k)
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].path+routes[i].method < routes[j].path+routes[j].method })
	require.NotEmpty(t, routes)

	var bad []string
	checks := 0
	for _, r := range routes {
		var allowed []string
		classified := false
		for _, rule := range platformRules {
			if (rule.method == "*" || rule.method == r.method) && (r.path == rule.prefix || strings.HasPrefix(r.path, rule.prefix+"/")) {
				allowed, classified = rule.roles, true
				break
			}
		}
		if !classified {
			bad = append(bad, "unclassified admin route "+r.method+" "+r.path)
			continue
		}
		// fill path params with ids that do not exist; bodies are empty, so nothing is changed
		parts := strings.Split(r.path, "/")
		for i, s := range parts {
			if strings.HasPrefix(s, ":") {
				parts[i] = uuid.NewString()
				if s == ":code" || s == ":key" {
					parts[i] = "zz"
				}
			}
		}
		path := strings.Join(parts, "/")
		for who, tok := range tokens {
			var body any
			if r.method != "GET" && r.method != "DELETE" {
				body = map[string]any{}
			}
			st, _ := probe(t, New(d), r.method, path, tok, body) // fresh rate limiter per call
			want := slices.Contains(allowed, who)
			got := st != http.StatusForbidden && st != http.StatusUnauthorized
			checks++
			if want != got || st >= 500 {
				bad = append(bad, fmt.Sprintf("%-14s %-6s %-48s want allowed=%v -> %d", who, r.method, r.path, want, st))
			}
		}
	}
	t.Logf("%d admin routes, %d checks", len(routes), checks)
	require.Empty(t, bad, "\n"+strings.Join(bad, "\n"))
}
