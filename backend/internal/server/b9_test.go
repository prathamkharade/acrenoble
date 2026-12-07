package server

// M10c-B9 battle test: every route no other API e2e test called (found by the coverage meter in
// coverage_test.go) is called here at least once, with the result checked: list, read, edit, delete
// of the generic records, the admin edit screens' endpoints, account/session endpoints.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEndpointSweepB9(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	var orgIDs []string
	enrol := func(code string) string {
		st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
			"code": code, "name": "Farm " + code, "country_code": "IN", "region_id": state,
			"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		var oid string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM orgs WHERE code=$1`, code).Scan(&oid))
		orgIDs = append(orgIDs, oid)
		o := out["owner"].(map[string]any)
		return signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	}
	a, b := enrol("bnine"), enrol("bninerival")
	req := func(tok, method, path string, body map[string]any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, "%s %s: %v", method, path, out)
		return out
	}
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	today := time.Now().Format("2006-01-02")

	// ---- public + reference reads
	req("", "GET", "/healthz", nil, 200)
	req("", "GET", "/readyz", nil, 200)
	req("", "GET", "/v1/app/config", nil, 200)
	require.NotEmpty(t, req(a, "GET", "/v1/ref/countries", nil, 200)["items"])
	require.NotEmpty(t, req(a, "GET", "/v1/ref/units", nil, 200)["items"])
	require.NotEmpty(t, req(a, "GET", "/v1/ref/lookups", nil, 200)["items"])
	require.Contains(t, req(a, "GET", "/v1/catalog/kinds", nil, 200)["kinds"], "crop")
	require.NotEmpty(t, req(a, "GET", "/v1/org/permissions", nil, 200)["modules"])

	// ---- account: profile, consents, sessions, logout, password reset by email
	me := req(a, "GET", "/v1/me", nil, 200)
	require.Equal(t, "Owner", me["name"])
	require.Equal(t, "Owner Bnine", req(a, "PATCH", "/v1/me", map[string]any{"name": "Owner Bnine"}, 200)["name"])
	require.Contains(t, req(a, "GET", "/v1/me/consents", nil, 200), "consents")
	sessions := req(a, "GET", "/v1/me/sessions", nil, 200)["items"].([]any)
	require.NotEmpty(t, sessions)
	// a second sign-in, revoked by id; then a third, logged out everywhere
	login := func() map[string]any {
		return req("", "POST", "/v1/auth/login", map[string]any{"username": me["username"], "password": "a-new-strong-password"}, 200)
	}
	// forgot answers the same for unknown addresses (no account enumeration); a wrong code is refused
	req("", "POST", "/v1/auth/password/forgot", map[string]any{"email": "nobody@example.com"}, 202)
	st, out := call(t, app, "POST", "/v1/auth/password/reset", "", map[string]any{"email": "nobody@example.com", "code": "123456", "new_password": "another-password-1"})
	require.Equal(t, http.StatusBadRequest, st, out)
	// A refresh token whose session was revoked (logout, session list) gets 401; 409 refresh_race is only for
	// a token rotated by another tab in the last 20 s.
	refused := func(refresh any, why string) {
		t.Helper()
		st, out := call(t, app, "POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": refresh})
		require.Equal(t, http.StatusUnauthorized, st, "%s: %v", why, out)
		require.NotContains(t, out, "access_token")
	}
	second := login()
	// the newest row is the second sign-in's session
	secondID := req(a, "GET", "/v1/me/sessions", nil, 200)["items"].([]any)[0].(map[string]any)["id"].(string)
	req(b, "DELETE", "/v1/me/sessions/"+secondID, nil, 404)
	req(a, "DELETE", "/v1/me/sessions/"+secondID, nil, 204)
	refused(second["refresh_token"], "revoked session")
	third := login()
	req(third["access_token"].(string), "POST", "/v1/auth/logout", map[string]any{"refresh_token": third["refresh_token"]}, 204)
	refused(third["refresh_token"], "logged-out session")
	req(a, "DELETE", "/v1/me/sessions", nil, 204) // sign out everywhere
	require.Empty(t, req(a, "GET", "/v1/me/sessions", nil, 200)["items"])
	a = login()["access_token"].(string)

	// ---- org: members, roles
	role := req(a, "POST", "/v1/org/roles", map[string]any{"name": "Temp", "permissions": []any{"crops.view"}}, 201)
	roleID := role["id"].(string)
	mem := req(a, "POST", "/v1/org/members", map[string]any{"name": "Ravi", "login": "ravi", "role_id": roleID, "age_confirmed": true}, 201)
	memID := mem["member"].(map[string]any)["id"].(string)
	memVer := mem["member"].(map[string]any)["version"]
	req(b, "PATCH", "/v1/org/members/"+memID, map[string]any{"name": "Ravi K", "version": memVer}, 404)
	require.Equal(t, "Ravi K", req(a, "PATCH", "/v1/org/members/"+memID, map[string]any{"name": "Ravi K", "version": memVer}, 200)["name"])
	req(a, "DELETE", "/v1/org/roles/"+roleID, nil, 409) // still has a member
	spare := req(a, "POST", "/v1/org/roles", map[string]any{"name": "Spare", "permissions": []any{}}, 201)
	req(b, "DELETE", "/v1/org/roles/"+spare["id"].(string), nil, 404)
	req(a, "DELETE", "/v1/org/roles/"+spare["id"].(string), nil, 204)

	// ---- farm structure
	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	farmID := farm["id"].(string)
	block := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farmID, "name": "B1"}, 201)
	field := req(a, "POST", "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"}, 201)
	plot := req(a, "POST", "/v1/plots", map[string]any{"field_id": field["id"], "name": "P1"}, 201)
	feature := req(a, "POST", "/v1/features", map[string]any{"farm_id": farmID, "type": lookup("feature_type", "borewell"), "name": "Well"}, 201)
	var crop string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind='crop' AND status='approved' LIMIT 1`).Scan(&crop))
	batch := req(a, "POST", "/v1/crop-batches", map[string]any{"farm_id": farmID, "crop_id": crop, "name": "Mango", "start_date": today}, 201)
	area := req(a, "POST", "/v1/batch-areas", map[string]any{"batch_id": batch["id"], "field_id": field["id"]}, 201)

	person := req(a, "POST", "/v1/people", map[string]any{"name": "Sita", "type": "permanent", "wage_type": "daily", "wage_rate": 400}, 201)
	asset := req(a, "POST", "/v1/assets", map[string]any{"type": lookup("asset_type", "tractor"), "name": "Tractor"}, 201)
	insp := req(a, "POST", "/v1/inspections", map[string]any{"date": today, "authority": "Certifier"}, 201)
	sop := req(a, "POST", "/v1/knowledge", map[string]any{"kind": "sop", "title": "Spray safety", "body": "PPE"}, 201)
	var ownerID string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE username=$1`, me["username"]).Scan(&ownerID))
	var media string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO media(owner_id, kind, status, original_name, content_type, size_bytes, storage_key)
		VALUES ($1,'document','ready','deed.pdf','application/pdf',100,'test/'||gen_random_uuid()) RETURNING id::text`, ownerID).Scan(&media))

	// Each generic record: create → list → read → edit (with version) → another org gets 404 → delete → gone.
	type rec struct {
		path   string
		create map[string]any
		edit   map[string]any
		list   bool // GET list not yet covered elsewhere
	}
	recs := []rec{
		{"/v1/observations", map[string]any{"field_id": field["id"], "kind": "pest", "severity": 2}, map[string]any{"severity": 4}, false},
		{"/v1/stage-logs", map[string]any{"batch_id": batch["id"], "stage": lookup("growth_stage", "flowering"), "condition": 3}, map[string]any{"condition": 4}, true},
		{"/v1/schedules", map[string]any{"field_id": field["id"], "title": "Check drip", "type": lookup("activity_type", "irrigation"),
			"rrule": map[string]any{"freq": "daily"}, "next_run": today}, map[string]any{"title": "Check drip lines"}, true},
		{"/v1/budgets", map[string]any{"name": "Fuel", "period_from": today, "period_to": today, "amount": 1000}, map[string]any{"amount": 1500}, false},
		{"/v1/approval-rules", map[string]any{"kind": "purchase", "min_amount": 5000}, map[string]any{"min_amount": 6000}, true},
		{"/v1/parties", map[string]any{"kind": "supplier", "name": "Agro Mart"}, map[string]any{"name": "Agro Mart Nashik"}, true},
		{"/v1/lab-tests", map[string]any{"kind": "soil", "target_type": "field", "target_id": field["id"], "results": map[string]any{"ph": 7.1}},
			map[string]any{"results": map[string]any{"ph": 7.3}}, false},
		{"/v1/maintenance-plans", map[string]any{"asset_id": asset["id"], "name": "Grease", "every_days": 30}, map[string]any{"name": "Grease joints"}, true},
		{"/v1/breakdowns", map[string]any{"asset_id": asset["id"], "description": "Flat tyre"}, map[string]any{"description": "Flat rear tyre"}, true},
		{"/v1/certifications", map[string]any{"type": lookup("cert_type", "organic"), "number": "NPOP-1", "valid_to": today},
			map[string]any{"number": "NPOP-2"}, true},
		{"/v1/cover-plans", map[string]any{"user_id": memID, "backups": []any{ownerID}}, map[string]any{"handover_notes": "Keys in the store"}, true},
		{"/v1/documents", map[string]any{"title": "Deed", "type": lookup("document_type", "land"), "media_id": media}, map[string]any{"title": "Land deed"}, false},
		{"/v1/ecology-records", map[string]any{"kind": "beehive", "count": 4, "farm_id": farmID}, map[string]any{"count": 5}, false},
		{"/v1/inspection-findings", map[string]any{"inspection_id": insp["id"], "clause": "CB 7.2", "severity": "minor", "description": "Label"},
			map[string]any{"severity": "major"}, false},
		{"/v1/risks", map[string]any{"description": "Pump failure", "probability": 3, "impact": 4}, map[string]any{"impact": 5}, true},
		{"/v1/training-records", map[string]any{"person_id": person["id"], "knowledge_id": sop["id"], "trainer": "Owner"}, map[string]any{"trainer": "Sita"}, true},
		{"/v1/waste-records", map[string]any{"stream": lookup("waste_stream", "crop_residue"), "qty": 2, "unit": "t",
			"method": lookup("waste_method", "compost"), "farm_id": farmID}, map[string]any{"qty": 3}, true},
		{"/v1/incidents", map[string]any{"date": today, "kind": "theft"}, map[string]any{"severity": "high"}, true},
		{"/v1/attendance", map[string]any{"person_id": person["id"], "date": today, "status": "present"}, nil, false},
		{"/v1/expenses", map[string]any{"date": today, "category": lookup("expense_category", "fuel"), "amount": 500, "method": "cash"}, nil, false},
	}
	noGet := map[string]bool{"/v1/approval-rules": true, "/v1/attendance": true} // no GET /:id route
	type made struct{ path, id string }
	var all []made
	for _, r := range recs {
		st, row := call(t, app, "POST", r.path, a, r.create)
		require.Contains(t, []int{201, 200}, st, "POST %s: %v", r.path, row) // attendance is an upsert: 200
		id := row["id"].(string)
		if r.list {
			items := req(a, "GET", r.path, nil, 200)["items"].([]any)
			require.NotEmpty(t, items, r.path)
		}
		got := row
		if !noGet[r.path] {
			got = req(a, "GET", r.path+"/"+id, nil, 200)
			req(b, "GET", r.path+"/"+id, nil, 404)
		}
		if r.edit != nil {
			body := map[string]any{"version": got["version"]}
			for k, v := range r.edit {
				body[k] = v
			}
			req(b, "PATCH", r.path+"/"+id, body, 404)
			out := req(a, "PATCH", r.path+"/"+id, body, 200)
			for k, v := range r.edit {
				if _, isMap := v.(map[string]any); !isMap {
					require.EqualValues(t, v, out[k], "%s %s", r.path, k)
				}
			}
		}
		all = append(all, made{r.path, id})
	}
	// structure edits
	for _, x := range []struct {
		path string
		row  map[string]any
		edit map[string]any
	}{
		{"/v1/blocks", block, map[string]any{"name": "North"}},
		{"/v1/plots", plot, map[string]any{"name": "P1a"}},
		{"/v1/features", feature, map[string]any{"name": "Old well"}},
		{"/v1/crop-batches", batch, map[string]any{"name": "Mango 2026"}},
		{"/v1/batch-areas", area, map[string]any{"area_m2": 4000}},
		{"/v1/inspections", insp, map[string]any{"authority": "NPOP certifier"}},
		{"/v1/knowledge", sop, map[string]any{"title": "Spray safety v2"}},
	} {
		id := x.row["id"].(string)
		req(a, "GET", x.path, nil, 200)
		got := req(a, "GET", x.path+"/"+id, nil, 200)
		body := map[string]any{"version": got["version"]}
		for k, v := range x.edit {
			body[k] = v
		}
		out := req(a, "PATCH", x.path+"/"+id, body, 200)
		for k, v := range x.edit {
			require.EqualValues(t, v, out[k], "%s %s", x.path, k)
		}
	}
	req(a, "GET", "/v1/plots?filter[field_id]="+field["id"].(string), nil, 200)

	// meters + interlock-free deletes of the remaining machine rows
	meter := req(a, "POST", "/v1/meters", map[string]any{"kind": "water_level", "name": "Tank", "unit": "m"}, 201)

	// deletes, newest first (findings before inspections, areas before batches …)
	for i := len(all) - 1; i >= 0; i-- {
		req(b, "DELETE", all[i].path+"/"+all[i].id, nil, 404)
		req(a, "DELETE", all[i].path+"/"+all[i].id, nil, 204)
		if !noGet[all[i].path] {
			req(a, "GET", all[i].path+"/"+all[i].id, nil, 404)
		}
	}
	for _, x := range []string{
		"/v1/meters/" + meter["id"].(string),
		"/v1/assets/" + asset["id"].(string),
		"/v1/inspections/" + insp["id"].(string),
		"/v1/knowledge/" + sop["id"].(string),
		"/v1/batch-areas/" + area["id"].(string),
		"/v1/features/" + feature["id"].(string),
		"/v1/plots/" + plot["id"].(string),
	} {
		req(b, "DELETE", x, nil, 404)
		req(a, "DELETE", x, nil, 204)
	}
	// a farm with blocks cannot go; the block goes first, then the farm
	req(a, "DELETE", "/v1/fields/"+field["id"].(string), nil, 204)
	req(a, "DELETE", "/v1/blocks/"+block["id"].(string), nil, 204)
	req(a, "DELETE", "/v1/crop-batches/"+batch["id"].(string), nil, 204)
	req(a, "DELETE", "/v1/farms/"+farmID, nil, 204)
	req(a, "GET", "/v1/farms/"+farmID, nil, 404)

	// ---- media: no store configured here, so every media route answers 503
	// storage_not_configured; the routes with a store are in TestMediaStorageB11 (in-memory fake)
	for _, x := range [][2]string{{"GET", "/v1/media"}, {"GET", "/v1/media/" + media}, {"POST", "/v1/media/uploads"},
		{"POST", "/v1/media/" + media + "/complete"}, {"DELETE", "/v1/media/" + media}} {
		st, out = call(t, app, x[0], x[1], a, map[string]any{})
		require.Equal(t, http.StatusServiceUnavailable, st, out)
		require.Equal(t, "storage_not_configured", errCode(out))
	}

	// ---- catalogue: farmer submits a private item; admin reads, edits, rejects; admin adds an item
	item := req(a, "POST", "/v1/catalog", map[string]any{"kind": "fertilizer", "name": "Bio NPK", "submit": false}, 201)
	require.Equal(t, "private", item["status"])
	require.Equal(t, "pending", req(a, "POST", "/v1/catalog/"+item["id"].(string)+"/submit", map[string]any{}, 200)["status"])
	got := req(admin, "GET", "/v1/admin/catalog/"+item["id"].(string), nil, 200)
	ed := req(admin, "PATCH", "/v1/admin/catalog/"+item["id"].(string), map[string]any{"brand": "Agro", "version": got["version"]}, 200)
	require.Equal(t, "Agro", ed["brand"])
	require.Equal(t, "rejected", req(admin, "POST", "/v1/admin/catalog/"+item["id"].(string)+"/reject", map[string]any{"note": "Duplicate"}, 200)["status"])
	require.Equal(t, "approved", req(admin, "POST", "/v1/admin/catalog", map[string]any{"kind": "fertilizer", "name": "Zinc sulphate 21%"}, 201)["status"])

	// ---- admin: org detail, owners, owner password reset
	org := req(admin, "GET", "/v1/admin/orgs/"+orgIDs[0], nil, 200)
	require.Equal(t, "bnine", org["code"])
	owners := req(admin, "GET", "/v1/admin/orgs/"+orgIDs[0]+"/owners", nil, 200)["items"].([]any)
	require.Len(t, owners, 1)
	reset := req(admin, "POST", "/v1/admin/orgs/"+orgIDs[0]+"/owners/"+owners[0].(map[string]any)["id"].(string)+"/reset-password", map[string]any{}, 200)
	require.NotEmpty(t, reset["temporary_password"])

	// admin create endpoints answer 201, or 200 with the updated list (lookups)
	made2 := func(path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, admin, body)
		require.Contains(t, []int{200, 201}, st, "POST %s: %v", path, out)
		return out
	}
	// ---- admin reference data: lookup list, country, region, unit, plan, sensor model
	made2("/v1/admin/lookups", map[string]any{"key": "b9_list", "names": map[string]any{"en": "B9 list"}})
	made2("/v1/admin/countries", map[string]any{"code": "NP", "name": "Nepal", "currency": "NPR", "locale": "ne-NP"})
	np := made2("/v1/admin/regions", map[string]any{"country_code": "NP", "level": "state", "code": "NP-P3", "name": "Bagmati"})
	// M10c-B11: rename a region, refuse to delete one in use, delete an unused one
	first := func(out map[string]any) map[string]any { return out["items"].([]any)[0].(map[string]any) }
	npID := first(np)["id"].(string)
	dist := first(made2("/v1/admin/regions", map[string]any{"country_code": "NP", "level": "district", "parent_id": npID, "code": "NP-KTM", "name": "Kathmandu"}))
	renamed := first(req(admin, "PATCH", "/v1/admin/regions/"+npID, map[string]any{"name": "Bagmati Province", "names": map[string]any{"ne": "बागमती"}}, 200))
	require.Equal(t, "Bagmati Province", renamed["name"])
	require.Equal(t, "NP-P3", renamed["code"], "code stays")
	req(a, "PATCH", "/v1/admin/regions/"+npID, map[string]any{"name": "Mine"}, 403)
	require.Equal(t, "region_in_use", errCode(req(admin, "DELETE", "/v1/admin/regions/"+npID, nil, 409)))
	req(admin, "DELETE", "/v1/admin/regions/"+dist["id"].(string), nil, 204)
	req(admin, "DELETE", "/v1/admin/regions/"+dist["id"].(string), nil, 404)
	req(admin, "DELETE", "/v1/admin/regions/"+npID, nil, 204)
	made2("/v1/admin/units", map[string]any{"code": "bigha_np", "kind": "area", "names": map[string]any{"en": "Bigha (Nepal)"}, "to_base": 6772.63})
	req(admin, "PATCH", "/v1/admin/units/bigha_np", map[string]any{"active": false}, 200)
	var unitActive bool
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT active FROM units WHERE code='bigha_np'`).Scan(&unitActive))
	require.False(t, unitActive)
	plans := req(admin, "GET", "/v1/admin/plans", nil, 200)["items"].([]any)
	base := plans[0].(map[string]any)
	plan := made2("/v1/admin/plans", map[string]any{"code": "b9", "name": "B9 plan", "limits": base["limits"], "features": base["features"]})
	require.Equal(t, "B9 plan v2", req(admin, "PATCH", "/v1/admin/plans/"+plan["id"].(string), map[string]any{"name": "B9 plan v2", "version": plan["version"]}, 200)["name"])
	models := req(admin, "GET", "/v1/admin/sensor-models", nil, 200)["items"].([]any)
	require.NotEmpty(t, models)
	require.NotEmpty(t, req(admin, "GET", "/v1/admin/sensor-models/decoders", nil, 200)["items"])
	m0 := models[0].(map[string]any)
	sm := req(admin, "POST", "/v1/admin/sensor-models", map[string]any{"code": "b9_probe", "vendor": "B9", "model": "Probe", "transport": m0["transport"],
		"decoder": m0["decoder"], "metrics": m0["metrics"]}, 201)
	require.Equal(t, "Probe v2", req(admin, "PATCH", "/v1/admin/sensor-models/"+sm["id"].(string), map[string]any{"model": "Probe v2", "version": sm["version"]}, 200)["model"])
}
