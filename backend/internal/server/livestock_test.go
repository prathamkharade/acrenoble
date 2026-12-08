package server

// M12-B1 e2e: the livestock module is off until the owner switches it on (404 + hidden from access); groups and
// animals with species/breed from the catalogue; tag unique among live animals; move between groups via an
// event; death and sale exits; flock head count follows count events; a farm-scoped member sees only their farm's
// animals; another org's ids → 404; sync, search and CSV export carry the new tables.

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLivestockB1(t *testing.T) {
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
	a, b := enrol("dairyfarm"), enrol("otherdairy")
	post := func(tok, path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, tok, body)
		require.Equal(t, http.StatusCreated, st, out)
		return out
	}
	catalog := func(kind, name string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind=$1 AND name=$2`, kind, name).Scan(&id))
		return id
	}
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	switchOn := func(tok string, on []string) {
		t.Helper()
		_, org := call(t, app, "GET", "/v1/org", tok, nil)
		st, out := call(t, app, "PATCH", "/v1/org/settings", tok, map[string]any{"modules_on": on, "version": org["version"]})
		require.Equal(t, http.StatusOK, st, out)
	}
	cattle, buffalo, poultry := catalog("species", "Cattle"), catalog("species", "Buffalo"), catalog("species", "Poultry")
	gir := catalog("breed", "Gir")

	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	farm2 := post(a, "/v1/farms", map[string]any{"name": "Hill plot"})

	// ---- module off by default: routes 404, access hides the codes
	st, _ := call(t, app, "GET", "/v1/animals", a, nil)
	require.Equal(t, http.StatusNotFound, st, "livestock is off until switched on")
	_, acc := call(t, app, "GET", "/v1/org/access", a, nil)
	require.Contains(t, acc["modules_off"], "livestock")
	require.NotContains(t, acc["permissions"], "livestock.view")
	_, org := call(t, app, "GET", "/v1/org", a, nil)
	st, out := call(t, app, "PATCH", "/v1/org/settings", a, map[string]any{"modules_on": []string{"bees"}, "version": org["version"]})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	switchOn(a, []string{"livestock"})
	_, acc = call(t, app, "GET", "/v1/org/access", a, nil)
	require.Contains(t, acc["permissions"], "livestock.view")
	_, org = call(t, app, "GET", "/v1/org", a, nil)
	require.Equal(t, []any{"livestock"}, org["modules_on"])

	// ---- groups
	st, out = call(t, app, "POST", "/v1/animal-groups", a, map[string]any{"farm_id": farm["id"], "kind": "herd", "name": "X"})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "required", out["error"].(map[string]any)["fields"].(map[string]any)["species_id"])
	shed := post(a, "/v1/features", map[string]any{"farm_id": farm["id"], "name": "Cow shed", "type": lookup("feature_type", "shed")})
	milking := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "herd", "species_id": cattle,
		"name": "Milking", "purpose": lookup("animal_purpose", "dairy"), "feature_id": shed["id"]})
	require.NotEmpty(t, milking["started_on"], "started_on defaults to today")
	dry := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "herd", "species_id": cattle, "name": "Dry"})
	hill := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm2["id"], "kind": "herd", "species_id": buffalo, "name": "Hill"})
	flock := post(a, "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "flock", "species_id": poultry,
		"name": "Layers 1", "purpose": lookup("animal_purpose", "layer"), "head_count": 200})

	// ---- animals: farm from the group, tag unique while alive
	cow := post(a, "/v1/animals", map[string]any{"group_id": milking["id"], "species_id": cattle, "breed_id": gir,
		"tag": "IN-1001", "name": "Gauri", "sex": "f", "born_on": "2021-03-01", "origin": "bought"})
	require.Equal(t, farm["id"], cow["farm_id"], "farm taken from the group")
	require.Equal(t, "active", cow["status"])
	st, out = call(t, app, "POST", "/v1/animals", a, map[string]any{"group_id": milking["id"], "species_id": cattle, "tag": "in-1001", "sex": "f"})
	require.Equal(t, http.StatusConflict, st, out)
	st, out = call(t, app, "POST", "/v1/animals", a, map[string]any{"farm_id": farm2["id"], "group_id": milking["id"], "species_id": cattle, "tag": "X1", "sex": "f"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "other_farm", out["error"].(map[string]any)["fields"].(map[string]any)["group_id"])
	calf := post(a, "/v1/animals", map[string]any{"group_id": milking["id"], "species_id": cattle, "tag": "IN-1002", "sex": "m",
		"dam_id": cow["id"], "sire_text": "HF-AI-778"})
	_, list := call(t, app, "GET", "/v1/animals?filter[group_id]="+milking["id"].(string)+"&filter[sex]=f", a, nil)
	require.Len(t, list["items"], 1)
	_, list = call(t, app, "GET", "/v1/animals?q=IN-100", a, nil)
	require.Len(t, list["items"], 2)

	// ---- events: weight, move, death
	post(a, "/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "weight", "measures": map[string]any{"weight_kg": 412.5}})
	st, out = call(t, app, "POST", "/v1/animal-events", a, map[string]any{"animal_id": cow["id"], "kind": "move", "measures": map[string]any{}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	mv := post(a, "/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "move", "measures": map[string]any{"to_group_id": dry["id"]}})
	require.Equal(t, farm["id"], mv["farm_id"], "event farm from the animal")
	_, got := call(t, app, "GET", "/v1/animals/"+cow["id"].(string), a, nil)
	require.Equal(t, dry["id"], got["group_id"])
	require.Equal(t, 412.5, got["last_weight_kg"])
	post(a, "/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "move", "measures": map[string]any{"to_group_id": hill["id"]}})
	_, got = call(t, app, "GET", "/v1/animals/"+cow["id"].(string), a, nil)
	require.Equal(t, farm2["id"], got["farm_id"], "moving to another farm's group moves the animal")
	post(a, "/v1/animal-events", map[string]any{"animal_id": calf["id"], "kind": "death", "date": "2026-11-30", "notes": "Pneumonia"})
	_, got = call(t, app, "GET", "/v1/animals/"+calf["id"].(string), a, nil)
	require.Equal(t, "dead", got["status"])
	require.Equal(t, "2026-11-30", got["exit_on"])
	_, list = call(t, app, "GET", "/v1/animal-events?filter[animal_id]="+cow["id"].(string), a, nil)
	require.Len(t, list["items"], 3, "timeline")

	// ---- sale exit through PATCH: exit date defaults; the tag can then be reused
	_, got = call(t, app, "GET", "/v1/animals/"+cow["id"].(string), a, nil)
	st, got = call(t, app, "PATCH", "/v1/animals/"+cow["id"].(string), a, map[string]any{"status": "sold",
		"exit_reason": lookup("animal_exit_reason", "sold"), "version": got["version"]})
	require.Equal(t, http.StatusOK, st, got)
	require.NotNil(t, got["exit_on"])
	post(a, "/v1/animals", map[string]any{"farm_id": farm["id"], "species_id": cattle, "tag": "IN-1001", "sex": "f"})

	// ---- flock head count
	post(a, "/v1/animal-events", map[string]any{"group_id": flock["id"], "kind": "death", "measures": map[string]any{"count": 3}})
	post(a, "/v1/animal-events", map[string]any{"group_id": flock["id"], "kind": "birth", "measures": map[string]any{"count": 10}})
	_, got = call(t, app, "GET", "/v1/animal-groups/"+flock["id"].(string), a, nil)
	require.Equal(t, float64(207), got["head_count"])

	// ---- group with live animals cannot be deleted
	post(a, "/v1/animals", map[string]any{"group_id": dry["id"], "species_id": cattle, "tag": "IN-2001", "sex": "f"})
	st, _ = call(t, app, "DELETE", "/v1/animal-groups/"+dry["id"].(string), a, nil)
	require.Equal(t, http.StatusConflict, st)

	// ---- other org: ids → 404, even with the module on
	switchOn(b, []string{"livestock"})
	st, _ = call(t, app, "GET", "/v1/animals/"+calf["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "POST", "/v1/animal-events", b, map[string]any{"animal_id": calf["id"], "kind": "note"})
	require.Equal(t, http.StatusUnprocessableEntity, st, "another org's animal is not a valid target")

	// ---- scoped member: only farm 1
	st, role := call(t, app, "POST", "/v1/org/roles", a, map[string]any{"name": "Herdsman",
		"permissions": []string{"livestock.view", "livestock.create", "livestock.edit"}})
	require.Equal(t, http.StatusCreated, st, role)
	st, mem := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Gopal", "login": "gopal", "role_id": role["id"],
		"age_confirmed": true, "scope": map[string]any{"farms": []any{farm["id"]}}})
	require.Equal(t, http.StatusCreated, st, mem)
	m := signInFirstTime(t, app, "dairyfarm.gopal", mem["temporary_password"].(string))
	st, _ = call(t, app, "GET", "/v1/animal-groups/"+hill["id"].(string), m, nil)
	require.Equal(t, http.StatusNotFound, st, "other farm's group is out of scope")
	_, list = call(t, app, "GET", "/v1/animal-groups", m, nil)
	require.Len(t, list["items"], 3)
	st, _ = call(t, app, "POST", "/v1/animals", m, map[string]any{"group_id": hill["id"], "species_id": buffalo, "tag": "H1", "sex": "f"})
	require.Equal(t, http.StatusUnprocessableEntity, st, "cannot add to a farm outside the scope")
	mine := post(m, "/v1/animals", map[string]any{"group_id": milking["id"], "species_id": cattle, "tag": "G-1", "sex": "f"})
	st, out = call(t, app, "POST", "/v1/animal-events", m, map[string]any{"animal_id": mine["id"], "kind": "move",
		"measures": map[string]any{"to_group_id": hill["id"]}})
	require.Equal(t, http.StatusUnprocessableEntity, st, "cannot move an animal to a farm outside the scope: %v", out)

	// ---- sync, search, export
	_, sync := call(t, app, "GET", "/v1/work-sync", a, nil)
	require.NotEmpty(t, sync["animals"])
	require.NotEmpty(t, sync["animal_events"])
	_, sr := call(t, app, "GET", "/v1/search?q=IN-1001", a, nil)
	require.NotEmpty(t, sr["items"])
	st, _ = call(t, app, "GET", "/v1/export/animals?from=2020-01-01&to=2030-01-01", a, nil)
	require.Equal(t, http.StatusOK, st)

	// ---- switched off again: 404, rows kept
	switchOn(a, []string{})
	st, _ = call(t, app, "GET", "/v1/animals", a, nil)
	require.Equal(t, http.StatusNotFound, st)
	_, sync = call(t, app, "GET", "/v1/work-sync", a, nil)
	require.Nil(t, sync["animals"])
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM animals WHERE deleted_at IS NULL`).Scan(&n))
	require.Equal(t, 5, n)
}
