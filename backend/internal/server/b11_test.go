package server

// M10c-B11 e2e: scope, rules & platform. Media routes against the in-memory store (upload → PUT →
// complete → worker → ready with URLs, list, other user 404, too large 413, missing upload 400, in-use
// DELETE 409, DELETE removes every stored object).

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/insights"
	"app/internal/media"
	"app/internal/platform/storage"
)

func TestMediaStorageB11(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	mem := storage.NewMemory()
	d.Store = mem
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
	a, b := enrol("bmedia"), enrol("bmediarival")
	req := func(tok, method, path string, body map[string]any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, out)
		return out
	}
	process := func(id string) {
		t.Helper()
		p, _ := json.Marshal(map[string]string{"id": id})
		require.NoError(t, media.ProcessJob(d)(ctx, p))
	}
	csv := []byte(strings.Repeat("date,plot,kg\n2026-12-01,A1,12.5\n", 200))

	up := req(a, "POST", "/v1/media/uploads", map[string]any{"filename": "harvest.csv", "content_type": "text/csv", "size": len(csv)}, 201)
	id := up["id"].(string)
	url := up["upload_url"].(string)
	require.True(t, strings.HasPrefix(url, "memory://"), url)
	key := strings.TrimPrefix(url, "memory://")
	// complete before the bytes arrive → 400 upload_missing
	require.Equal(t, "upload_missing", errCode(req(a, "POST", "/v1/media/"+id+"/complete", nil, 400)))
	mem.PutBytes(key, csv, "text/csv")
	got := req(a, "POST", "/v1/media/"+id+"/complete", nil, 202)
	require.Equal(t, "processing", got["status"])
	process(id)
	got = req(a, "GET", "/v1/media/"+id, nil, 200)
	require.Equal(t, "ready", got["status"], got)
	require.Contains(t, got["url"], "memory://", "a short-lived URL once ready")
	require.Contains(t, got["url"], "download=harvest.csv", "documents download, never render inline")
	require.Less(t, got["stored_bytes"].(float64), float64(len(csv)), "csv is stored gzipped")
	require.False(t, mem.Has(key), "the original is dropped after compression")
	require.Len(t, req(a, "GET", "/v1/media", nil, 200)["items"], 1)
	// another user never sees it
	req(b, "GET", "/v1/media/"+id, nil, 404)
	req(b, "DELETE", "/v1/media/"+id, nil, 404)
	require.Empty(t, req(b, "GET", "/v1/media", nil, 200)["items"])
	// a file too large is refused up front and after the PUT
	d.Cfg.MediaMaxBytes = int64(len(csv))
	require.Equal(t, "file_too_large", errCode(req(a, "POST", "/v1/media/uploads",
		map[string]any{"filename": "big.csv", "content_type": "text/csv", "size": len(csv) + 1}, 413)))
	big := req(a, "POST", "/v1/media/uploads", map[string]any{"filename": "big.csv", "content_type": "text/csv", "size": 10}, 201)
	bigKey := strings.TrimPrefix(big["upload_url"].(string), "memory://")
	mem.PutBytes(bigKey, append(csv, 'x'), "text/csv")
	require.Equal(t, "file_too_large", errCode(req(a, "POST", "/v1/media/"+big["id"].(string)+"/complete", nil, 413)))
	require.False(t, mem.Has(bigKey), "the oversized upload is deleted")
	req(a, "GET", "/v1/media/"+big["id"].(string), nil, 404)

	// filed in a document → DELETE 409 in_use; the document's file has a URL
	var docType string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key='document_type' AND code='land'`).Scan(&docType))
	doc := req(a, "POST", "/v1/documents", map[string]any{"title": "Harvest sheet", "type": docType, "media_id": id}, 201)
	require.Contains(t, req(a, "GET", "/v1/documents/"+doc["id"].(string)+"/file", nil, 200)["url"], "memory://")
	require.Equal(t, "in_use", errCode(req(a, "DELETE", "/v1/media/"+id, nil, 409)))
	req(a, "DELETE", "/v1/documents/"+doc["id"].(string), nil, 204)
	require.Positive(t, mem.Len())
	req(a, "DELETE", "/v1/media/"+id, nil, 204)
	require.Zero(t, mem.Len(), "every stored object of the upload is removed")
	req(a, "GET", "/v1/media/"+id, nil, 404)

	// declaring a small size and PUTting more must not get past the plan's storage
	d.Cfg.MediaMaxBytes = 400 << 20
	sneak := req(a, "POST", "/v1/media/uploads", map[string]any{"filename": "v.csv", "content_type": "text/csv", "size": 10}, 201)
	sneakKey := strings.TrimPrefix(sneak["upload_url"].(string), "memory://")
	mem.PutBytes(sneakKey, make([]byte, 201<<20), "text/csv") // free plan: 200 MB
	require.Equal(t, "plan_limit_reached", errCode(req(a, "POST", "/v1/media/"+sneak["id"].(string)+"/complete", nil, 422)))
	require.False(t, mem.Has(sneakKey), "the over-quota upload is deleted")
	req(a, "GET", "/v1/media/"+sneak["id"].(string), nil, 404)

	// an upload never completed is swept after a day, bytes and row
	left := req(a, "POST", "/v1/media/uploads", map[string]any{"filename": "x.csv", "content_type": "text/csv", "size": 5}, 201)
	leftKey := strings.TrimPrefix(left["upload_url"].(string), "memory://")
	mem.PutBytes(leftKey, []byte("a,b"), "text/csv")
	fresh := req(a, "POST", "/v1/media/uploads", map[string]any{"filename": "y.csv", "content_type": "text/csv", "size": 5}, 201)
	_, err := d.DB.Exec(ctx, `UPDATE media SET created_at = now() - interval '2 days' WHERE id=$1`, left["id"])
	require.NoError(t, err)
	require.NoError(t, media.SweepPending(d)(ctx))
	require.False(t, mem.Has(leftKey), "abandoned bytes are deleted")
	req(a, "GET", "/v1/media/"+left["id"].(string), nil, 404)
	req(a, "GET", "/v1/media/"+fresh["id"].(string), nil, 200)
}

// Farm scope for people, attendance and sale complaints; a refund linked to its return; revoked refresh → 401
// lives in TestEndpointSweepB9.
func TestScopeRefundB11(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "bscope", "name": "Scope", "country_code": "IN",
		"region_id": state, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	a := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	req := func(tok, method, path string, body map[string]any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, out)
		return out
	}
	fieldErr := func(out map[string]any, k string) string {
		e, _ := out["error"].(map[string]any)
		fs, _ := e["fields"].(map[string]any)
		s, _ := fs[k].(string)
		return s
	}
	names := func(out map[string]any, key string) []string {
		var n []string
		for _, x := range out["items"].([]any) {
			n = append(n, x.(map[string]any)[key].(string))
		}
		return n
	}
	farmA := req(a, "POST", "/v1/farms", map[string]any{"name": "A"}, 201)
	farmB := req(a, "POST", "/v1/farms", map[string]any{"name": "B"}, 201)
	blockA := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farmA["id"], "name": "A1"}, 201)
	blockB := req(a, "POST", "/v1/blocks", map[string]any{"farm_id": farmB["id"], "name": "B1"}, 201)
	fa := req(a, "POST", "/v1/fields", map[string]any{"block_id": blockA["id"], "name": "FA"}, 201)
	fb := req(a, "POST", "/v1/fields", map[string]any{"block_id": blockB["id"], "name": "FB"}, 201)

	ravi := req(a, "POST", "/v1/people", map[string]any{"name": "Ravi", "farm_id": farmA["id"]}, 201)
	require.Equal(t, "A", ravi["farm_name"])
	sita := req(a, "POST", "/v1/people", map[string]any{"name": "Sita", "farm_id": farmB["id"]}, 201)
	req(a, "POST", "/v1/people", map[string]any{"name": "Gopal"}, 201) // org-wide
	require.Equal(t, "invalid", fieldErr(req(a, "POST", "/v1/people", map[string]any{"name": "X", "farm_id": fa["id"]}, 422), "farm_id"))
	attB := req(a, "POST", "/v1/attendance", map[string]any{"person_id": sita["id"], "status": "present"}, 200)
	req(a, "POST", "/v1/attendance", map[string]any{"person_id": ravi["id"], "status": "present"}, 200)
	buyer := req(a, "POST", "/v1/parties", map[string]any{"kind": "buyer", "name": "Mandi"}, 201)
	lotA := req(a, "POST", "/v1/lots", map[string]any{"qty": 100, "unit": "kg", "sources": []any{map[string]any{"field_id": fa["id"]}}}, 201)
	lotB := req(a, "POST", "/v1/lots", map[string]any{"qty": 100, "unit": "kg", "sources": []any{map[string]any{"field_id": fb["id"]}}}, 201)
	saleA := req(a, "POST", "/v1/sales", map[string]any{"party_id": buyer["id"], "lines": []any{map[string]any{"lot_id": lotA["id"], "qty": 10, "price": 50}}}, 201)
	saleB := req(a, "POST", "/v1/sales", map[string]any{"party_id": buyer["id"], "lines": []any{map[string]any{"lot_id": lotB["id"], "qty": 10, "price": 50}}}, 201)
	req(a, "POST", "/v1/sale-complaints", map[string]any{"sale_id": saleA["id"], "kind": "quality", "details": "A soft"}, 201)
	compB := req(a, "POST", "/v1/sale-complaints", map[string]any{"sale_id": saleB["id"], "kind": "quality", "details": "B soft"}, 201)

	// a supervisor scoped to block A1 (farm A through the block)
	perms := []any{"people.view", "people.create", "people.edit", "people.delete", "attendance.view", "attendance.create", "attendance.delete",
		"sales.view", "sales.create", "sales.edit", "sales.delete", "harvest.view", "structure.view"}
	role := req(a, "POST", "/v1/org/roles", map[string]any{"name": "Farm A boss", "permissions": perms}, 201)
	mem := req(a, "POST", "/v1/org/members", map[string]any{"name": "Sunil", "login": "sunil", "role_id": role["id"],
		"age_confirmed": true, "scope": map[string]any{"blocks": []any{blockA["id"]}}}, 201)
	m := signInFirstTime(t, app, "bscope.sunil", mem["temporary_password"].(string))

	require.Equal(t, []string{"Ravi"}, names(req(m, "GET", "/v1/people", nil, 200), "name"), "farm B and org-wide people are hidden")
	require.Len(t, req(a, "GET", "/v1/people", nil, 200)["items"], 3, "the owner sees everyone")
	req(m, "GET", "/v1/people/"+sita["id"].(string), nil, 404)
	req(m, "PATCH", "/v1/people/"+sita["id"].(string), map[string]any{"name": "Mine", "version": 1}, 404)
	req(m, "DELETE", "/v1/people/"+sita["id"].(string), nil, 404)
	require.Equal(t, "required", fieldErr(req(m, "POST", "/v1/people", map[string]any{"name": "Nobody's"}, 422), "farm_id"))
	require.Equal(t, "invalid", fieldErr(req(m, "POST", "/v1/people", map[string]any{"name": "Sneaky", "farm_id": farmB["id"]}, 422), "farm_id"))
	req(m, "POST", "/v1/people", map[string]any{"name": "Asha", "farm_id": farmA["id"]}, 201)
	require.Equal(t, "required", fieldErr(req(m, "PATCH", "/v1/people/"+ravi["id"].(string), map[string]any{"farm_id": nil, "version": 1}, 422), "farm_id"))

	require.Equal(t, []string{"Ravi"}, names(req(m, "GET", "/v1/attendance", nil, 200), "person_name"))
	require.Equal(t, "invalid", fieldErr(req(m, "POST", "/v1/attendance", map[string]any{"person_id": sita["id"], "status": "absent"}, 422), "person_id"))
	req(m, "DELETE", "/v1/attendance/"+attB["id"].(string), nil, 404)
	st, out = call(t, app, "PUT", "/v1/attendance/day", m, map[string]any{"entries": []any{map[string]any{"person_id": sita["id"], "status": "off"}}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)

	require.Equal(t, []string{"A soft"}, names(req(m, "GET", "/v1/sale-complaints", nil, 200), "details"))
	req(m, "PATCH", "/v1/sale-complaints/"+compB["id"].(string), map[string]any{"status": "resolved", "version": 1}, 404)
	req(m, "DELETE", "/v1/sale-complaints/"+compB["id"].(string), nil, 404)
	require.Equal(t, "invalid", fieldErr(req(m, "POST", "/v1/sale-complaints", map[string]any{"sale_id": saleB["id"], "kind": "late"}, 422), "sale_id"))
	req(m, "POST", "/v1/sale-complaints", map[string]any{"sale_id": saleA["id"], "kind": "late"}, 201)
	require.Len(t, req(a, "GET", "/v1/sale-complaints?filter[status]=open", nil, 200)["items"], 3, "untouched by the scoped member")

	// ---- refund: sale A (500) paid in full; a return credited 200 needs `refund`, which posts an outgoing
	// payment linked to the return and lowers paid; the refund is locked
	pay := req(a, "POST", "/v1/payments", map[string]any{"party_id": buyer["id"], "direction": "in", "amount": 500, "method": "cash",
		"allocations": []any{map[string]any{"sale_id": saleA["id"], "amount": 500}}}, 201)
	require.NotEmpty(t, pay["id"])
	saleID := saleA["id"].(string)
	line := saleA["lines"].([]any)[0].(map[string]any)["id"]
	require.Equal(t, "paid", req(a, "GET", "/v1/sales/"+saleID, nil, 200)["status"])
	require.Equal(t, "over_owed", fieldErr(req(a, "POST", "/v1/sales/"+saleID+"/returns", map[string]any{"sale_line_id": line, "qty": 4, "credit": 200}, 422), "credit"))
	require.Equal(t, "invalid", fieldErr(req(a, "POST", "/v1/sales/"+saleID+"/returns",
		map[string]any{"sale_line_id": line, "qty": 4, "credit": 200, "refund": map[string]any{"method": "gold"}}, 422), "refund.method"))
	sale := req(a, "POST", "/v1/sales/"+saleID+"/returns", map[string]any{"sale_line_id": line, "qty": 4, "credit": 200,
		"refund": map[string]any{"method": "upi", "ref": "UPI-77"}}, 201)
	require.Equal(t, 300.0, sale["total"])
	require.Equal(t, 300.0, sale["paid"])
	require.Equal(t, "paid", sale["status"])
	ret := sale["returns"].([]any)[0].(map[string]any)
	require.Equal(t, 200.0, ret["refund"])
	outs := req(a, "GET", "/v1/payments?filter[direction]=out", nil, 200)["items"].([]any)
	require.Len(t, outs, 1)
	refund := outs[0].(map[string]any)
	require.Equal(t, 200.0, refund["amount"])
	require.Equal(t, ret["id"], refund["sale_return_id"])
	require.Equal(t, "UPI-77", refund["ref"])
	require.Equal(t, "refund_locked", errCode(req(a, "PATCH", "/v1/payments/"+refund["id"].(string), map[string]any{"amount": 1, "version": refund["version"]}, 409)))
	require.Equal(t, "refund_locked", errCode(req(a, "DELETE", "/v1/payments/"+refund["id"].(string), nil, 409)))
	// a partly paid sale: credit 150 on 300 owed 0 + … sale B is unpaid (owed 500): no refund even when asked
	lineB := saleB["lines"].([]any)[0].(map[string]any)["id"]
	sb := req(a, "POST", "/v1/sales/"+saleB["id"].(string)+"/returns", map[string]any{"sale_line_id": lineB, "qty": 1, "credit": 50,
		"refund": map[string]any{"method": "cash"}}, 201)
	require.Equal(t, 0.0, sb["returns"].([]any)[0].(map[string]any)["refund"])
	require.Len(t, req(a, "GET", "/v1/payments?filter[direction]=out", nil, 200)["items"], 1)
	// a walk-in sale has no one to refund
	walk := req(a, "POST", "/v1/sales", map[string]any{"lines": []any{map[string]any{"lot_id": lotA["id"], "qty": 1, "price": 50}}}, 201)
	req(a, "POST", "/v1/payments", map[string]any{"party_id": buyer["id"], "direction": "in", "amount": 1}, 201)
	_, err := d.DB.Exec(ctx, `UPDATE sales SET paid=total, status='paid' WHERE id=$1`, walk["id"])
	require.NoError(t, err)
	require.Equal(t, "no_party", fieldErr(req(a, "POST", "/v1/sales/"+walk["id"].(string)+"/returns", map[string]any{
		"sale_line_id": walk["lines"].([]any)[0].(map[string]any)["id"], "qty": 1, "credit": 50, "refund": map[string]any{}}, 422), "refund"))
}

// New alert rules: disease on one plant in ≥ 3 seasons; a batch's yield per acre below the same crop + variety.
func TestRulesB11(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "brules", "name": "Rules", "country_code": "IN",
		"region_id": state, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	a := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	req := func(method, path string, body map[string]any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, a, body)
		require.Equal(t, want, st, out)
		return out
	}
	farm := req("POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	block := req("POST", "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B"}, 201)
	field := req("POST", "/v1/fields", map[string]any{"block_id": block["id"], "name": "F"}, 201)
	plot := req("POST", "/v1/plots", map[string]any{"field_id": field["id"], "name": "P1"}, 201)
	req("POST", "/v1/plots/"+plot["id"].(string)+"/grid", map[string]any{"rows": 1, "per_row": 2}, 201)
	var org, sick, well string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT org_id::text FROM farms WHERE id=$1`, farm["id"]).Scan(&org))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT (array_agg(id::text ORDER BY pos_no))[1], (array_agg(id::text ORDER BY pos_no))[2] FROM plants WHERE plot_id=$1`,
		plot["id"]).Scan(&sick, &well))
	y := time.Now().Year()
	for i, p := range []string{sick, sick, sick, well, well} {
		year := []int{y, y - 1, y - 3, y, y - 1}[i]
		_, err := d.DB.Exec(ctx, `INSERT INTO observations(org_id, farm_id, block_id, field_id, plot_id, plant_id, date, kind)
			SELECT org_id, farm_id, block_id, field_id, plot_id, id, make_date($2, 6, 1), 'disease' FROM plants WHERE id=$1`, p, year)
		require.NoError(t, err)
	}
	// five closed batches of one crop + variety this year; one far below the others
	var crop, variety string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind='crop' AND status='approved' ORDER BY name LIMIT 1`).Scan(&crop))
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO catalog_items(kind, name, status, parent_id) VALUES ('variety', 'Test variety', 'approved', $1) RETURNING id::text`, crop).Scan(&variety))
	var low string
	for i, v := range []float64{1000, 1100, 950, 1050, 600} {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO crop_batches(org_id, farm_id, crop_id, variety_id, year, name, status, start_date)
			VALUES ($1,$2,$3,$4,$5,$6,'closed',make_date($5,1,1)) RETURNING id::text`, org, farm["id"], crop, variety, y, "Batch "+string(rune('A'+i))).Scan(&id))
		_, err := d.DB.Exec(ctx, `INSERT INTO metric_facts(org_id, period, period_key, level, entity_id, key, value) VALUES ($1,'year',$2,'batch',$3,'yield_per_acre',$4)`,
			org, strconv.Itoa(y), id, v)
		require.NoError(t, err)
		low = id
	}
	// a fertiliser whose label says at most 10 kg/acre, spread at 50 kg on a one-acre field (no peers needed)
	var fert, cat, act string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO catalog_items(kind, name, status, attrs) VALUES ('fertilizer', 'Label NPK', 'approved',
		'{"dose_max": 10, "dose_unit": "kg/acre"}') RETURNING id::text`).Scan(&cat))
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO items(org_id, name, category, catalog_id, unit)
		SELECT $1, 'Label NPK', id, $2, 'kg' FROM lookup_values WHERE list_key='item_category' AND code='fertilizer' RETURNING id::text`, org, cat).Scan(&fert))
	_, err := d.DB.Exec(ctx, `UPDATE fields SET area_m2=4046.8564224 WHERE id=$1`, field["id"])
	require.NoError(t, err)
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO activities(org_id, farm_id, block_id, field_id, type, status, done_at, crop_batch_id)
		SELECT f.org_id, f.farm_id, f.block_id, f.id, lv.id, 'done', now() - interval '1 day', $2 FROM fields f, lookup_values lv
		WHERE f.id=$1 AND lv.list_key='activity_type' AND lv.code='weeding' RETURNING id::text`, field["id"], low).Scan(&act))
	_, err = d.DB.Exec(ctx, `INSERT INTO activity_inputs(org_id, activity_id, item_id, qty) VALUES ($1,$2,$3,50)`, org, act, fert)
	require.NoError(t, err)

	require.NoError(t, insights.RunAlerts(ctx, d.DB, uuid.MustParse(org)))
	byRule := map[string][]map[string]any{}
	for _, x := range req("GET", "/v1/alerts", nil, 200)["items"].([]any) {
		m := x.(map[string]any)
		byRule[m["rule"].(string)] = append(byRule[m["rule"].(string)], m)
	}
	require.Len(t, byRule["repeat_disease"], 1, byRule)
	require.Equal(t, sick, byRule["repeat_disease"][0]["entity_id"])
	require.Contains(t, byRule["repeat_disease"][0]["title"], "3 seasons")
	require.Len(t, byRule["yield_below_peers"], 1, byRule)
	require.Equal(t, low, byRule["yield_below_peers"][0]["entity_id"])
	require.Len(t, byRule["input_overuse"], 1, byRule)
	require.Equal(t, act, byRule["input_overuse"][0]["entity_id"])
	require.Contains(t, byRule["input_overuse"][0]["title"], "above the label's 10")
}
