package server

// M6 e2e: harvest lots, sales, receivables, trace and recall.
// Milestone check: a sale line → trace returns the plots/plants the lot came from and every
// chemical application on those places since the crop batch started, each flagged when the
// harvest fell inside its PHI; a spray on another field is not listed. Also: a lot is refused
// while a PHI runs on its place; selling takes quantity off the lot (never below zero); a split
// lot keeps its parent's sources; recall by lot and by product lists every buyer; an incoming
// payment allocated to a sale clears the receivable; a discount over a rule waits for approval
// and a rejection puts the quantity back; other org's ids → 404; a role without sales → 404.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestHarvestFlow(t *testing.T) {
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
	a, b := enrol("orchard"), enrol("rivalorchard")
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
	get := func(tok, path string) map[string]any {
		t.Helper()
		st, out := call(t, app, "GET", path, tok, nil)
		require.Equal(t, http.StatusOK, st, out)
		return out
	}
	var product, crop string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO catalog_items(kind, name, attrs, reg_status, status)
		VALUES ('pesticide','Tracecloprid 5% EC','{"phi_days":7,"rei_hours":12,"dose_max":2,"dose_unit":"ml/l"}','registered','approved') RETURNING id::text`).Scan(&product))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind='crop' AND status='approved' LIMIT 1`).Scan(&crop))

	// ---- farm: F1 with plot P1 (2×3 plants), F2
	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	f1 := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"})
	f2 := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F2"})
	p1 := post(a, "/v1/plots", map[string]any{"field_id": f1["id"], "name": "P1"})
	st, out := call(t, app, "POST", "/v1/plots/"+p1["id"].(string)+"/grid", a, map[string]any{"rows": 2, "per_row": 3})
	require.Equal(t, http.StatusCreated, st, out)
	var plants []string
	rows, err := d.DB.Query(ctx, `SELECT id::text FROM plants WHERE plot_id=$1 AND row_no=1 ORDER BY pos_no`, p1["id"])
	require.NoError(t, err)
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		plants = append(plants, s)
	}
	require.Len(t, plants, 3)
	batch := post(a, "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": crop, "name": "Mango 2026",
		"start_date": time.Now().AddDate(0, -3, 0).Format("2006-01-02"), "perennial": true})
	post(a, "/v1/batch-areas", map[string]any{"batch_id": batch["id"], "field_id": f1["id"], "area_m2": 4000})

	// ---- sprays: on F1 20 days ago (PHI over), on F2 today (PHI running), plus one on F1 before the batch started
	sprayType, harvestType := lookup("activity_type", "spray"), lookup("activity_type", "harvest")
	spray := func(key string, place any, daysAgo int) string {
		t.Helper()
		s := post(a, "/v1/activities", map[string]any{key: place, "type": sprayType, "title": "Spray",
			"chem": map[string]any{"product_id": product, "dose": 1}})
		st, out := call(t, app, "PATCH", "/v1/activities/"+s["id"].(string), a, map[string]any{"status": "done", "version": s["version"],
			"chem": map[string]any{"product_id": product, "dose": 1, "ppe_confirmed": true, "phi_days": 7, "rei_hours": 12}})
		require.Equal(t, http.StatusOK, st, out)
		_, err := d.DB.Exec(ctx, `UPDATE activities SET done_at = now() - make_interval(days => $2) WHERE id=$1`, s["id"], daysAgo)
		require.NoError(t, err)
		return s["id"].(string)
	}
	sprayF1 := spray("field_id", f1["id"], 20)
	sprayOld := spray("field_id", f1["id"], 200)
	sprayF2 := spray("field_id", f2["id"], 0)

	// ---- lot inside a PHI is refused, with the reason
	st, out = call(t, app, "POST", "/v1/lots", a, map[string]any{"qty": 10, "sources": []any{map[string]any{"field_id": f2["id"]}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "phi_active", errCode(out))
	require.Contains(t, out["error"].(map[string]any)["message"], "Tracecloprid")
	st, out = call(t, app, "POST", "/v1/lots", a, map[string]any{"qty": 10})
	require.Equal(t, http.StatusUnprocessableEntity, st, "sources required")
	st, out = call(t, app, "POST", "/v1/lots", b, map[string]any{"qty": 10, "sources": []any{map[string]any{"plot_id": p1["id"]}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, "another org's plot")

	// ---- harvest activity on P1 → lot from three plants (per-plant yield)
	harvest := post(a, "/v1/activities", map[string]any{"plot_id": p1["id"], "type": harvestType, "title": "Pick P1", "status": "done"})
	lot := post(a, "/v1/lots", map[string]any{"activity_id": harvest["id"], "qty": 100, "unit": "kg", "grade": lookup("grade", "a"),
		"sources": []any{map[string]any{"plant_id": plants[0], "qty": 40}, map[string]any{"plant_id": plants[1], "qty": 35}, map[string]any{"plant_id": plants[2], "qty": 25}}})
	lotID := lot["id"].(string)
	require.Equal(t, batch["id"], lot["crop_batch_id"], "batch from the harvest/area")
	require.Equal(t, crop, lot["crop_id"])
	require.Equal(t, "in_store", lot["status"])
	require.Equal(t, 100.0, lot["qty_left"])
	require.Regexp(t, `^L\d{6}-001$`, lot["code"])
	require.Len(t, lot["sources"], 3)
	require.Equal(t, p1["id"], lot["sources"].([]any)[0].(map[string]any)["plot_id"], "ancestors derived")
	st, _ = call(t, app, "GET", "/v1/lots/"+lotID, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	// B9: lot list + a note on the lot
	st, out = call(t, app, "GET", "/v1/lots", a, nil)
	require.Equal(t, http.StatusOK, st, out)
	require.Len(t, out["items"], 1)
	st, out = call(t, app, "PATCH", "/v1/lots/"+lotID, a, map[string]any{"notes": "Cold store shelf 3", "version": lot["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "Cold store shelf 3", out["notes"])
	lot = out

	// ---- sale: 40 kg @ 50 to a buyer
	buyer := post(a, "/v1/parties", map[string]any{"kind": "buyer", "name": "Mandi Traders"})
	st, out = call(t, app, "POST", "/v1/sales", a, map[string]any{"party_id": buyer["id"], "lines": []any{map[string]any{"lot_id": lotID, "qty": 101, "price": 50}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, "cannot sell more than is left")
	require.Equal(t, 100.0, get(a, "/v1/lots/"+lotID)["qty_left"], "refused sale changed nothing")
	sale := post(a, "/v1/sales", map[string]any{"party_id": buyer["id"], "invoice_no": "INV-1", "lines": []any{map[string]any{"lot_id": lotID, "qty": 40, "price": 50}}})
	require.Equal(t, "confirmed", sale["status"])
	require.Equal(t, 2000.0, sale["total"])
	lineID := sale["lines"].([]any)[0].(map[string]any)["id"].(string)
	l := get(a, "/v1/lots/"+lotID)
	require.Equal(t, 60.0, l["qty_left"])
	require.Equal(t, "part_sold", l["status"])
	st, _ = call(t, app, "DELETE", "/v1/lots/"+lotID, a, nil)
	require.Equal(t, http.StatusConflict, st, "a sold lot is not deleted")

	// ---- milestone check: sale line → trace
	tr := get(a, "/v1/sale-lines/"+lineID+"/trace")
	require.Equal(t, lineID, tr["sale_line"].(map[string]any)["id"])
	srcs := tr["sources"].([]any)
	require.Len(t, srcs, 3)
	gotPlants := map[string]bool{}
	for _, s := range srcs {
		sm := s.(map[string]any)
		require.Equal(t, p1["id"], sm["plot_id"])
		require.Equal(t, "P1", sm["plot_name"])
		gotPlants[sm["plant_id"].(string)] = true
	}
	require.Len(t, gotPlants, 3)
	chems := tr["chemicals"].([]any)
	require.Len(t, chems, 1, "the F1 spray only: F2 is another place, the 200-day one predates the batch")
	c0 := chems[0].(map[string]any)
	require.Equal(t, sprayF1, c0["activity_id"])
	require.Equal(t, "Tracecloprid 5% EC", c0["product"])
	require.Equal(t, false, c0["within_phi"])
	require.Equal(t, time.Now().AddDate(0, 0, -13).Format("2006-01-02"), c0["safe_from"])
	require.Equal(t, harvest["id"], tr["harvest"].(map[string]any)["id"])
	require.Equal(t, "Mango 2026", tr["crop_batch"].(map[string]any)["name"])
	people := tr["people"].([]any)
	require.Len(t, people, 1)
	require.ElementsMatch(t, []any{"applied_chemical", "harvested", "recorded_lot"}, people[0].(map[string]any)["roles"])
	require.Len(t, tr["sales"], 1)
	_ = sprayOld
	_ = sprayF2
	st, _ = call(t, app, "GET", "/v1/sale-lines/"+lineID+"/trace", b, nil)
	require.Equal(t, http.StatusNotFound, st)

	// A spray recorded later inside the lot's PHI window shows up flagged.
	_ = spray("plot_id", p1["id"], 0)
	_, err = d.DB.Exec(ctx, `UPDATE activities SET done_at = now() - interval '2 days' WHERE plot_id=$1 AND chem ? 'product_id'`, p1["id"])
	require.NoError(t, err)
	tr = get(a, "/v1/lots/"+lotID+"/trace")
	require.Len(t, tr["chemicals"], 2)
	require.Equal(t, true, tr["chemicals"].([]any)[1].(map[string]any)["within_phi"])

	// ---- split 20 kg into a B-grade lot, sell 10 of it to a walk-in
	mv := post(a, "/v1/lots/"+lotID+"/moves", map[string]any{"kind": "split", "qty": 20, "grade": lookup("grade", "b")})
	child := mv["child"].(map[string]any)
	require.Equal(t, lot["code"].(string)+"-1", child["code"])
	require.Len(t, child["sources"], 3, "a split keeps its parent's places")
	require.Equal(t, 40.0, mv["lot"].(map[string]any)["qty_left"])
	st, out = call(t, app, "POST", "/v1/lots/"+lotID+"/moves", a, map[string]any{"kind": "spoil", "qty": 41})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	walkin := post(a, "/v1/sales", map[string]any{"lines": []any{map[string]any{"lot_id": child["id"], "qty": 10, "price": 30}}})
	childTrace := get(a, "/v1/sale-lines/"+walkin["lines"].([]any)[0].(map[string]any)["id"].(string)+"/trace")
	require.Len(t, childTrace["parents"], 1)
	require.Len(t, childTrace["chemicals"], 2)
	st, moves := call(t, app, "GET", "/v1/lots/"+lotID+"/moves", a, nil)
	require.Equal(t, http.StatusOK, st)
	require.Len(t, moves["items"], 2) // sale, split

	// ---- recall: by lot (parent + child) and by product
	rc := get(a, "/v1/recall?lot_id="+lotID)
	require.Len(t, rc["lots"], 2)
	require.Equal(t, 50.0, rc["in_store"]) // 40 + 10
	require.Len(t, rc["buyers"], 2)
	rc = get(a, "/v1/recall?product_id="+product+"&from="+time.Now().AddDate(0, 0, -30).Format("2006-01-02"))
	require.Len(t, rc["lots"], 2)
	rc = get(a, "/v1/recall?product_id="+product+"&from="+time.Now().AddDate(0, 0, -1).Format("2006-01-02"))
	require.Len(t, rc["lots"], 0, "today's F2 spray reached no lot")

	// ---- receivables → payment in allocated to the sale
	rv := get(a, "/v1/receivables")["items"].([]any)
	require.Len(t, rv, 2)
	st, out = call(t, app, "POST", "/v1/payments", a, map[string]any{"party_id": buyer["id"], "direction": "in", "amount": 2000,
		"allocations": []any{map[string]any{"sale_id": sale["id"], "amount": 2001}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	pay := post(a, "/v1/payments", map[string]any{"party_id": buyer["id"], "direction": "in", "amount": 2000,
		"allocations": []any{map[string]any{"sale_id": sale["id"], "amount": 2000}}})
	require.Equal(t, "paid", get(a, "/v1/sales/"+sale["id"].(string))["status"])
	require.Len(t, get(a, "/v1/receivables")["items"], 1, "only the walk-in sale is open")
	st, _ = call(t, app, "POST", "/v1/sales/"+sale["id"].(string)+"/cancel", a, nil)
	require.Equal(t, http.StatusConflict, st, "a paid sale is not cancelled")
	st, _ = call(t, app, "DELETE", "/v1/payments/"+pay["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, "confirmed", get(a, "/v1/sales/"+sale["id"].(string))["status"])

	// ---- cancel puts the quantity back
	st, out = call(t, app, "POST", "/v1/sales/"+walkin["id"].(string)+"/cancel", a, nil)
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "cancelled", out["status"])
	require.Equal(t, 20.0, get(a, "/v1/lots/"+child["id"].(string))["qty_left"])

	// ---- discount approval: an accountant's discounted sale waits; rejected → quantity back
	var ver int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT version FROM orgs WHERE code='orchard'`).Scan(&ver))
	st, out = call(t, app, "PATCH", "/v1/org/settings", a, map[string]any{"approval_enabled": true, "version": ver})
	require.Equal(t, http.StatusOK, st, out)
	post(a, "/v1/approval-rules", map[string]any{"kind": "sale_discount", "min_amount": 100})
	_, roles := call(t, app, "GET", "/v1/org/roles", a, nil)
	member := func(name, login, role string) string {
		var rid any
		for _, r := range roles["items"].([]any) {
			if r.(map[string]any)["name"] == role {
				rid = r.(map[string]any)["id"]
			}
		}
		st, out := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": name, "login": login, "role_id": rid, "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		uid := out["member"].(map[string]any)["id"].(string)
		_, err := d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
		require.NoError(t, err)
		tok, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
		require.NoError(t, err)
		return tok
	}
	_, err = d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE code='orchard')`)
	require.NoError(t, err)
	acct := member("Sunita", "sunita", "Accountant")
	worker := member("Ravi", "ravi", "Field worker")
	ds := post(acct, "/v1/sales", map[string]any{"party_id": buyer["id"], "discount": 150,
		"lines": []any{map[string]any{"lot_id": child["id"], "qty": 20, "price": 40}}})
	require.Equal(t, "pending", ds["status"])
	require.Equal(t, 650.0, ds["total"])
	require.Equal(t, 0.0, get(a, "/v1/lots/"+child["id"].(string))["qty_left"])
	st, out = call(t, app, "POST", "/v1/approvals/"+ds["approval_id"].(string)+"/decide", a, map[string]any{"decision": "reject"})
	require.Equal(t, http.StatusOK, st, out)
	require.Equal(t, "rejected", get(a, "/v1/sales/"+ds["id"].(string))["status"])
	require.Equal(t, 20.0, get(a, "/v1/lots/"+child["id"].(string))["qty_left"])

	// ---- a field worker records lots but has no sales module: 404, and no sales in the trace
	st, _ = call(t, app, "GET", "/v1/sales", worker, nil)
	require.Equal(t, http.StatusNotFound, st)
	wt := get(worker, "/v1/lots/"+lotID+"/trace")
	require.Nil(t, wt["sales"])
	st, _ = call(t, app, "GET", "/v1/recall?lot_id="+lotID, worker, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "GET", "/v1/lots/"+lotID+"/trace", b, nil)
	require.Equal(t, http.StatusNotFound, st)
}
