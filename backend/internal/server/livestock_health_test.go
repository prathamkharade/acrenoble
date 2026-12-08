package server

// M12-B2 e2e: health & breeding. A treatment with a drug whose label has a 3-day milk withdrawal withholds that
// animal's milk (and a group treatment its group's); the drug is issued from stock and returned when the event is
// edited or deleted; selling inside the meat withdrawal needs a reason; vaccinations list as due from the item's
// repeat days; service → pregnancy check → expected birth → birth creates the calf with dam and sire; deleting
// the birth removes the calf (unless it has records); bulk dosing and pregnancy checks follow the same rules.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestLivestockHealthB2(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
		"code": "healthfarm", "name": "Health farm", "country_code": "IN", "region_id": state,
		"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	a := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	post := func(path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, a, body)
		require.Equal(t, http.StatusCreated, st, out)
		return out
	}
	get := func(path string) map[string]any {
		t.Helper()
		st, out := call(t, app, "GET", path, a, nil)
		require.Equal(t, http.StatusOK, st, out)
		return out
	}
	fields := func(out map[string]any) map[string]any {
		return out["error"].(map[string]any)["fields"].(map[string]any)
	}
	one := func(kind, name string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind=$1 AND name=$2`, kind, name).Scan(&id))
		return id
	}
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	balance := func(item string) float64 { return get("/v1/items/" + item)["balance"].(float64) }
	_, org := call(t, app, "GET", "/v1/org", a, nil)
	st, out = call(t, app, "PATCH", "/v1/org/settings", a, map[string]any{"modules_on": []string{"livestock"}, "version": org["version"]})
	require.Equal(t, http.StatusOK, st, out)
	var today string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT org_today(id)::text FROM orgs WHERE code='healthfarm'`).Scan(&today))
	day := func(n int) string {
		t0, _ := time.Parse("2006-01-02", today)
		return t0.AddDate(0, 0, n).Format("2006-01-02")
	}

	cattle, poultry := one("species", "Cattle"), one("species", "Poultry")
	farm := post("/v1/farms", map[string]any{"name": "Home"})
	herd := post("/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "herd", "species_id": cattle, "name": "Milking"})
	cow := post("/v1/animals", map[string]any{"group_id": herd["id"], "species_id": cattle, "breed_id": one("breed", "Gir"),
		"tag": "C-1", "sex": "f"})
	cow2 := post("/v1/animals", map[string]any{"group_id": herd["id"], "species_id": cattle, "tag": "C-2", "sex": "f"})
	bull := post("/v1/animals", map[string]any{"group_id": herd["id"], "species_id": cattle, "tag": "B-1", "sex": "m"})

	// ---- drug label on the item; bad label values refused
	st, out = call(t, app, "POST", "/v1/items", a, map[string]any{"name": "X", "category": lookup("item_category", "vet_medicine"),
		"unit": "ml", "milk_withdrawal_days": 400})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	drug := post("/v1/items", map[string]any{"name": "Oxytetracycline", "category": lookup("item_category", "vet_medicine"),
		"unit": "ml", "milk_withdrawal_days": 3, "meat_withdrawal_days": 21, "default_price": 2})
	vaccine := post("/v1/items", map[string]any{"name": "FMD vaccine", "category": lookup("item_category", "vaccine"),
		"unit": "ml", "repeat_days": 180})
	require.EqualValues(t, 3, drug["milk_withdrawal_days"])
	post("/v1/stock-moves", map[string]any{"item_id": drug["id"], "kind": "purchase_in", "qty": 500, "unit_cost": 2})
	post("/v1/stock-moves", map[string]any{"item_id": vaccine["id"], "kind": "purchase_in", "qty": 1000, "unit_cost": 1})

	// ---- treatment with a 3-day milk withdrawal → the cow's milk is withheld; drug issued from stock
	tr := post("/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "treatment", "date": today,
		"item_id": drug["id"], "qty": 20, "result": "mastitis"})
	require.Equal(t, day(3), tr["withdrawal_milk_until"])
	require.Equal(t, day(21), tr["withdrawal_meat_until"])
	got := get("/v1/animals/" + cow["id"].(string))
	require.Equal(t, day(3), got["milk_withheld_until"], got)
	require.Equal(t, day(3), got["milk_withheld"], "effective: own or group, the later")
	require.Equal(t, day(21), got["meat_withheld"])
	require.Nil(t, get("/v1/animals/" + cow2["id"].(string))["milk_withheld"], "only the treated animal")
	require.InDelta(t, 480, balance(drug["id"].(string)), 1e-9, "20 ml issued")
	// edit the dose and the label override: stock moves by the difference, dates follow
	st, out = call(t, app, "PATCH", "/v1/animal-events/"+tr["id"].(string), a, map[string]any{"version": tr["version"], "qty": 25,
		"measures": map[string]any{"milk_withdrawal_days": 5}})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, day(5), out["withdrawal_milk_until"])
	require.InDelta(t, 475, balance(drug["id"].(string)), 1e-9)
	require.Equal(t, day(5), get("/v1/animals/" + cow["id"].(string))["milk_withheld_until"])
	st, out = call(t, app, "PATCH", "/v1/animal-events/"+tr["id"].(string), a, map[string]any{"version": out["version"],
		"measures": map[string]any{"milk_withdrawal_days": 3.5}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "invalid", fields(out)["measures.milk_withdrawal_days"])

	// ---- meat withdrawal: selling inside it needs a reason (kept, in the history and the export)
	got = get("/v1/animals/" + cow["id"].(string))
	st, out = call(t, app, "PATCH", "/v1/animals/"+cow["id"].(string), a, map[string]any{"version": got["version"], "status": "sold"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "meat_withdrawal", out["error"].(map[string]any)["code"])
	st, out = call(t, app, "PATCH", "/v1/animals/"+cow["id"].(string), a, map[string]any{"version": got["version"], "status": "sold",
		"exit_on": day(22)})
	require.Equal(t, http.StatusOK, st, "after the withdrawal no reason is needed: %v", out)
	st, out = call(t, app, "PATCH", "/v1/animals/"+cow["id"].(string), a, map[string]any{"version": out["version"], "status": "active",
		"exit_on": nil})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "PATCH", "/v1/animals/"+cow["id"].(string), a, map[string]any{"version": out["version"], "status": "culled",
		"withdrawal_override": "Broken leg, vet advised; carcass not for food"})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "PATCH", "/v1/animals/"+cow["id"].(string), a, map[string]any{"version": out["version"], "status": "active",
		"exit_on": nil})
	require.Equal(t, http.StatusOK, st, out)
	_, exp := call(t, app, "GET", "/v1/me/export", a, nil)
	require.Contains(t, exp, "animal_withdrawal_overrides")

	// ---- deleting the treatment returns the drug and lifts the withdrawal
	tr = get("/v1/animal-events/" + tr["id"].(string))
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+tr["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.InDelta(t, 500, balance(drug["id"].(string)), 1e-9)
	got = get("/v1/animals/" + cow["id"].(string))
	require.Nil(t, got["milk_withheld_until"])
	require.Nil(t, got["meat_withheld"])

	// ---- group treatment withholds every animal of the group
	post("/v1/animal-events", map[string]any{"group_id": herd["id"], "kind": "treatment", "item_id": drug["id"], "qty": 5})
	require.Equal(t, day(3), get("/v1/animals/" + cow2["id"].(string))["milk_withheld"])
	require.Equal(t, day(3), get("/v1/animal-groups/" + herd["id"].(string))["milk_withheld_until"])

	// ---- vaccination: next dose from the item's repeat days; due list = latest per animal, kind and item
	v1 := post("/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "vaccination", "item_id": vaccine["id"], "qty": 2,
		"date": day(-200)})
	require.Equal(t, day(-20), v1["next_due_on"])
	post("/v1/animal-events", map[string]any{"animal_id": cow2["id"], "kind": "vaccination", "item_id": vaccine["id"], "qty": 2,
		"date": day(-170), "next_due_on": day(30)})
	due := get("/v1/animal-events?filter[due]=true&filter[next_due_on][lte]=" + day(14) + "&sort=next_due_on")["items"].([]any)
	require.Len(t, due, 1, "cow overdue; cow2 due later")
	require.Equal(t, v1["id"], due[0].(map[string]any)["id"])
	post("/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "vaccination", "item_id": vaccine["id"], "qty": 2})
	due = get("/v1/animal-events?filter[due]=true&filter[next_due_on][lte]=" + day(14))["items"].([]any)
	require.Empty(t, due, "the new dose supersedes the overdue one")
	require.InDelta(t, 994, balance(vaccine["id"].(string)), 1e-9)

	// ---- breeding chain
	st, out = call(t, app, "POST", "/v1/animal-events", a, map[string]any{"animal_id": bull["id"], "kind": "service"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "not_female", fields(out)["animal_id"])
	st, out = call(t, app, "POST", "/v1/animal-events", a, map[string]any{"animal_id": cow["id"], "kind": "service",
		"measures": map[string]any{"method": "bull", "sire_id": cow2["id"]}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "invalid", fields(out)["measures.sire_id"], "sire must be a male")
	svc := post("/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "service", "date": day(-100),
		"measures": map[string]any{"method": "bull", "sire_id": bull["id"]}})
	require.Equal(t, day(183), svc["expected_on"], "cattle gestation 283 days")
	st, out = call(t, app, "POST", "/v1/animal-events", a, map[string]any{"animal_id": cow["id"], "kind": "pregnancy_check"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "pregnant_or_open", fields(out)["result"])
	pc := post("/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "pregnancy_check", "date": day(-40), "result": "pregnant"})
	got = get("/v1/animals/" + cow["id"].(string))
	require.Equal(t, "pregnant", got["status"])
	require.Equal(t, day(183), got["expected_birth_on"])
	births := get("/v1/animals?filter[expected_birth_on][lte]=" + day(200) + "&sort=expected_birth_on")["items"].([]any)
	require.Len(t, births, 1)
	// editing the service date moves the expected birth
	st, out = call(t, app, "PATCH", "/v1/animal-events/"+svc["id"].(string), a, map[string]any{"version": svc["version"], "date": day(-110)})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, day(173), out["expected_on"])
	require.Equal(t, day(173), get("/v1/animals/" + cow["id"].(string))["expected_birth_on"])
	dryOff := post("/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "dry_off", "date": day(-1)})
	got = get("/v1/animals/" + cow["id"].(string))
	require.Equal(t, "dry", got["status"])
	require.Equal(t, day(173), got["expected_birth_on"], "dry and still in calf")
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+dryOff["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, "pregnant", get("/v1/animals/" + cow["id"].(string))["status"])

	// birth: offspring with dam and sire; a taken tag refuses the whole birth
	st, out = call(t, app, "POST", "/v1/animal-events", a, map[string]any{"animal_id": cow["id"], "kind": "birth",
		"measures": map[string]any{"offspring": []any{map[string]any{"tag": "c-2", "sex": "f"}}}})
	require.Equal(t, http.StatusConflict, st, out)
	st, out = call(t, app, "POST", "/v1/animal-events", a, map[string]any{"animal_id": cow["id"], "kind": "birth",
		"measures": map[string]any{"offspring": []any{map[string]any{"tag": "", "sex": "x"}}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	birth := post("/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "birth", "result": "1 calf",
		"measures": map[string]any{"offspring": []any{map[string]any{"tag": "C-1-25", "sex": "f", "name": "Kamdhenu"}}}})
	kids := birth["offspring_ids"].([]any)
	require.Len(t, kids, 1)
	calf := get("/v1/animals/" + kids[0].(string))
	require.Equal(t, cow["id"], calf["dam_id"])
	require.Equal(t, bull["id"], calf["sire_id"])
	require.Equal(t, herd["id"], calf["group_id"])
	require.Equal(t, cow["breed_id"], calf["breed_id"], "breed of the dam unless given")
	require.Equal(t, "born", calf["origin"])
	require.Equal(t, today, calf["born_on"])
	got = get("/v1/animals/" + cow["id"].(string))
	require.Equal(t, "active", got["status"])
	require.Nil(t, got["expected_birth_on"])
	// deleting the birth removes the calf and the cow is pregnant again
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+birth["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	st, _ = call(t, app, "GET", "/v1/animals/"+kids[0].(string), a, nil)
	require.Equal(t, http.StatusNotFound, st)
	require.Equal(t, "pregnant", get("/v1/animals/" + cow["id"].(string))["status"])
	// a calf with records of its own blocks deleting its birth
	birth = post("/v1/animal-events", map[string]any{"animal_id": cow["id"], "kind": "birth",
		"measures": map[string]any{"offspring": []any{map[string]any{"tag": "C-1-25", "sex": "m"}}}})
	calfID := birth["offspring_ids"].([]any)[0].(string)
	post("/v1/animal-events", map[string]any{"animal_id": calfID, "kind": "weight", "measures": map[string]any{"weight_kg": 28}})
	st, out = call(t, app, "DELETE", "/v1/animal-events/"+birth["id"].(string), a, nil)
	require.Equal(t, http.StatusConflict, st, out)
	require.Equal(t, "offspring_in_use", out["error"].(map[string]any)["code"])
	// deleting the pregnancy check: back to the state it replaced (birth still decides)
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+pc["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, "active", get("/v1/animals/" + cow["id"].(string))["status"])

	// ---- bulk: dose a flock kept bird by bird; pregnancy check only touches females
	flock := post("/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "flock", "species_id": poultry, "name": "Layers"})
	st, out = call(t, app, "POST", "/v1/animal-bulk/"+flock["id"].(string), a, map[string]any{"action": "add", "prefix": "H",
		"first": 1, "count": 300, "sex": "f"})
	require.Equal(t, http.StatusOK, st, out)
	st, out = call(t, app, "POST", "/v1/animal-bulk/"+flock["id"].(string), a, map[string]any{"action": "event", "kind": "treatment",
		"item_id": drug["id"], "qty": 0.5, "measures": map[string]any{"milk_withdrawal_days": 7, "meat_withdrawal_days": 10}})
	require.Equal(t, http.StatusOK, st, out)
	require.EqualValues(t, 300, out["changed"])
	require.InDelta(t, 500-5-150, balance(drug["id"].(string)), 1e-9, "one issue for every bird")
	hens := get("/v1/animals?filter[group_id]=" + flock["id"].(string) + "&limit=1")["items"].([]any)
	hen := hens[0].(map[string]any)
	require.Equal(t, day(7), hen["milk_withheld_until"], "eggs withheld")
	// one bird's event deleted: only its share comes back
	ev := get("/v1/animal-events?filter[animal_id]=" + hen["id"].(string))["items"].([]any)[0].(map[string]any)
	st, _ = call(t, app, "DELETE", "/v1/animal-events/"+ev["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.InDelta(t, 500-5-149.5, balance(drug["id"].(string)), 1e-9)
	require.Nil(t, get("/v1/animals/" + hen["id"].(string))["milk_withheld_until"])
	// selling birds inside the meat withdrawal needs a reason
	st, out = call(t, app, "POST", "/v1/animal-bulk/"+flock["id"].(string), a, map[string]any{"action": "status", "status": "sold"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "meat_withdrawal", out["error"].(map[string]any)["code"])
	st, out = call(t, app, "POST", "/v1/animal-bulk/"+flock["id"].(string), a, map[string]any{"action": "status", "status": "culled",
		"withdrawal_override": "Disease outbreak, buried on the farm"})
	require.Equal(t, http.StatusOK, st, out)
	require.EqualValues(t, 300, out["changed"])
	// bulk pregnancy check on the herd: the bull is left out; status follows
	st, out = call(t, app, "POST", "/v1/animal-bulk/"+herd["id"].(string), a, map[string]any{"action": "event", "kind": "pregnancy_check",
		"result": "open"})
	require.Equal(t, http.StatusOK, st, out)
	require.EqualValues(t, 2, out["changed"], "cow and cow2; not the bull or the bull calf")
	st, out = call(t, app, "POST", "/v1/animal-bulk/"+herd["id"].(string), a, map[string]any{"action": "event", "kind": "pregnancy_check",
		"result": "maybe"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "POST", "/v1/animal-bulk/"+herd["id"].(string), a, map[string]any{"action": "event", "kind": "dry_off",
		"animal_ids": []string{cow2["id"].(string)}})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "dry", get("/v1/animals/" + cow2["id"].(string))["status"])

	// ---- another org cannot use this org's drug on its events
	st, out = call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
		"code": "otherhealth", "name": "Other", "country_code": "IN", "region_id": state,
		"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o = out["owner"].(map[string]any)
	b := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	_, org = call(t, app, "GET", "/v1/org", b, nil)
	st, _ = call(t, app, "PATCH", "/v1/org/settings", b, map[string]any{"modules_on": []string{"livestock"}, "version": org["version"]})
	require.Equal(t, http.StatusOK, st)
	_, bf := call(t, app, "POST", "/v1/farms", b, map[string]any{"name": "B"})
	_, bg := call(t, app, "POST", "/v1/animal-groups", b, map[string]any{"farm_id": bf["id"], "kind": "herd", "species_id": cattle, "name": "B"})
	st, out = call(t, app, "POST", "/v1/animal-events", b, map[string]any{"group_id": bg["id"], "kind": "treatment", "item_id": drug["id"]})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "invalid", fields(out)["item_id"])
	st, _ = call(t, app, "GET", "/v1/animal-events/"+tr["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
}
