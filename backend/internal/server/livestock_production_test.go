package server

// M12-B3 e2e: production. A milking session sent twice (the offline Outbox replaying) records the milk once and makes
// one daily lot; milk of a cow in a withdrawal is withheld and stays out of the lot (also when the treatment is
// recorded after the milk); the lot is sold through the usual sales; a record edit that would bring the lot under
// what was sold is refused; animals are sold per animal or from a count flock as a sale on an 'animals' lot, and
// cancelling the sale puts them back; scoped members and other orgs get 404 / invalid.

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLivestockProductionB3(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	newOrg := func(code string) string {
		st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{
			"code": code, "name": code, "country_code": "IN", "region_id": state,
			"owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		o := out["owner"].(map[string]any)
		tok := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
		_, org := call(t, app, "GET", "/v1/org", tok, nil)
		st, out = call(t, app, "PATCH", "/v1/org/settings", tok, map[string]any{"modules_on": []string{"livestock"}, "version": org["version"]})
		require.Equal(t, http.StatusOK, st, out)
		return tok
	}
	a := newOrg("dairyfarm")
	req := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, out)
		return out
	}
	errOf := func(out map[string]any) map[string]any { return out["error"].(map[string]any) }
	one := func(kind, name string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind=$1 AND name=$2`, kind, name).Scan(&id))
		return id
	}
	var today string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT org_today(id)::text FROM orgs WHERE code='dairyfarm'`).Scan(&today))

	cattle, poultry := one("species", "Cattle"), one("species", "Poultry")
	farm := req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	herd := req(a, "POST", "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "herd", "species_id": cattle, "name": "Milking"}, 201)
	cows := []map[string]any{}
	for _, tag := range []string{"C-1", "C-2", "C-3"} {
		cows = append(cows, req(a, "POST", "/v1/animals", map[string]any{"group_id": herd["id"], "species_id": cattle, "tag": tag, "sex": "f"}, 201))
	}

	// ---- C-3 treated yesterday with a 3-day milk withdrawal
	var yday string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT ($1::date - 1)::text`, today).Scan(&yday))
	req(a, "POST", "/v1/animal-events", map[string]any{"animal_id": cows[2]["id"], "kind": "treatment", "date": yday,
		"measures": map[string]any{"milk_withdrawal_days": 3}}, 201)

	// ---- morning milking, sent twice (Outbox replay): recorded once, one lot without C-3's milk
	session := map[string]any{"date": today, "session": "am", "product": "milk", "rows": []any{
		map[string]any{"animal_id": cows[0]["id"], "qty": 8.5, "quality": map[string]any{"fat": 4.1}},
		map[string]any{"animal_id": cows[1]["id"], "qty": 7, "rejected": 0.5},
		map[string]any{"animal_id": cows[2]["id"], "qty": 6},
	}}
	out := req(a, "POST", "/v1/production-bulk", session, 200)
	require.EqualValues(t, 3, out["created"])
	require.EqualValues(t, 1, out["withheld"])
	lots := out["lots"].([]any)
	require.Len(t, lots, 1)
	lot := lots[0].(map[string]any)
	require.EqualValues(t, 15, lot["qty"]) // 8.5 + 7 − 0.5; C-3 withheld
	out = req(a, "POST", "/v1/production-bulk", session, 200)
	require.EqualValues(t, 0, out["created"])
	require.EqualValues(t, 3, out["unchanged"])
	list := req(a, "GET", "/v1/production-records?filter[date]="+today, nil, 200)
	require.Len(t, list["items"], 3)
	got := req(a, "GET", "/v1/lots/"+lot["id"].(string), nil, 200)
	require.Equal(t, "milk", got["product"])
	require.Equal(t, "Milking", got["group_name"])
	require.EqualValues(t, 15, got["qty_left"])

	// evening milking adds to the same daily lot; a single record through the CRUD too
	req(a, "POST", "/v1/production-bulk", map[string]any{"date": today, "session": "pm", "product": "milk", "rows": []any{
		map[string]any{"animal_id": cows[0]["id"], "qty": 7}}}, 200)
	pm2 := req(a, "POST", "/v1/production-records", map[string]any{"animal_id": cows[1]["id"], "date": today, "session": "pm",
		"product": "milk", "qty": 5}, 201)
	require.Equal(t, herd["id"], pm2["group_id"])
	require.Equal(t, lot["code"], pm2["lot_code"])
	require.EqualValues(t, 27, req(a, "GET", "/v1/lots/"+lot["id"].(string), nil, 200)["qty"])
	// same key again → 409; wrong unit → 422; eggs need whole numbers
	req(a, "POST", "/v1/production-records", map[string]any{"animal_id": cows[1]["id"], "date": today, "session": "pm", "product": "milk", "qty": 1}, 409)
	out = req(a, "POST", "/v1/production-records", map[string]any{"animal_id": cows[1]["id"], "date": today, "session": "day", "product": "milk", "qty": 1, "unit": "pcs"}, 422)
	require.Equal(t, "invalid", errOf(out)["fields"].(map[string]any)["unit"])

	// ---- sell 20 L of the day's lot through the usual sales
	buyer := req(a, "POST", "/v1/parties", map[string]any{"name": "Dairy co-op", "kind": "buyer"}, 201)
	sale := req(a, "POST", "/v1/sales", map[string]any{"party_id": buyer["id"], "date": today,
		"lines": []any{map[string]any{"lot_id": lot["id"], "qty": 20, "price": 40}}}, 201)
	require.EqualValues(t, 800, sale["total"])
	// lowering a record under what was sold is refused; a small change is fine
	am1 := req(a, "GET", "/v1/production-records?filter[animal_id]="+cows[0]["id"].(string)+"&filter[session]=am", nil, 200)["items"].([]any)[0].(map[string]any)
	out = req(a, "PATCH", "/v1/production-records/"+am1["id"].(string), map[string]any{"version": am1["version"], "qty": 0}, 409) // 18.5 < 20 sold
	require.Equal(t, "lot_sold", errOf(out)["code"])
	pm2 = req(a, "PATCH", "/v1/production-records/"+pm2["id"].(string), map[string]any{"version": pm2["version"], "qty": 4}, 200)
	got = req(a, "GET", "/v1/lots/"+lot["id"].(string), nil, 200)
	require.EqualValues(t, 26, got["qty"])
	require.EqualValues(t, 6, got["qty_left"])
	require.Equal(t, "part_sold", got["status"])
	req(a, "PATCH", "/v1/production-records/"+pm2["id"].(string), map[string]any{"version": pm2["version"], "product": "eggs"}, 422)

	// ---- a treatment recorded after the milk: C-1's milk becomes withheld; the sold lot is flagged, never refused
	req(a, "POST", "/v1/animal-events", map[string]any{"animal_id": cows[0]["id"], "kind": "treatment", "date": today,
		"measures": map[string]any{"milk_withdrawal_days": 2}}, 201)
	got = req(a, "GET", "/v1/lots/"+lot["id"].(string), nil, 200)
	require.Equal(t, false, got["phi_ok"])
	require.EqualValues(t, 20, got["qty"]) // kept at what was sold
	list = req(a, "GET", "/v1/production-records?filter[withheld]=true", nil, 200)
	require.Len(t, list["items"], 3) // C-3 am, C-1 am + pm

	// ---- eggs of a count flock; group record and other-farm checks
	flock := req(a, "POST", "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "flock", "species_id": poultry,
		"name": "Layers", "head_count": 500}, 201)
	eggs := req(a, "POST", "/v1/production-records", map[string]any{"group_id": flock["id"], "date": today, "product": "eggs", "qty": 430, "rejected": 12}, 201)
	require.Equal(t, "pcs", eggs["unit"])
	elot := req(a, "GET", "/v1/lots?filter[product]=eggs", nil, 200)["items"].([]any)
	require.Len(t, elot, 1)
	require.EqualValues(t, 418, elot[0].(map[string]any)["qty"])
	req(a, "POST", "/v1/production-records", map[string]any{"group_id": flock["id"], "date": today, "session": "am", "product": "eggs", "qty": 1.5}, 422)
	req(a, "POST", "/v1/production-records", map[string]any{"group_id": flock["id"], "animal_id": cows[0]["id"], "product": "milk", "qty": 1}, 422)
	// deleting the record removes its unsold lot
	req(a, "DELETE", "/v1/production-records/"+eggs["id"].(string), nil, 204)
	require.Len(t, req(a, "GET", "/v1/lots?filter[product]=eggs", nil, 200)["items"], 0)

	// ---- sell two cows through sales (C-2 is fine; C-1 in meat? no meat days → fine)
	out = req(a, "POST", "/v1/animal-sale/"+herd["id"].(string), map[string]any{"animal_ids": []any{cows[0]["id"], cows[1]["id"]},
		"party_id": buyer["id"], "price": 45000, "date": today}, 201)
	require.EqualValues(t, 2, out["changed"])
	asale := out["sale_id"].(string)
	c1 := req(a, "GET", "/v1/animals/"+cows[0]["id"].(string), nil, 200)
	require.Equal(t, "sold", c1["status"])
	require.Equal(t, asale, c1["exit_sale_id"])
	require.EqualValues(t, 90000, req(a, "GET", "/v1/sales/"+asale, nil, 200)["total"])
	// milk of a sold cow after her exit is refused
	out = req(a, "POST", "/v1/production-records", map[string]any{"animal_id": cows[0]["id"], "date": today, "session": "day", "product": "milk", "qty": 2}, 422)
	require.Equal(t, "left", errOf(out)["fields"].(map[string]any)["animal_id"])
	// already sold → not on farm
	out = req(a, "POST", "/v1/animal-sale/"+herd["id"].(string), map[string]any{"animal_ids": []any{cows[0]["id"]}, "price": 1}, 422)
	require.Equal(t, "not_on_farm", errOf(out)["fields"].(map[string]any)["animal_ids"])
	// cancelling the sale puts them back on the farm
	req(a, "POST", "/v1/sales/"+asale+"/cancel", map[string]any{}, 200)
	c1 = req(a, "GET", "/v1/animals/"+cows[0]["id"].(string), nil, 200)
	require.Equal(t, "active", c1["status"])
	require.Nil(t, c1["exit_sale_id"])

	// ---- count flock: sell 100 birds; head count falls; event belongs to the sale; cancel restores
	out = req(a, "POST", "/v1/animal-sale/"+flock["id"].(string), map[string]any{"count": 600, "price": 300}, 422)
	require.Equal(t, "over_head_count", errOf(out)["fields"].(map[string]any)["count"])
	out = req(a, "POST", "/v1/animal-sale/"+flock["id"].(string), map[string]any{"count": 100, "price": 300}, 201)
	fsale := out["sale_id"].(string)
	require.EqualValues(t, 400, req(a, "GET", "/v1/animal-groups/"+flock["id"].(string), nil, 200)["head_count"])
	evs := req(a, "GET", "/v1/animal-events?filter[group_id]="+flock["id"].(string)+"&filter[kind]=sale", nil, 200)["items"].([]any)
	require.Len(t, evs, 1)
	ev := evs[0].(map[string]any)
	out = req(a, "DELETE", "/v1/animal-events/"+ev["id"].(string), nil, 409)
	require.Equal(t, "sold_through_sale", errOf(out)["code"])
	req(a, "POST", "/v1/animal-events", map[string]any{"animal_id": cows[2]["id"], "kind": "sale"}, 422)
	req(a, "POST", "/v1/sales/"+fsale+"/cancel", map[string]any{}, 200)
	require.EqualValues(t, 500, req(a, "GET", "/v1/animal-groups/"+flock["id"].(string), nil, 200)["head_count"])

	// ---- meat withdrawal applies to sales too
	req(a, "POST", "/v1/animal-events", map[string]any{"group_id": flock["id"], "kind": "treatment", "date": today,
		"measures": map[string]any{"meat_withdrawal_days": 7}}, 201)
	out = req(a, "POST", "/v1/animal-sale/"+flock["id"].(string), map[string]any{"count": 10, "price": 300}, 422)
	require.Equal(t, "meat_withdrawal", errOf(out)["code"])
	req(a, "POST", "/v1/animal-sale/"+flock["id"].(string), map[string]any{"count": 10, "price": 300, "withdrawal_override": "Buyer keeps them 10 days"}, 201)

	// ---- "select all": every animal of the group still on the farm
	calves := req(a, "POST", "/v1/animal-groups", map[string]any{"farm_id": farm["id"], "kind": "pen", "species_id": cattle, "name": "Calves"}, 201)
	for _, tag := range []string{"K-1", "K-2"} {
		req(a, "POST", "/v1/animals", map[string]any{"group_id": calves["id"], "species_id": cattle, "tag": tag, "sex": "m"}, 201)
	}
	req(a, "POST", "/v1/animal-sale/"+calves["id"].(string), map[string]any{"all": true, "count": 2, "price": 1}, 422)
	out = req(a, "POST", "/v1/animal-sale/"+calves["id"].(string), map[string]any{"all": true, "price": 12000}, 201)
	require.EqualValues(t, 2, out["changed"])
	require.EqualValues(t, 0, req(a, "GET", "/v1/animal-groups/"+calves["id"].(string), nil, 200)["animal_count"])
	out = req(a, "POST", "/v1/animal-sale/"+calves["id"].(string), map[string]any{"all": true, "price": 1}, 422)
	require.Equal(t, "not_on_farm", errOf(out)["fields"].(map[string]any)["animal_ids"])

	// ---- other org: ids invalid / 404
	b := newOrg("otherdairy")
	req(b, "GET", "/v1/production-records/"+pm2["id"].(string), nil, 404)
	out = req(b, "POST", "/v1/production-bulk", map[string]any{"product": "milk", "rows": []any{map[string]any{"animal_id": cows[2]["id"], "qty": 1}}}, 422)
	require.Equal(t, "invalid", errOf(out)["fields"].(map[string]any)["rows.0.animal_id"])
	req(b, "POST", "/v1/animal-sale/"+herd["id"].(string), map[string]any{"count": 1, "price": 1}, 404)
}
