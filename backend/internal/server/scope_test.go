package server

// TODO 27 / 29: farm scope for machines, meters, lab tests, irrigation, M9 place records and attachments.
// A member limited to field F1 (farm A) works with farm A's machines/meters/tests, never farm B's; places new
// records only inside F1; cannot attach to rows they cannot see; an "assigned" role cannot attach to others' rows.

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScopeEverywhere(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var region string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&region))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "scopefarm", "name": "Scope farm", "country_code": "IN",
		"region_id": region, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	a := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	post := func(tok, path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, tok, body)
		require.Equal(t, http.StatusCreated, st, "%s %v", path, out)
		return out
	}
	status := func(tok, method, path string, body any) (int, map[string]any) {
		t.Helper()
		return call(t, app, method, path, tok, body)
	}
	lookup := func(list string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND active AND merged_into IS NULL ORDER BY code LIMIT 1`, list).Scan(&id))
		return id
	}
	farmA := post(a, "/v1/farms", map[string]any{"name": "A"})
	farmB := post(a, "/v1/farms", map[string]any{"name": "B"})
	blockA := post(a, "/v1/blocks", map[string]any{"farm_id": farmA["id"], "name": "A1"})
	blockB := post(a, "/v1/blocks", map[string]any{"farm_id": farmB["id"], "name": "B1"})
	f1 := post(a, "/v1/fields", map[string]any{"block_id": blockA["id"], "name": "F1"})
	f2 := post(a, "/v1/fields", map[string]any{"block_id": blockA["id"], "name": "F2"})
	fb := post(a, "/v1/fields", map[string]any{"block_id": blockB["id"], "name": "FB"})
	tractorA := post(a, "/v1/assets", map[string]any{"name": "Tractor A", "type": lookup("asset_type"), "farm_id": farmA["id"]})
	tractorB := post(a, "/v1/assets", map[string]any{"name": "Tractor B", "type": lookup("asset_type"), "farm_id": farmB["id"]})
	meterA := post(a, "/v1/meters", map[string]any{"kind": "electricity", "name": "Meter A", "unit": "kWh", "farm_id": farmA["id"]})
	meterB := post(a, "/v1/meters", map[string]any{"kind": "electricity", "name": "Meter B", "unit": "kWh", "farm_id": farmB["id"]})
	testB := post(a, "/v1/lab-tests", map[string]any{"kind": "soil", "target_type": "field", "target_id": fb["id"], "results": map[string]any{"ph": 7}})
	incB := post(a, "/v1/incidents", map[string]any{"kind": "fire", "severity": "low", "field_id": fb["id"], "description": "B fire"})
	inc2 := post(a, "/v1/incidents", map[string]any{"kind": "fire", "severity": "low", "field_id": f2["id"], "description": "F2 fire"})

	perms := []string{"assets.view", "assets.create", "assets.edit", "energy.view", "energy.create", "water.view", "water.create",
		"activities.view", "activities.create", "tests.view", "tests.create", "risks.view", "risks.create", "risks.edit", "structure.view",
		"documents.view", "documents.create", "documents.delete"}
	st, role := call(t, app, "POST", "/v1/org/roles", a, map[string]any{"name": "Field hand", "permissions": perms})
	require.Equal(t, http.StatusCreated, st, role)
	st, mem := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Sunil", "login": "sunil", "role_id": role["id"],
		"age_confirmed": true, "scope": map[string]any{"fields": []any{f1["id"]}}})
	require.Equal(t, http.StatusCreated, st, mem)
	m := signInFirstTime(t, app, "scopefarm.sunil", mem["temporary_password"].(string))

	// ---- machines, meters, lab tests: farm A only
	_, list := status(m, "GET", "/v1/assets", nil)
	require.Len(t, list["items"], 1)
	require.Equal(t, "Tractor A", list["items"].([]any)[0].(map[string]any)["name"])
	st, _ = status(m, "GET", "/v1/assets/"+tractorB["id"].(string), nil)
	require.Equal(t, http.StatusNotFound, st)
	st, out = status(m, "PATCH", "/v1/assets/"+tractorB["id"].(string), map[string]any{"name": "Mine", "version": 1})
	require.Equal(t, http.StatusNotFound, st, out)
	st, _ = status(m, "PATCH", "/v1/assets/"+tractorA["id"].(string), map[string]any{"hour_meter": 10, "version": 1})
	require.Equal(t, http.StatusOK, st)
	st, out = status(m, "POST", "/v1/assets", map[string]any{"name": "Sneaky", "type": lookup("asset_type"), "farm_id": farmB["id"]})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "out_of_scope", out["error"].(map[string]any)["fields"].(map[string]any)["farm_id"])
	st, out = status(m, "POST", "/v1/breakdowns", map[string]any{"asset_id": tractorB["id"], "description": "x"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	_, list = status(m, "GET", "/v1/meters", nil)
	require.Len(t, list["items"], 1)
	st, _ = status(m, "POST", "/v1/readings", map[string]any{"meter_id": meterB["id"], "value": 5})
	require.Equal(t, http.StatusUnprocessableEntity, st, "like another org's meter")
	st, _ = status(m, "POST", "/v1/readings", map[string]any{"meter_id": meterA["id"], "value": 5})
	require.Equal(t, http.StatusCreated, st)
	st, _ = status(m, "GET", "/v1/lab-tests/"+testB["id"].(string), nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = status(m, "POST", "/v1/lab-tests", map[string]any{"kind": "soil", "target_type": "field", "target_id": fb["id"], "results": map[string]any{"ph": 7}})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	st, _ = status(m, "POST", "/v1/lab-tests", map[string]any{"kind": "soil", "target_type": "field", "target_id": f1["id"], "results": map[string]any{"ph": 7}})
	require.Equal(t, http.StatusCreated, st)

	// ---- irrigation: only on the member's field
	st, out = status(m, "POST", "/v1/irrigation", map[string]any{"field_id": f2["id"], "qty": 2, "unit": "kl"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = status(m, "POST", "/v1/irrigation", map[string]any{"field_id": f1["id"], "qty": 2, "unit": "kl"})
	require.Equal(t, http.StatusCreated, st, out)

	// ---- M9 place records: new rows only inside the scope; others' rows invisible
	st, out = status(m, "POST", "/v1/incidents", map[string]any{"kind": "fire", "severity": "low", "field_id": f2["id"], "description": "x"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "out_of_scope", out["error"].(map[string]any)["fields"].(map[string]any)["farm_id"])
	st, out = status(m, "POST", "/v1/incidents", map[string]any{"kind": "fire", "severity": "low", "description": "org-wide"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	mine := post(m, "/v1/incidents", map[string]any{"kind": "fire", "severity": "low", "field_id": f1["id"], "description": "F1 fire"})
	st, out = status(m, "PATCH", "/v1/incidents/"+mine["id"].(string), map[string]any{"field_id": fb["id"], "version": 1})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, _ = status(m, "GET", "/v1/incidents/"+incB["id"].(string), nil)
	require.Equal(t, http.StatusNotFound, st)

	// ---- attachments: only on rows the member can see
	var memberID string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE username='scopefarm.sunil'`).Scan(&memberID))
	var photo string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO media(owner_id, kind, status, original_name, content_type, size_bytes, storage_key)
		VALUES ($1,'image','ready','p.jpg','image/jpeg',100,'test/p') RETURNING id::text`, memberID).Scan(&photo))
	st, _ = status(m, "POST", "/v1/attachments", map[string]any{"entity": "incidents", "entity_id": inc2["id"], "media_id": photo})
	require.Equal(t, http.StatusNotFound, st, "F2 is outside the scope")
	st, _ = status(m, "POST", "/v1/attachments", map[string]any{"entity": "assets", "entity_id": tractorB["id"], "media_id": photo})
	require.Equal(t, http.StatusNotFound, st)
	st, _ = status(m, "GET", "/v1/attachments?entity=incidents&entity_id="+incB["id"].(string), nil)
	require.Equal(t, http.StatusNotFound, st)
	att := post(m, "/v1/attachments", map[string]any{"entity": "incidents", "entity_id": mine["id"], "media_id": photo})
	// the owner attaches to farm B's tractor; the member cannot remove it
	var ownerID string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE username=$1`, o["username"]).Scan(&ownerID))
	var ownerPhoto string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO media(owner_id, kind, status, original_name, content_type, size_bytes, storage_key)
		VALUES ($1,'image','ready','o.jpg','image/jpeg',100,'test/o') RETURNING id::text`, ownerID).Scan(&ownerPhoto))
	attB := post(a, "/v1/attachments", map[string]any{"entity": "assets", "entity_id": tractorB["id"], "media_id": ownerPhoto})
	st, _ = status(m, "DELETE", "/v1/attachments/"+attB["id"].(string), nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = status(m, "DELETE", "/v1/attachments/"+att["id"].(string), nil)
	require.Equal(t, http.StatusNoContent, st)

	// ---- visibility=assigned: a field worker cannot attach to someone else's task
	st, fwr := call(t, app, "POST", "/v1/org/roles", a, map[string]any{"name": "Own tasks + photos", "visibility": "assigned",
		"permissions": []string{"activities.view", "activities.create", "activities.edit", "documents.view", "documents.create"}})
	require.Equal(t, http.StatusCreated, st, fwr)
	fwRole := fwr["id"]
	st, fw := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Ravi", "login": "ravi", "role_id": fwRole, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, fw)
	w := signInFirstTime(t, app, "scopefarm.ravi", fw["temporary_password"].(string))
	task := post(a, "/v1/activities", map[string]any{"field_id": f1["id"], "type": lookup("activity_type"), "title": "Owner's own task"})
	var raviID string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE username='scopefarm.ravi'`).Scan(&raviID))
	var raviPhoto string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO media(owner_id, kind, status, original_name, content_type, size_bytes, storage_key)
		VALUES ($1,'image','ready','r.jpg','image/jpeg',100,'test/r') RETURNING id::text`, raviID).Scan(&raviPhoto))
	st, _ = status(w, "POST", "/v1/attachments", map[string]any{"entity": "activities", "entity_id": task["id"], "media_id": raviPhoto})
	require.Equal(t, http.StatusNotFound, st)
	theirs := post(a, "/v1/activities", map[string]any{"field_id": f1["id"], "type": lookup("activity_type"), "title": "Ravi's task", "assignee_id": raviID})
	st, out = status(w, "POST", "/v1/attachments", map[string]any{"entity": "activities", "entity_id": theirs["id"], "media_id": raviPhoto})
	require.Equal(t, http.StatusCreated, st, out)
}
