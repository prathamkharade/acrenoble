package server

// Every farm role × every module: list (GET) and create (POST {}) are allowed exactly when the role template has
// <module>.view / <module>.create. An empty create body is enough: the permission gate runs before validation,
// so a permitted call answers 400/422 (or 201) and a refused one 403 (view: 404, the module does not exist for them).

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"testing"

	"app/internal/platform/meterkind"
	"app/internal/platform/perm"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// roleMatrixPaths maps each org list/create endpoint to the module whose view/create permission gates it.
var roleMatrixPaths = map[string]string{
	"/v1/absences": "cover", "/v1/cover-plans": "cover",
	"/v1/activities": "activities", "/v1/schedules": "activities",
	"/v1/alerts":        "alerts",
	"/v1/animal-groups": "livestock", "/v1/animals": "livestock", "/v1/animal-events": "livestock",
	"/v1/production-records": "livestock", "/v1/grazing-moves": "livestock",
	"/v1/approvals": "approvals",
	"/v1/assets":    "assets", "/v1/breakdowns": "assets", "/v1/maintenance-plans": "assets",
	"/v1/attendance": "attendance",
	"/v1/farms":      "structure", "/v1/blocks": "structure", "/v1/fields": "structure", "/v1/plots": "structure",
	"/v1/features":     "structure",
	"/v1/budgets":      "budgets",
	"/v1/crop-batches": "crops", "/v1/batch-areas": "crops", "/v1/stage-logs": "crops",
	"/v1/devices": "sensors", "/v1/ingest-keys": "sensors", "/v1/vendor-connections": "sensors",
	"/v1/interlocks": "automation", "/v1/commands": "automation",
	"/v1/documents":       "documents",
	"/v1/ecology-records": "ecology",
	"/v1/expenses":        "expenses",
	"/v1/irrigation":      "water", "/v1/water-sources": "water",
	"/v1/items": "stock", "/v1/stock-moves": "stock",
	"/v1/knowledge":    "knowledge",
	"/v1/lab-tests":    "tests",
	"/v1/lots":         "harvest",
	"/v1/observations": "observations",
	"/v1/parties":      "parties",
	"/v1/payments":     "payments",
	"/v1/people":       "people",
	"/v1/plants":       "plants",
	"/v1/purchases":    "purchases",
	"/v1/sales":        "sales", "/v1/sale-complaints": "sales",
	"/v1/waste-records":  "waste",
	"/v1/weather":        "weather",
	"/v1/worker-ledger":  "worker_money",
	"/v1/certifications": "compliance", "/v1/inspections": "compliance", "/v1/inspection-findings": "compliance",
	"/v1/risks": "risks", "/v1/incidents": "risks",
	"/v1/training-records": "knowledge",
	"/v1/org/members":      "members",
	"/v1/org/roles":        "roles",
}

// postOnly / getOnly: paths without the other method.
var roleMatrixNoPost = map[string]bool{"/v1/alerts": true, "/v1/approvals": true, "/v1/commands": true, "/v1/plants": true,
	"/v1/water-sources": true}
var roleMatrixNoGet = map[string]bool{}

// roleMatrixExports: CSV export entity -> the permission it needs (internal/insights/export.go).
var roleMatrixExports = map[string]string{
	"activities": "activities.export", "lots": "harvest.export", "sales": "sales.export", "expenses": "expenses.export",
	"animals": "livestock.export", "animal_events": "livestock.export", "production_records": "livestock.export",
	"grazing_moves": "livestock.export", "metric_facts": "reports.export",
}

