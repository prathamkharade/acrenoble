package server

// M12-B1 follow-up e2e: editing and deleting events recomputes the animal (weight, group, death) and the flock count;
// kind/target are fixed after create; animal by animal at scale — 25,000 hens added in one request, a vaccination for
// all of them, move / death / sale of a selection; limits and access for the bulk endpoint.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLivestockEventsAndBulk(t *testing.T) {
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
	a, b := enrol("layerfarm"), enrol("otherlayer")
	for _, tok := range []string{a, b} {
		_, org := call(t, app, "GET", "/v1/org", tok, nil)
		st, out := call(t, app, "PATCH", "/v1/org/settings", tok, map[string]any{"modules_on": []string{"livestock"}, "version": org["version"]})
		require.Equal(t, http.StatusOK, st, out)
	}
	post := func(tok, path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, tok, body)
		require.Equal(t, http.StatusCreated, st, out)
		return out
	}
	species := func(name string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind='species' AND name=$1`, name).Scan(&id))
		return id
	}
	get := func(path string) map[string]any {
		t.Helper()
		st, out := call(t, app, "GET", path, a, nil)
		require.Equal(t, http.StatusOK, st, out)
		return out
	}
	cattle, poultry := species("Cattle"), species("Poultry")
	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	farm2 := post(a, "/v1/farms", map[string]any{"name": "Second"})
	herdA := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "herd", "species_id": cattle, "name": "A"})
	herdB := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm2["id"], "kind": "herd", "species_id": cattle, "name": "B"})
	cow := post(a, "/v1/animals", map[string]any{"group_id": herdA["id"], "species_id": cattle, "tag": "C1", "sex": "f", "last_weight_kg": 300})
	cowPath := "/v1/animals/" + cow["id"].(string)

	// ---- weight: edit and delete recompute the last weight; with none left the weight before the first comes back
	w1 := post(a, "/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "weight", "date": "2026-11-01", "measures": map[string]any{"weight_kg": 350}})
	require.Equal(t, 300.0, w1["measures"].(map[string]any)["_prev_weight_kg"], "baseline stamped")
	w2 := post(a, "/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "weight", "date": "2026-12-01", "measures": map[string]any{"weight_kg": 380}})
	require.Equal(t, 380.0, get(cowPath)["last_weight_kg"])
	st, out := call(t, app, "PATCH", "/v1/animal-events/"+w2["id"].(string), a, map[string]any{"measures": map[string]any{"weight_kg": 390, "_prev_weight_kg": 1}, "version": w2["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 350.0, out["measures"].(map[string]any)["_prev_weight_kg"], "server keys are kept, not taken from the client")
	require.Equal(t, 390.0, get(cowPath)["last_weight_kg"])
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+w2["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, 350.0, get(cowPath)["last_weight_kg"], "the earlier weighing decides again")
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+w1["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, 300.0, get(cowPath)["last_weight_kg"], "back to the weight before any weighing")

	// ---- kind and target are fixed after create
	st, out = call(t, app, "PATCH", "/v1/animal-events/"+w1["id"].(string), a, map[string]any{"kind": "note", "version": 1})
	require.Equal(t, http.StatusNotFound, st, "a deleted event cannot be edited: %v", out)
	note := post(a, "/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "note", "notes": "calm"})
	st, out = call(t, app, "PATCH", "/v1/animal-events/"+note["id"].(string), a, map[string]any{"kind": "death", "version": note["version"]})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "immutable", out["error"].(map[string]any)["fields"].(map[string]any)["kind"])
	st, out = call(t, app, "PATCH", "/v1/animal-events/"+note["id"].(string), a, map[string]any{"kind": "note", "notes": "very calm", "version": note["version"]})
	require.Equal(t, http.StatusOK, st, "same kind is fine: %v", out)

	// ---- move: editing the target moves the animal again; deleting puts it back
	mv := post(a, "/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "move", "date": "2026-12-02", "measures": map[string]any{"to_group_id": herdB["id"]}})
	got := get(cowPath)
	require.Equal(t, herdB["id"], got["group_id"])
	require.Equal(t, farm2["id"], got["farm_id"])
	herdC := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "herd", "species_id": cattle, "name": "C"})
	st, out = call(t, app, "PATCH", "/v1/animal-events/"+mv["id"].(string), a, map[string]any{"measures": map[string]any{"to_group_id": herdC["id"]}, "version": mv["version"]})
	require.Equal(t, http.StatusOK, st, out)
	got = get(cowPath)
	require.Equal(t, herdC["id"], got["group_id"])
	require.Equal(t, farm["id"], got["farm_id"])
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+mv["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, herdA["id"], get(cowPath)["group_id"], "back in the group it came from")

	// ---- death: editing the date moves exit_on; deleting brings the animal back
	dth := post(a, "/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "death", "date": "2026-12-03"})
	got = get(cowPath)
	require.Equal(t, "dead", got["status"])
	st, _ = call(t, app, "PATCH", "/v1/animal-events/"+dth["id"].(string), a, map[string]any{"date": "2026-12-04", "version": dth["version"]})
	require.Equal(t, http.StatusOK, st)
	require.Equal(t, "2026-12-04", get(cowPath)["exit_on"])
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+dth["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	got = get(cowPath)
	require.Equal(t, "active", got["status"], "a death recorded by mistake is undone")
	require.Nil(t, got["exit_on"])

	// ---- flock counts: edit changes head_count by the difference, delete gives it back
	flock := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "flock", "species_id": poultry, "name": "Count flock", "head_count": 500})
	fp := "/v1/animal-groups/" + flock["id"].(string)
	de := post(a, "/v1/animal-events", map[string]any{"group_id": flock["id"], "kind": "death", "measures": map[string]any{"count": 3}})
	require.Equal(t, 497.0, get(fp)["head_count"])
	st, _ = call(t, app, "PATCH", "/v1/animal-events/"+de["id"].(string), a, map[string]any{"measures": map[string]any{"count": 5}, "version": de["version"]})
	require.Equal(t, http.StatusOK, st)
	require.Equal(t, 495.0, get(fp)["head_count"])
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+de["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, 500.0, get(fp)["head_count"])

	// ---- animal by animal at scale: 25,000 hens, one request, no app-side cap
	layers := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "flock", "species_id": poultry, "name": "Layers"})
	bulk := "/v1/animal-bulk/" + layers["id"].(string)
	start := time.Now()
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "add", "prefix": "L-", "first": 1, "count": 25000, "sex": "f"})
	require.Equal(t, http.StatusOK, st, out)
	t.Logf("25,000 animals added in %s", time.Since(start))
	require.Equal(t, 25000.0, out["changed"])
	require.Equal(t, "L-00001", out["first_tag"], "width follows the last number")
	require.Equal(t, "L-25000", out["last_tag"])
	require.Equal(t, 25000.0, get("/v1/animal-groups/" + layers["id"].(string))["animal_count"])
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "add", "prefix": "L-", "first": 24999, "count": 5, "sex": "f"})
	require.Equal(t, http.StatusConflict, st, "overlapping tags: nothing added: %v", out)
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "add", "prefix": "L-", "first": 1, "count": 0, "sex": "f"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "add", "prefix": "X-", "first": 1, "count": 2})
	require.Equal(t, http.StatusUnprocessableEntity, st, "sex required: %v", out)

	start = time.Now()
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "event", "kind": "vaccination", "date": "2026-12-05", "notes": "Ranikhet (F1)"})
	require.Equal(t, http.StatusOK, st, out)
	t.Logf("25,000 vaccinations recorded in %s", time.Since(start))
	require.Equal(t, 25000.0, out["changed"])
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "event", "kind": "weight", "measures": map[string]any{"weight_kg": 2}})
	require.Equal(t, http.StatusUnprocessableEntity, st, "weights are per animal: %v", out)

	_, page := call(t, app, "GET", "/v1/animals?filter[group_id]="+layers["id"].(string)+"&sort=tag&limit=4", a, nil)
	items := page["items"].([]any)
	pick := func(i int) string { return items[i].(map[string]any)["id"].(string) }
	require.Equal(t, "L-00001", items[0].(map[string]any)["tag"])
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "event", "kind": "move", "animal_ids": []string{pick(0), pick(1)},
		"measures": map[string]any{"to_group_id": herdA["id"]}})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, 2.0, out["changed"])
	require.Equal(t, herdA["id"], get("/v1/animals/" + pick(0))["group_id"])
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "event", "kind": "death", "animal_ids": []string{pick(2)}, "date": "2026-12-06"})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "dead", get("/v1/animals/" + pick(2))["status"])
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "status", "status": "sold", "animal_ids": []string{pick(3)}})
	require.Equal(t, http.StatusOK, st, out)
	got = get("/v1/animals/" + pick(3))
	require.Equal(t, "sold", got["status"])
	require.NotNil(t, got["exit_on"])
	st, out = call(t, app, "POST", bulk, a, map[string]any{"action": "status", "status": "dead"})
	require.Equal(t, http.StatusUnprocessableEntity, st, "death goes through an event: %v", out)
	require.Equal(t, 24996.0, get("/v1/animal-groups/" + layers["id"].(string))["animal_count"], "2 moved, 1 dead, 1 sold")
	// a bulk death is undone like a single one
	_, evs := call(t, app, "GET", "/v1/animal-events?filter[animal_id]="+pick(2)+"&filter[kind]=death", a, nil)
	ev := evs["items"].([]any)[0].(map[string]any)
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+ev["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, "active", get("/v1/animals/" + pick(2))["status"])

	// ---- the remaining single-row routes: read one event, rename a group, delete an animal
	st, _ = call(t, app, "GET", "/v1/animal-events/"+ev["id"].(string), a, nil)
	require.Equal(t, http.StatusNotFound, st, "a deleted event is not served")
	_, mvs := call(t, app, "GET", "/v1/animal-events?filter[animal_id]="+pick(1)+"&filter[kind]=move", a, nil)
	got = get("/v1/animal-events/" + mvs["items"].([]any)[0].(map[string]any)["id"].(string))
	require.Equal(t, "move", got["kind"])
	require.Equal(t, layers["id"], got["measures"].(map[string]any)["_from_group_id"], "bulk moves stamp where they came from")
	_, lg := call(t, app, "GET", "/v1/animal-groups/"+layers["id"].(string), a, nil)
	st, out = call(t, app, "PATCH", "/v1/animal-groups/"+layers["id"].(string), a, map[string]any{"name": "Layers shed 1", "version": lg["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "Layers shed 1", out["name"])
	require.Equal(t, 24997.0, out["animal_count"], "the undone death put one hen back")
	stray := post(a, "/v1/animals", map[string]any{"farm_id": farm["id"], "species_id": cattle, "tag": "TYPO-1", "sex": "m"})
	st, _ = call(t, app, "DELETE", "/v1/animals/"+stray["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	st, _ = call(t, app, "GET", "/v1/animals/"+stray["id"].(string), a, nil)
	require.Equal(t, http.StatusNotFound, st)

	// ---- access: other org 404, bulk status needs livestock.edit, scoped member only in their farm
	st, _ = call(t, app, "POST", bulk, b, map[string]any{"action": "event", "kind": "note"})
	require.Equal(t, http.StatusNotFound, st)
	st, role := call(t, app, "POST", "/v1/org/roles", a, map[string]any{"name": "Poultry hand", "permissions": []string{"livestock.view", "livestock.create"}})
	require.Equal(t, http.StatusCreated, st, role)
	st, mem := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Kamla", "login": "kamla", "role_id": role["id"],
		"age_confirmed": true, "scope": map[string]any{"farms": []any{farm2["id"]}}})
	require.Equal(t, http.StatusCreated, st, mem)
	m := signInFirstTime(t, app, "layerfarm.kamla", mem["temporary_password"].(string))
	st, _ = call(t, app, "POST", bulk, m, map[string]any{"action": "event", "kind": "note"})
	require.Equal(t, http.StatusNotFound, st, "Layers is on a farm outside the scope")
	st, _ = call(t, app, "POST", "/v1/animal-bulk/"+herdB["id"].(string), m, map[string]any{"action": "status", "status": "missing"})
	require.Equal(t, http.StatusForbidden, st, "status needs livestock.edit")
	var hist int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE entity='animal_groups' AND entity_id=$1 AND diff->>'bulk' IS NOT NULL`,
		layers["id"]).Scan(&hist))
	require.Equal(t, 5, hist, "one history entry per bulk call")
}
