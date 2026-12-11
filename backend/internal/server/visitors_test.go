package server

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/insights"
	"app/internal/records"
)

// TestVisitorsB7 is the M13-B7 milestone check: a gate check-in replayed by the Outbox (same Idempotency-Key and
// client id) is stored once; "on site now"; the phone is stored encrypted and read back plain; check-out before
// check-in is refused; a visitor still on site after closing time opens visitor_overstay, checking them out
// resolves it; the purge job removes visits (and their history) older than a year. Also tenancy, permissions
// and the personal-data export.
func TestVisitorsB7(t *testing.T) {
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
	a, b := enrol("gatefarm"), enrol("othergate")
	var org uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM orgs WHERE code='gatefarm'`).Scan(&org))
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
	viewer, worker, super := member("Vik", "vik", "Viewer"), member("Wen", "wen", "Field worker"), member("Sam", "sam", "Supervisor")
	buyer := one(`SELECT id::text FROM lookup_values WHERE list_key='visit_purpose' AND code='buyer'`)
	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Gate"}, 201)

	// ---- offline check-in: the Outbox replays the same request (same key, same client id) → one visit
	vid := uuid.NewString()
	in := map[string]any{"id": vid, "farm_id": farm["id"], "name": "Ravi Traders", "phone": "+91 98765 43210", "organisation": "Ravi & Co",
		"purpose": buyer, "vehicle_no": "MH12AB1234", "people_count": 2, "material_in": "Crates",
		"checklist": map[string]any{"footbath": true, "safety_briefing": true}, "ack": true}
	for range 2 {
		st, out := callWithKey(t, app, "POST", "/v1/visits", super, in, "gate-"+vid)
		require.Equal(t, 201, st, out)
	}
	st, out := call(t, app, "POST", "/v1/visits", super, in)
	require.Equal(t, 409, st, "a replay without the key hits the client id: %v", out)
	require.Equal(t, "1", one(`SELECT count(*)::text FROM visits WHERE org_id=$1`, org))
	v := req(a, "GET", "/v1/visits/"+vid, nil, 200)
	require.Equal(t, "+91 98765 43210", v["phone"], "phone read back plain")
	require.NotContains(t, v, "phone_enc")
	require.Equal(t, "Gate", v["farm_name"])
	require.Equal(t, true, v["checklist"].(map[string]any)["footbath"])
	require.NotEmpty(t, v["in_at"], "in_at defaults to now")
	require.Equal(t, "false", one(`SELECT (phone_enc::text LIKE '%9876%')::text FROM visits WHERE id=$1`, vid), "stored encrypted")

	// validation
	out = req(a, "POST", "/v1/visits", map[string]any{"farm_id": farm["id"], "name": "", "purpose": buyer, "phone": "call me"}, 422)
	require.Equal(t, "required", field(out, "name"))
	require.Equal(t, "invalid", field(out, "phone"))
	out = req(a, "POST", "/v1/visits", map[string]any{"name": "X", "purpose": buyer}, 422)
	require.Equal(t, "required", field(out, "farm_id"))
	out = req(a, "POST", "/v1/visits", map[string]any{"farm_id": farm["id"], "name": "X", "purpose": buyer, "people_count": 0,
		"checklist": []any{1}}, 422)
	require.Equal(t, "invalid", field(out, "people_count"))
	require.Equal(t, "invalid", field(out, "checklist"))
	out = req(a, "PATCH", "/v1/visits/"+vid, map[string]any{"out_at": time.Now().Add(-48 * time.Hour).Format(time.RFC3339), "version": v["version"]}, 422)
	require.Equal(t, "before_in", field(out, "out_at"))

	// ---- on site now; an old visit still checked in is an overstay
	old := req(a, "POST", "/v1/visits", map[string]any{"farm_id": farm["id"], "name": "Dr Mehta", "purpose": buyer,
		"in_at": time.Now().Add(-50 * time.Hour).Format(time.RFC3339)}, 201)
	require.Equal(t, true, old["overstay"])
	require.Len(t, req(a, "GET", "/v1/visits?filter[on_site]=true", nil, 200)["items"].([]any), 2)
	require.Len(t, req(a, "GET", "/v1/visits?q=ravi", nil, 200)["items"].([]any), 1)
	require.NoError(t, insights.RunVisitorAlerts(ctx, d.DB, org))
	al := req(a, "GET", "/v1/alerts?rule=visitor_overstay", nil, 200)["items"].([]any)
	require.Len(t, al, 1)
	require.Equal(t, old["id"], al[0].(map[string]any)["entity_id"])
	old = req(a, "PATCH", "/v1/visits/"+old["id"].(string), map[string]any{"out_at": time.Now().Format(time.RFC3339), "material_out": "Samples",
		"version": old["version"]}, 200)
	require.Equal(t, false, old["overstay"])
	require.NoError(t, insights.RunVisitorAlerts(ctx, d.DB, org))
	require.Equal(t, "resolved", one(`SELECT status FROM alerts WHERE org_id=$1 AND rule='visitor_overstay'`, org))
	on := req(a, "GET", "/v1/visits?filter[on_site]=true", nil, 200)["items"].([]any)
	require.Len(t, on, 1)
	require.Equal(t, vid, on[0].(map[string]any)["id"])
	// closing time is an org setting
	req(a, "PUT", "/v1/insights/settings", map[string]any{"thresholds": map[string]any{"visitor_close_hour": 9}}, 422)

	// ---- tenancy and permissions
	req(b, "GET", "/v1/visits/"+vid, nil, 404)
	req(b, "PATCH", "/v1/visits/"+vid, map[string]any{"name": "X", "version": 1}, 404)
	require.Empty(t, req(b, "GET", "/v1/visits", nil, 200)["items"])
	out = req(b, "POST", "/v1/visits", map[string]any{"farm_id": farm["id"], "name": "X", "purpose": buyer}, 422)
	require.Equal(t, "invalid", field(out, "farm_id"), "another org's farm")
	req(viewer, "GET", "/v1/visits", nil, 200)
	req(viewer, "POST", "/v1/visits", map[string]any{"farm_id": farm["id"], "name": "X", "purpose": buyer}, 403)
	req(worker, "GET", "/v1/visits", nil, 404)
	req(super, "DELETE", "/v1/visits/"+vid, nil, 403)
	req(a, "PATCH", "/v1/visits/"+vid, map[string]any{"host_user_id": nil, "version": 1}, 200)
	req(a, "PATCH", "/v1/visits/"+vid, map[string]any{"name": "X", "version": 1}, 409)

	// ---- export, then the purge job: a year after check-in the visit and its history are gone
	require.NotEmpty(t, req(a, "GET", "/v1/me/export", nil, 200)["visit_records"])
	gone := req(a, "POST", "/v1/visits", map[string]any{"farm_id": farm["id"], "name": "Last year", "purpose": buyer,
		"in_at": time.Now().AddDate(-1, 0, -2).Format(time.RFC3339)}, 201)
	require.NoError(t, records.PurgeVisits(d.DB)(ctx))
	req(a, "GET", "/v1/visits/"+gone["id"].(string), nil, 404)
	require.Equal(t, "0", one(`SELECT count(*)::text FROM visits WHERE id=$1`, gone["id"]))
	require.Equal(t, "0", one(`SELECT count(*)::text FROM record_history WHERE entity='visits' AND entity_id=$1`, gone["id"]))
	require.Equal(t, "2", one(`SELECT count(*)::text FROM visits WHERE org_id=$1`, org), "recent visits stay")
	req(a, "DELETE", "/v1/visits/"+vid, nil, 204)
}