func TestRoleMatrix(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rmadmin", "admin-password-123", createTestAdmin(t, d, "rmadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
		"code": "rolemx", "name": "Farm rolemx", "country_code": "IN", "region_id": state,
		"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	owner := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	_, err := d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE code='rolemx')`)
	require.NoError(t, err)
	_, org := call(t, app, "GET", "/v1/org", owner, nil)
	st, out = call(t, app, "PATCH", "/v1/org/settings", owner, map[string]any{"modules_on": []string{"livestock"}, "version": org["version"]})
	require.Equal(t, http.StatusOK, st, out)

	_, roles := call(t, app, "GET", "/v1/org/roles", owner, nil)
	roleID := map[string]any{}
	for _, r := range roles["items"].([]any) {
		roleID[r.(map[string]any)["name"].(string)] = r.(map[string]any)["id"]
	}
	tokens := map[string]string{"Owner": owner}
	for i, tp := range perm.Templates() {
		if tp.IsOwner {
			continue
		}
		require.Contains(t, roleID, tp.Name)
		st, out := call(t, app, "POST", "/v1/org/members", owner, map[string]any{
			"name": tp.Name, "login": fmt.Sprintf("rm%d", i), "role_id": roleID[tp.Name], "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		uid := out["member"].(map[string]any)["id"].(string)
		_, err := d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
		require.NoError(t, err)
		tok, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
		require.NoError(t, err)
		tokens[tp.Name] = tok
	}

	routes := map[string]bool{}
	for _, r := range app.GetRoutes(true) {
		routes[r.Method+" "+strings.TrimSuffix(r.Path, "/")] = true
	}
	paths := make([]string, 0, len(roleMatrixPaths))
	for p := range roleMatrixPaths {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var bad []string
	checks := 0
	for _, tp := range perm.Templates() {
		tok := tokens[tp.Name]
		app := New(d) // a fresh per-IP rate limiter for each role (~120 calls; the ceiling is 300/min)
		can := func(code string) bool { return tp.IsOwner || slices.Contains(tp.Permissions, code) }
		for _, p := range paths {
			mod := roleMatrixPaths[p]
			if !roleMatrixNoGet[p] {
				st, _ := probe(t, app, "GET", p, tok, nil)
				want := can(mod + ".view")
				got := st != http.StatusForbidden && st != http.StatusNotFound
				checks++
				if want != got || st >= 500 {
					bad = append(bad, fmt.Sprintf("%-12s GET  %-26s %s.view=%v -> %d", tp.Name, p, mod, want, st))
				}
			}
			if !roleMatrixNoPost[p] {
				st, _ := probe(t, app, "POST", p, tok, map[string]any{})
				want := can(mod + ".create")
				got := st != http.StatusForbidden && st != http.StatusNotFound
				checks++
				if want != got || st >= 500 {
					bad = append(bad, fmt.Sprintf("%-12s POST %-26s %s.create=%v -> %d", tp.Name, p, mod, want, st))
				}
			}
		}
		// edit / delete on an id that does not exist: refused = 403, permitted = 404 (or 400/422/428 before the lookup)
		missing := uuid.NewString()
		for _, p := range paths {
			mod := roleMatrixPaths[p]
			for _, x := range []struct{ method, action string }{{"PATCH", "edit"}, {"DELETE", "delete"}} {
				if !routes[x.method+" "+p+"/:id"] {
					continue
				}
				body := map[string]any{"version": 1}
				if x.method == "DELETE" {
					body = nil
				}
				st, _ := probe(t, app, x.method, p+"/"+missing, tok, body)
				want := can(mod + "." + x.action)
				got := st != http.StatusForbidden
				checks++
				if want != got || st >= 500 {
					bad = append(bad, fmt.Sprintf("%-12s %-6s %-26s %s.%s=%v -> %d", tp.Name, x.method, p+"/:id", mod, x.action, want, st))
				}
			}
		}
		// exports (CSV)
		for entity, code := range roleMatrixExports {
			st, _ := probe(t, app, "GET", "/v1/export/"+entity, tok, nil)
			want := can(code)
			got := st != http.StatusForbidden && st != http.StatusNotFound
			checks++
			if want != got || st >= 500 {
				bad = append(bad, fmt.Sprintf("%-12s GET  /v1/export/%-16s %s=%v -> %d", tp.Name, entity, code, want, st))
			}
		}
		// deciding an approval
		st, _ := probe(t, app, "POST", "/v1/approvals/"+missing+"/decide", tok, map[string]any{"decision": "approve"})
		checks++
		// permitted: 404 (no such approval); refused: 403
		if want, got := can("approvals.approve"), st != http.StatusForbidden; want != got || st >= 500 {
			bad = append(bad, fmt.Sprintf("%-12s POST /v1/approvals/:id/decide approvals.approve=%v -> %d", tp.Name, want, st))
		}
		// meters: the module behind each kind gates it (water/energy/weather/assets/sensors/livestock)
		for k, x := range meterkind.Kinds {
			st, _ := probe(t, app, "POST", "/v1/meters", tok, map[string]any{"kind": k})
			want := can(x.Module + ".create")
			got := st != http.StatusForbidden && st != http.StatusNotFound
			checks++
			if want != got || st >= 500 {
				bad = append(bad, fmt.Sprintf("%-12s POST /v1/meters kind=%-14s %s.create=%v -> %d", tp.Name, k, x.Module, want, st))
			}
		}
	}
	t.Logf("%d role checks", checks)
	require.Empty(t, bad, "\n"+strings.Join(bad, "\n"))
}
