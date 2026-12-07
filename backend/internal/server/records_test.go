package server

// M9 e2e: documents vault + attachments, knowledge/SOPs/training, cover plans + absences, waste, ecology,
// certifications/inspections, risks/incidents. Milestone check: an absence reassigns the member's open tasks
// due inside it to the first available backup of their cover plan (skipping a backup who is away too), leaves
// other tasks alone, and removing the absence gives the tasks back. Also: expiring document/certificate alert,
// media in use cannot be deleted, no photos on people, loss hidden without see_money, other org 404, a role
// without cover gets 404.

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRecordsFlow(t *testing.T) {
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
	a, b := enrol("records"), enrol("rivalrecords")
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
	_, err := d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE code='records')`)
	require.NoError(t, err)
	_, roles := call(t, app, "GET", "/v1/org/roles", a, nil)
	roleID := func(name string) any {
		for _, r := range roles["items"].([]any) {
			if r.(map[string]any)["name"] == name {
				return r.(map[string]any)["id"]
			}
		}
		t.Fatalf("role %s", name)
		return nil
	}
	member := func(name, login, role string) (string, string) {
		st, out := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": name, "login": login, "role_id": roleID(role), "age_confirmed": true})
		require.Equal(t, http.StatusCreated, st, out)
		uid := out["member"].(map[string]any)["id"].(string)
		_, err := d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
		require.NoError(t, err)
		tok, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
		require.NoError(t, err)
		return tok, uid
	}
	worker, ravi := member("Ravi", "ravi", "Field worker")
	sup, sita := member("Sita", "sita", "Supervisor")
	_, mohan := member("Mohan", "mohan", "Supervisor")
	viewer, _ := member("Vik", "vik", "Viewer")

	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	field := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"})
	ist := time.FixedZone("IST", 5*3600+1800)
	day := func(n int) time.Time {
		y, m, dd := time.Now().In(ist).AddDate(0, 0, n).Date()
		return time.Date(y, m, dd, 0, 0, 0, 0, ist)
	}
	date := func(n int) string { return day(n).Format("2006-01-02") }
	task := func(title string, dueDay int, hour int) string {
		out := post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "weeding"), "title": title,
			"assignee_id": ravi, "due_at": day(dueDay).Add(time.Duration(hour) * time.Hour).Format(time.RFC3339)})
		return out["id"].(string)
	}
	assignee := func(id string) string {
		var u string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT assignee_id::text FROM activities WHERE id=$1`, id).Scan(&u))
		return u
	}
	in1 := task("Weed row 1", 3, 7)   // inside the absence, early morning IST
	in2 := task("Weed row 2", 5, 23)  // last day, late evening IST (next day in UTC is still inside by local day)
	out1 := task("Weed row 3", 6, 7)  // after the absence
	done := task("Weed row 4", 4, 10) // inside but done
	st, out := call(t, app, "PATCH", "/v1/activities/"+done, a, map[string]any{"status": "done", "version": 1})
	require.Equal(t, http.StatusOK, st, out)

	// ---- cover plan: Ravi → Mohan, then Sita; Mohan is away on day 4
	st, out = call(t, app, "POST", "/v1/cover-plans", a, map[string]any{"user_id": ravi, "backups": []any{ravi}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "POST", "/v1/cover-plans", a, map[string]any{"backups": []any{mohan}})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	plan := post(a, "/v1/cover-plans", map[string]any{"user_id": ravi, "backups": []any{mohan, sita}, "duties": "Weeding, irrigation rounds",
		"handover_notes": "Pump key in the store"})
	require.Equal(t, []any{"Mohan", "Sita"}, plan["backup_names"])
	st, _ = call(t, app, "POST", "/v1/cover-plans", a, map[string]any{"user_id": ravi})
	require.Equal(t, http.StatusConflict, st, "one plan per member")
	mohanAway := post(a, "/v1/absences", map[string]any{"user_id": mohan, "from_date": date(4), "to_date": date(4), "reason": lookup("absence_reason", "leave")})
	require.Nil(t, mohanAway["cover_user_id"], "Mohan has no cover plan")

	st, out = call(t, app, "POST", "/v1/absences", a, map[string]any{"user_id": ravi, "from_date": date(5), "to_date": date(3)})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "before_start", errFields(out)["to_date"])

	// ---- milestone check: absence days 3–5 moves the two open tasks inside it to Sita
	abs := post(a, "/v1/absences", map[string]any{"user_id": ravi, "from_date": date(3), "to_date": date(5), "reason": lookup("absence_reason", "sick")})
	require.Equal(t, sita, abs["cover_user_id"])
	require.Equal(t, "Sita", abs["cover_name"])
	require.Equal(t, 2.0, abs["reassigned"])
	require.Equal(t, sita, assignee(in1))
	require.Equal(t, sita, assignee(in2))
	require.Equal(t, ravi, assignee(out1))
	require.Equal(t, ravi, assignee(done))
	var covered string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT covered_user_id::text FROM activities WHERE id=$1`, in1).Scan(&covered))
	require.Equal(t, ravi, covered)
	var hist int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE entity='activities' AND entity_id=$1 AND op='update'`, in1).Scan(&hist))
	require.Equal(t, 1, hist)
	// the cover person sees them in their own list
	mine := get(sup, "/v1/activities?filter[assignee_id]="+sita)["items"].([]any)
	require.Len(t, mine, 2)

	// ---- shortening the absence to day 3 gives row 2 back
	abs2 := callOK(t, app, "PATCH", "/v1/absences/"+abs["id"].(string), a, map[string]any{"to_date": date(3), "version": abs["version"]})
	require.Equal(t, 1.0, abs2["reassigned"])
	require.Equal(t, sita, assignee(in1))
	require.Equal(t, ravi, assignee(in2))
	st, _ = call(t, app, "PATCH", "/v1/absences/"+abs["id"].(string), a, map[string]any{"user_id": sita, "version": abs2["version"]})
	require.Equal(t, http.StatusUnprocessableEntity, st)

	// ---- removing the absence gives everything back
	st, _ = call(t, app, "DELETE", "/v1/absences/"+abs["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	require.Equal(t, ravi, assignee(in1))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM activities WHERE cover_absence_id IS NOT NULL OR covered_user_id IS NOT NULL`).Scan(&hist))
	require.Equal(t, 0, hist)

	// ---- explicit cover who is away is refused; role plan used when the member has none
	st, out = call(t, app, "POST", "/v1/absences", a, map[string]any{"user_id": ravi, "from_date": date(4), "to_date": date(4), "cover_user_id": mohan})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "away", errFields(out)["cover_user_id"])
	st, _ = call(t, app, "DELETE", "/v1/cover-plans/"+plan["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	post(a, "/v1/cover-plans", map[string]any{"role_id": roleID("Field worker"), "backups": []any{mohan}})
	abs3 := post(a, "/v1/absences", map[string]any{"user_id": ravi, "from_date": date(3), "to_date": date(3)})
	require.Equal(t, mohan, abs3["cover_user_id"])
	require.Equal(t, mohan, assignee(in1))

	// ---- directory: a Supervisor (cover.create, no members.view) can pick people for absences (TODO 29)
	st, _ = call(t, app, "GET", "/v1/org/members", sup, nil)
	require.Equal(t, http.StatusNotFound, st)
	dir := get(sup, "/v1/org/directory")
	names := []any{}
	for _, x := range dir["items"].([]any) {
		names = append(names, x.(map[string]any)["name"])
		require.NotContains(t, x, "username")
	}
	require.Subset(t, names, []any{"Ravi", "Sita", "Mohan", "Vik"})
	st, _ = call(t, app, "GET", "/v1/org/directory", worker, nil)
	require.Equal(t, http.StatusNotFound, st)
	_, bdir := call(t, app, "GET", "/v1/org/directory", b, nil)
	for _, x := range bdir["items"].([]any) {
		require.NotEqual(t, "Ravi", x.(map[string]any)["name"], "another org's members")
	}

	// ---- permissions: Field worker has no cover module; other org 404
	st, _ = call(t, app, "GET", "/v1/absences", worker, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "GET", "/v1/absences/"+abs3["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "POST", "/v1/absences", b, map[string]any{"user_id": ravi, "from_date": date(1), "to_date": date(1)})
	require.Equal(t, http.StatusUnprocessableEntity, st, "another org's member")

	// ---- documents vault: file uploaded by the owner, expiring → alert; media in use cannot be deleted
	var ownerID string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT m.user_id::text FROM memberships m JOIN orgs o ON o.id=m.org_id JOIN roles r ON r.id=m.role_id
		WHERE o.code='records' AND r.is_owner`).Scan(&ownerID))
	newMedia := func(owner, name, ctype, kind string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO media(owner_id, kind, status, original_name, content_type, size_bytes, storage_key)
			VALUES ($1,$2,'ready',$3,$4,100,'test/'||gen_random_uuid()) RETURNING id::text`, owner, kind, name, ctype).Scan(&id))
		return id
	}
	pdf := newMedia(ownerID, "7-12 extract.pdf", "application/pdf", "document")
	st, out = call(t, app, "POST", "/v1/documents", a, map[string]any{"title": "7/12", "type": lookup("document_type", "land"), "media_id": newMedia(sita, "x.pdf", "application/pdf", "document")})
	require.Equal(t, http.StatusUnprocessableEntity, st, "someone else's upload")
	doc := post(a, "/v1/documents", map[string]any{"title": "Land record 7/12", "type": lookup("document_type", "land"), "media_id": pdf,
		"tags": []any{"land", "survey 41", "land"}, "issued_on": date(-300), "expires_on": date(10)})
	require.Equal(t, []any{"land", "survey 41"}, doc["tags"])
	require.Equal(t, "7-12 extract.pdf", doc["file"].(map[string]any)["name"])
	require.Len(t, get(sup, "/v1/documents?q=land")["items"], 1)
	require.Len(t, get(sup, "/v1/documents?filter[tags]=survey%2041")["items"], 1)
	file := get(viewer, "/v1/documents/"+doc["id"].(string)+"/file")
	require.Equal(t, "7-12 extract.pdf", file["original_name"]) // URL needs object storage (absent in API tests)
	// (DELETE /v1/media/:id → 409 in_use while filed: media routes need object storage, absent in API tests)
	cert := post(a, "/v1/certifications", map[string]any{"type": lookup("cert_type", "organic"), "number": "NPOP-123", "valid_to": date(-1)})
	st, _ = call(t, app, "POST", "/v1/certifications", a, map[string]any{"type": lookup("cert_type", "gap"), "valid_from": date(5), "valid_to": date(1)})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	st, out = call(t, app, "POST", "/v1/insights/recompute", a, nil)
	require.Equal(t, http.StatusOK, st, out)
	alerts := get(a, "/v1/alerts")["items"].([]any)
	rules := map[string]bool{}
	for _, x := range alerts {
		al := x.(map[string]any)
		if al["rule"] == "expiring" {
			rules[al["entity"].(string)] = true
		}
	}
	require.Equal(t, map[string]bool{"documents": true, "certifications": true}, rules)

	// ---- inspection with a corrective task
	corr := post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "corrective"), "title": "Fix store labels"})
	insp := post(a, "/v1/inspections", map[string]any{"certification_id": cert["id"], "authority": "Certifier", "findings": "Labels missing",
		"corrective_ids": []any{corr["id"]}})
	require.Equal(t, 1.0, insp["corrective_open"])
	st, _ = call(t, app, "POST", "/v1/inspections", b, map[string]any{"corrective_ids": []any{corr["id"]}})
	require.Equal(t, http.StatusUnprocessableEntity, st)

	// ---- attachments: a photo on an incident, never on a person
	inc := post(a, "/v1/incidents", map[string]any{"kind": "fire", "severity": "high", "field_id": field["id"], "description": "Dry grass fire",
		"loss": 12000, "actions": "Cleared a fire break"})
	require.Equal(t, farm["id"], inc["farm_id"])
	require.Equal(t, 12000.0, inc["loss"])
	photo := newMedia(ownerID, "fire.jpg", "image/jpeg", "image")
	post(a, "/v1/attachments", map[string]any{"entity": "incidents", "entity_id": inc["id"], "media_id": photo})
	post(a, "/v1/attachments", map[string]any{"entity": "incidents", "entity_id": inc["id"], "document_id": doc["id"], "caption": "Land record"})
	att := get(viewer, "/v1/attachments?entity=incidents&entity_id="+inc["id"].(string))["items"].([]any)
	require.Len(t, att, 2)
	person := post(a, "/v1/people", map[string]any{"name": "Ramesh", "type": "daily"})
	st, out = call(t, app, "POST", "/v1/attachments", a, map[string]any{"entity": "people", "entity_id": person["id"], "media_id": newMedia(ownerID, "r.jpg", "image/jpeg", "image")})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "no_person_photos", errFields(out)["media_id"])
	st, _ = call(t, app, "GET", "/v1/attachments?entity=incidents&entity_id="+inc["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	// viewer (no see_money) does not see the loss
	vi := get(viewer, "/v1/incidents/"+inc["id"].(string))
	require.NotContains(t, vi, "loss")
	require.Equal(t, "Dry grass fire", vi["description"])

	// ---- knowledge + training + SOP on a task
	sop := post(a, "/v1/knowledge", map[string]any{"kind": "sop", "title": "Spray safety", "body": "# PPE\nGloves, mask, boots.",
		"activity_types": []any{lookup("activity_type", "weeding")}, "doc_ids": []any{doc["id"]}})
	require.Len(t, get(worker, "/v1/knowledge?q=gloves")["items"], 1)
	post(a, "/v1/training-records", map[string]any{"person_id": person["id"], "knowledge_id": sop["id"], "trainer": "Sita"})
	withSOP := post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "weeding"), "sop_id": sop["id"]})
	require.Equal(t, sop["id"], withSOP["sop_id"])
	st, _ = call(t, app, "POST", "/v1/activities", b, map[string]any{"type": lookup("activity_type", "weeding"), "sop_id": sop["id"]})
	require.Equal(t, http.StatusUnprocessableEntity, st)

	// ---- waste (burning flagged), ecology, risk
	w := post(sup, "/v1/waste-records", map[string]any{"stream": lookup("waste_stream", "crop_residue"), "qty": 2, "unit": "t",
		"method": lookup("waste_method", "burn"), "farm_id": farm["id"]})
	require.Equal(t, true, w["flagged"])
	st, _ = call(t, app, "POST", "/v1/waste-records", sup, map[string]any{"stream": lookup("waste_stream", "plastic"), "qty": 2, "unit": "bags",
		"method": lookup("waste_method", "recycle")})
	require.Equal(t, http.StatusUnprocessableEntity, st, "unknown unit")
	post(sup, "/v1/ecology-records", map[string]any{"kind": "beehive", "count": 4, "farm_id": farm["id"]})
	require.Len(t, get(a, "/v1/ecology-records?filter[kind]=beehive")["items"], 1)
	risk := post(a, "/v1/risks", map[string]any{"description": "Borewell pump failure in summer", "probability": 3, "impact": 4, "owner_id": sita})
	require.Equal(t, 12.0, risk["score"])
	st, _ = call(t, app, "POST", "/v1/risks", a, map[string]any{"description": "x", "probability": 9})
	require.Equal(t, http.StatusUnprocessableEntity, st)

	// ---- global search finds the document; export carries the absence
	hits := get(viewer, "/v1/search?q=Land%20rec")["items"].([]any)
	require.NotEmpty(t, hits)
	exp := get(worker, "/v1/me/export")
	require.Len(t, exp["absences"], 1)
}

func callOK(t *testing.T, app *fiber.App, method, path, tok string, body map[string]any) map[string]any {
	t.Helper()
	st, out := call(t, app, method, path, tok, body)
	require.Equal(t, http.StatusOK, st, out)
	return out
}

func errFields(body map[string]any) map[string]any {
	e, _ := body["error"].(map[string]any)
	f, _ := e["fields"].(map[string]any)
	return f
}
