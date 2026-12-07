package server

// M2 e2e: farm → block → field → plot → features; layout document with version
// conflict; plot grid generator; packed plants with ETag; bulk mark incl. replant
// chain; scoped member sees only their field; other org 404; sync with tombstones;
// plan plant/area limits; a 50k-plant grid generates and packs quickly.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestStructureFlow(t *testing.T) {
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
	a, b := enrol("orchard"), enrol("otherfarm")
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

	// ---- structure CRUD
	st, out := call(t, app, "POST", "/v1/farms", a, map[string]any{"name": "Home", "bogus": 1, "total_area_m2": -5})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	fe := out["error"].(map[string]any)["fields"].(map[string]any)
	require.Equal(t, "unknown", fe["bogus"])
	require.Equal(t, "invalid", fe["total_area_m2"])
	farm := post(a, "/v1/farms", map[string]any{"name": "Home farm", "total_area_m2": 8000, "area_unit": "acre", "place_text": "Nashik"})
	farmID := farm["id"].(string)
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farmID, "name": "North", "code": "B1", "shape": [][]float64{{0, 0}, {500, 0}, {500, 500}}})
	field := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "Mango 1", "code": "F1", "soil_type": lookup("soil_type", "black")})
	require.Equal(t, lookup("field_status", "active"), field["status"], "status defaults to active")
	require.Equal(t, farmID, field["farm_id"])
	st, out = call(t, app, "POST", "/v1/fields", a, map[string]any{"block_id": block["id"], "name": "x", "soil_type": lookup("season", "rabi")})
	require.Equal(t, http.StatusUnprocessableEntity, st, "a value from another lookup list is rejected")
	field2 := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "Mango 2", "code": "F2"})
	plot := post(a, "/v1/plots", map[string]any{"field_id": field["id"], "name": "P1", "code": "P1", "area_m2": 4000})
	plotID := plot["id"].(string)
	plot2 := post(a, "/v1/plots", map[string]any{"field_id": field2["id"], "name": "P1"})
	well := post(a, "/v1/features", map[string]any{"farm_id": farmID, "name": "Old well", "type": lookup("feature_type", "well"),
		"shape": [][]float64{{40, 40}}, "attrs": map[string]any{"depth_m": 18}})
	st, out = call(t, app, "PATCH", "/v1/fields/"+field["id"].(string), a, map[string]any{"water_source_id": well["id"], "version": 1})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, float64(2), out["version"])
	st, out = call(t, app, "PATCH", "/v1/fields/"+field["id"].(string), a, map[string]any{"name": "stale", "version": 1})
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, out["current"])
	st, list := call(t, app, "GET", "/v1/fields?filter[block_id]="+block["id"].(string)+"&q=mango", a, nil)
	require.Equal(t, http.StatusOK, st, list)
	require.Len(t, list["items"], 2)

	// ---- layout document: versioned, stale version → 409 with the current document
	st, lay := call(t, app, "GET", "/v1/farms/"+farmID+"/layout", a, nil)
	require.Equal(t, http.StatusOK, st)
	require.Len(t, lay["fields"], 2)
	lv := lay["farm"].(map[string]any)["layout_version"]
	st, lay = call(t, app, "PUT", "/v1/farms/"+farmID+"/layout", a, map[string]any{"layout_version": lv,
		"canvas": map[string]any{"w": 1200, "h": 800, "grid": 10},
		"items":  []map[string]any{{"kind": "fields", "id": field["id"], "shape": [][]float64{{0, 0}, {200, 0}, {200, 200}, {0, 200}}}}})
	require.Equal(t, http.StatusOK, st, lay)
	require.Equal(t, float64(2), lay["farm"].(map[string]any)["layout_version"])
	st, out = call(t, app, "PUT", "/v1/farms/"+farmID+"/layout", a, map[string]any{"layout_version": lv, "items": []any{}})
	require.Equal(t, http.StatusConflict, st)
	require.NotNil(t, out["current"])

	// ---- plot grid + packed plants + ETag
	st, g := call(t, app, "POST", "/v1/plots/"+plotID+"/grid", a, map[string]any{"rows": 3, "per_row": 4, "row_lengths": []int{4, 4, 2}, "numbering": "snake"})
	require.Equal(t, http.StatusCreated, st, g)
	require.Equal(t, float64(10), g["plants"])
	st, _ = call(t, app, "POST", "/v1/plots/"+plotID+"/grid", a, map[string]any{"rows": 1, "per_row": 1})
	require.Equal(t, http.StatusConflict, st)
	st, pk := call(t, app, "GET", "/v1/plots/"+plotID+"/plants", a, nil)
	require.Equal(t, http.StatusOK, st)
	pids := pk["ids"].([]any)
	require.Len(t, pids, 10)
	st, plants := call(t, app, "GET", "/v1/plants?q=B1-F1-P1-R02-004", a, nil)
	require.Equal(t, http.StatusOK, st, plants)
	require.Len(t, plants["items"], 1)
	require.Equal(t, float64(1), plants["items"].([]any)[0].(map[string]any)["pos_no"], "snake numbering: row 2 counts right to left")

	etag := func(tok string, match string) (int, string) {
		hit(app, "GET", "/v1/plots/"+plotID+"/plants")
		req := httptest.NewRequest("GET", "/v1/plots/"+plotID+"/plants", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		if match != "" {
			req.Header.Set("If-None-Match", match)
		}
		resp, err := app.Test(req)
		require.NoError(t, err)
		resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("ETag")
	}
	_, tag1 := etag(a, "")
	st, _ = etag(a, tag1)
	require.Equal(t, http.StatusNotModified, st)

	// ---- bulk: dead, blocked, replant (chain), removed (vacant placeholder)
	st, out = call(t, app, "POST", "/v1/plots/"+plotID+"/plants/bulk", a, map[string]any{"ids": pids[:2], "action": "dead"})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, float64(2), out["changed"])
	st, out = call(t, app, "POST", "/v1/plots/"+plotID+"/plants/bulk", a, map[string]any{"ids": pids[2:3], "action": "blocked",
		"blocked_reason": lookup("blocked_reason", "rock")})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "POST", "/v1/plots/"+plotID+"/plants/bulk", a, map[string]any{"ids": pids[:1], "action": "replant", "planted_on": "2026-12-01"})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "POST", "/v1/plots/"+plotID+"/plants/bulk", a, map[string]any{"ids": pids[1:2], "action": "removed"})
	require.Equal(t, http.StatusOK, st, out)
	st, _ = etag(a, tag1)
	require.Equal(t, http.StatusOK, st, "plant changes invalidate the ETag")
	_, pk = call(t, app, "GET", "/v1/plots/"+plotID+"/plants", a, nil)
	require.Len(t, pk["ids"], 10, "every cell still has exactly one live row")
	kinds := pk["kind"].([]any)
	require.Equal(t, float64(0), kinds[0], "replanted cell is a tree again")
	require.Equal(t, float64(1), kinds[1], "removed cell becomes vacant")
	require.Equal(t, float64(2), kinds[2])
	st, pl := call(t, app, "GET", "/v1/plants/"+pk["ids"].([]any)[0].(string), a, nil)
	require.Equal(t, http.StatusOK, st)
	prev := pl["previous"].([]any)
	require.Len(t, prev, 1)
	require.Equal(t, pids[0], prev[0].(map[string]any)["id"], "replant links to the old plant")
	newID := pk["ids"].([]any)[0].(string)
	st, out = call(t, app, "PATCH", "/v1/plants/"+newID, a, map[string]any{"health": 3, "flags": []string{"borer"}, "version": 1})
	require.Equal(t, http.StatusOK, st, out)
	st, _ = call(t, app, "PATCH", "/v1/plants/"+pids[0].(string), a, map[string]any{"health": 1, "version": 2})
	require.Equal(t, http.StatusConflict, st, "removed plants are history")

	// ---- other org: 404 on every id
	for _, p := range []string{"/v1/farms/" + farmID, "/v1/fields/" + field["id"].(string), "/v1/plots/" + plotID + "/plants", "/v1/plants/" + newID} {
		st, _ = call(t, app, "GET", p, b, nil)
		require.Equal(t, http.StatusNotFound, st, p)
	}
	st, _ = call(t, app, "POST", "/v1/blocks", b, map[string]any{"farm_id": farmID, "name": "steal"})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	st, _ = call(t, app, "POST", "/v1/plots/"+plotID+"/plants/bulk", b, map[string]any{"ids": pids, "action": "dead"})
	require.Equal(t, http.StatusNotFound, st)

	// ---- scoped member: field 2 only; sees farm/block for the breadcrumb, not field 1
	st, role := call(t, app, "POST", "/v1/org/roles", a, map[string]any{"name": "Plot hand",
		"permissions": []string{"structure.view", "structure.edit", "plants.view", "plants.edit"}})
	require.Equal(t, http.StatusCreated, st, role)
	st, mem := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Sunil", "login": "sunil", "role_id": role["id"],
		"age_confirmed": true, "scope": map[string]any{"fields": []any{field2["id"]}}})
	require.Equal(t, http.StatusCreated, st, mem)
	m := signInFirstTime(t, app, "orchard.sunil", mem["temporary_password"].(string))
	st, _ = call(t, app, "GET", "/v1/farms/"+farmID, m, nil)
	require.Equal(t, http.StatusOK, st)
	_, list = call(t, app, "GET", "/v1/fields", m, nil)
	require.Len(t, list["items"], 1)
	st, _ = call(t, app, "GET", "/v1/plots/"+plotID+"/plants", m, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "PATCH", "/v1/farms/"+farmID, m, map[string]any{"name": "mine", "version": 1})
	require.Equal(t, http.StatusNotFound, st, "breadcrumb read does not grant writes")
	st, _ = call(t, app, "POST", "/v1/farms", m, map[string]any{"name": "x"})
	require.Equal(t, http.StatusForbidden, st, "no structure.create")
	st, _ = call(t, app, "GET", "/v1/plots/"+plot2["id"].(string)+"/plants", m, nil)
	require.Equal(t, http.StatusOK, st)
	st, s := call(t, app, "GET", "/v1/sync", m, nil)
	require.Equal(t, http.StatusOK, st)
	require.Len(t, s["fields"], 1)
	require.Len(t, s["plots"], 1)

	// ---- sync: delta + tombstones
	_, s = call(t, app, "GET", "/v1/sync", a, nil)
	require.Len(t, s["plots"], 2)
	since := s["next_since"].(string)
	time.Sleep(10 * time.Millisecond)
	st, _ = call(t, app, "DELETE", "/v1/fields/"+field2["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	_, s = call(t, app, "GET", "/v1/sync?since="+since, a, nil)
	var tomb bool
	for _, p := range s["plots"].([]any) {
		if p.(map[string]any)["id"] == plot2["id"] && p.(map[string]any)["deleted_at"] != nil {
			tomb = true
		}
	}
	require.True(t, tomb, "deleting a field tombstones its plots")
	_, s = call(t, app, "GET", "/v1/sync", a, nil)
	require.Len(t, s["plots"], 1, "a full sync carries no tombstones")

	// ---- plan limits (free: 5 acres, 5000 plants)
	_, farm = call(t, app, "GET", "/v1/farms/"+farmID, a, nil)
	st, out = call(t, app, "PATCH", "/v1/farms/"+farmID, a, map[string]any{"total_area_m2": 30000, "version": farm["version"]})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "plan_limit_reached", errCode(out))
	big := post(a, "/v1/plots", map[string]any{"field_id": field["id"], "name": "Big"})
	st, out = call(t, app, "POST", "/v1/plots/"+big["id"].(string)+"/grid", a, map[string]any{"rows": 100, "per_row": 100})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "plan_limit_reached", errCode(out))

	// ---- 50k-plant plot on the large plan: generate + pack stay fast
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_id=(SELECT id FROM plans WHERE code='large') WHERE code='orchard'`)
	require.NoError(t, err)
	t0 := time.Now()
	st, out = call(t, app, "POST", "/v1/plots/"+big["id"].(string)+"/grid", a, map[string]any{"rows": 250, "per_row": 200})
	require.Equal(t, http.StatusCreated, st, out)
	gen := time.Since(t0)
	t0 = time.Now()
	_, pk = call(t, app, "GET", "/v1/plots/"+big["id"].(string)+"/plants", a, nil)
	require.Len(t, pk["ids"], 50000)
	t.Log(fmt.Sprintf("50k grid: generate %v, packed read %v", gen, time.Since(t0)))
	require.Less(t, gen, 20*time.Second)

	// history recorded for structure writes
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE entity IN ('farms','blocks','fields','plots','plants','features')`).Scan(&n))
	require.GreaterOrEqual(t, n, 10)
}
