package server

// M10c-B6 e2e: tasks created/assigned during an absence go to the cover (trigger), field workers attach photos to
// their own observations without documents.*, weather → incident suggestions, structured inspection findings,
// plant page (timeline + yield by season) and plot plant-stats; other org 404.

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestFarmWorkB6(t *testing.T) {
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
	a, b := enrol("bsix"), enrol("bsixrival")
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
	_, err := d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE code='bsix')`)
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
	_, mohan := member("Mohan", "mohan", "Supervisor")

	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	field := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"})
	ist := time.FixedZone("IST", 5*3600+1800)
	day := func(n int) time.Time {
		y, m, dd := time.Now().In(ist).AddDate(0, 0, n).Date()
		return time.Date(y, m, dd, 10, 0, 0, 0, ist)
	}
	date := func(n int) string { return day(n).Format("2006-01-02") }
	assignee := func(id any) (string, *string) {
		var u string
		var abs *string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT assignee_id::text, cover_absence_id::text FROM activities WHERE id=$1`, id).Scan(&u, &abs))
		return u, abs
	}

	// ---- absence first, tasks after: new tasks inside the absence go to the cover (TODO 29)
	// the cover has a phone: trigger-moved tasks queue one push per absence (M10c-B11)
	_, err = d.DB.Exec(ctx, `INSERT INTO push_devices(user_id, token, platform) VALUES ($1, 'cover-phone-token-0123456789', 'android')`, mohan)
	require.NoError(t, err)
	abs := post(a, "/v1/absences", map[string]any{"user_id": ravi, "from_date": date(3), "to_date": date(5), "cover_user_id": mohan})
	inside := post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "weeding"), "title": "Weed",
		"assignee_id": ravi, "due_at": day(4).Format(time.RFC3339)})
	u, link := assignee(inside["id"])
	require.Equal(t, mohan, u, "created during the absence → cover")
	require.NotNil(t, link)
	after := post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "weeding"), "title": "Weed later",
		"assignee_id": ravi, "due_at": day(8).Format(time.RFC3339)})
	u, _ = assignee(after["id"])
	require.Equal(t, ravi, u, "after the absence → stays")
	// moving the due date into the absence re-routes it
	st, out := call(t, app, "PATCH", "/v1/activities/"+after["id"].(string), a, map[string]any{"due_at": day(5).Format(time.RFC3339), "version": after["version"]})
	require.Equal(t, http.StatusOK, st, out)
	u, _ = assignee(after["id"])
	require.Equal(t, mohan, u)
	// a schedule generating a task for Ravi inside the absence (schedules job path)
	_, err = d.DB.Exec(ctx, `INSERT INTO activities(org_id, farm_id, field_id, type, title, assignee_id, due_at)
		SELECT org_id, farm_id, id, $2, 'Scheduled', $3, $4 FROM fields WHERE id=$1`, field["id"], lookup("activity_type", "weeding"), ravi, day(3))
	require.NoError(t, err)
	var sched string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT assignee_id::text FROM activities WHERE title='Scheduled'`).Scan(&sched))
	require.Equal(t, mohan, sched)
	// three tasks moved by the trigger: counted on the absence; one queued push for the cover (no names)
	var moved, pushes int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT reassigned FROM absences WHERE id=$1`, abs["id"]).Scan(&moved))
	require.Equal(t, 3, moved)
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind='push.send' AND status='queued'
		AND payload->'msg'->'data'->>'absence_id'=$1 AND payload->'users'->>0=$2 AND payload->>'kind'='tasks'`, abs["id"], mohan).Scan(&pushes))
	require.Equal(t, 1, pushes)
	st, got := call(t, app, "GET", "/v1/absences/"+abs["id"].(string), a, nil)
	require.Equal(t, http.StatusOK, st)
	require.Equal(t, 3.0, got["reassigned"])
	// deleting the absence gives every covered open task back
	st, _ = call(t, app, "DELETE", "/v1/absences/"+abs["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	u, link = assignee(inside["id"])
	require.Equal(t, ravi, u)
	require.Nil(t, link)
	u, _ = assignee(after["id"])
	require.Equal(t, ravi, u, "given back, and the trigger does not move it again")

	// ---- observation photo by a field worker (no documents.*)
	obs := post(worker, "/v1/observations", map[string]any{"field_id": field["id"], "kind": "pest", "severity": 2})
	var photo string
	require.NoError(t, d.DB.QueryRow(ctx, `INSERT INTO media(owner_id, kind, status, original_name, content_type, size_bytes, storage_key)
		VALUES ($1,'image','ready','leaf.jpg','image/jpeg',10,'k/leaf') RETURNING id::text`, ravi).Scan(&photo))
	att := post(worker, "/v1/attachments", map[string]any{"entity": "observations", "entity_id": obs["id"], "media_id": photo, "caption": "Leaf"})
	list := get(worker, "/v1/attachments?entity=observations&entity_id="+obs["id"].(string))
	require.Len(t, list["items"], 1)
	// but not on a record type whose module the worker cannot write, and not documents
	inc := post(a, "/v1/incidents", map[string]any{"date": date(0), "kind": "theft"})
	st, _ = call(t, app, "GET", "/v1/attachments?entity=incidents&entity_id="+inc["id"].(string), worker, nil)
	require.Equal(t, http.StatusUnprocessableEntity, st, "no risks.view → entity invalid")
	st, _ = call(t, app, "GET", "/v1/documents", worker, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "DELETE", "/v1/attachments/"+att["id"].(string), worker, nil)
	require.Equal(t, http.StatusForbidden, st, "deleting an observation photo needs observations.edit")
	st, _ = call(t, app, "DELETE", "/v1/attachments/"+att["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	st, _ = call(t, app, "GET", "/v1/attachments?entity=observations&entity_id="+obs["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st, "other org")

	// ---- weather → incident suggestions
	post(a, "/v1/weather", map[string]any{"farm_id": farm["id"], "date": date(-2), "rain_mm": 120})
	post(a, "/v1/weather", map[string]any{"farm_id": farm["id"], "date": date(-1), "rain_mm": 3, "tmax": 31})
	sug := get(a, "/v1/incident-suggestions?days=7")["items"].([]any)
	require.Len(t, sug, 1)
	s0 := sug[0].(map[string]any)
	require.Equal(t, "flood", s0["kind"])
	require.Equal(t, []any{"heavy_rain"}, s0["reasons"])
	post(a, "/v1/incidents", map[string]any{"farm_id": farm["id"], "date": date(-2), "kind": "flood", "severity": "medium"})
	require.Empty(t, get(a, "/v1/incident-suggestions?days=7")["items"], "recorded → no longer suggested")
	st, _ = call(t, app, "GET", "/v1/incident-suggestions", worker, nil)
	require.Equal(t, http.StatusForbidden, st)
	require.Empty(t, get(b, "/v1/incident-suggestions")["items"])

	// ---- structured inspection findings
	insp := post(a, "/v1/inspections", map[string]any{"date": date(0), "authority": "Certifier"})
	fix := post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "weeding"), "title": "Fix store labels"})
	fd := post(a, "/v1/inspection-findings", map[string]any{"inspection_id": insp["id"], "clause": "CB 7.2", "severity": "major",
		"description": "Chemical store not labelled", "due_date": date(7), "corrective_id": fix["id"]})
	require.Equal(t, "todo", fd["corrective_status"])
	st, out = call(t, app, "POST", "/v1/inspection-findings", a, map[string]any{"inspection_id": insp["id"], "description": "x", "severity": "huge"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	fl := get(a, "/v1/inspection-findings?filter[inspection_id]="+insp["id"].(string))
	require.Len(t, fl["items"], 1)
	st, _ = call(t, app, "GET", "/v1/inspection-findings/"+fd["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "POST", "/v1/inspection-findings", b, map[string]any{"inspection_id": insp["id"], "description": "x"})
	require.Equal(t, http.StatusUnprocessableEntity, st, "another org's inspection")
	exp := get(a, "/v1/me/export")
	require.Contains(t, exp, "inspection_findings_recorded")

	// ---- plant page + plant stats
	plot := post(a, "/v1/plots", map[string]any{"field_id": field["id"], "name": "P1"})
	st, out = call(t, app, "POST", "/v1/plots/"+plot["id"].(string)+"/grid", a, map[string]any{"rows": 1, "per_row": 3})
	require.Equal(t, http.StatusCreated, st, out)
	var plant, crop string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind='crop' AND status='approved' LIMIT 1`).Scan(&crop))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM plants WHERE plot_id=$1 ORDER BY pos_no LIMIT 1`, plot["id"]).Scan(&plant))
	batch := post(a, "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": crop, "season": lookup("season", "kharif"),
		"year": time.Now().Year(), "name": "Mango 26"})
	post(a, "/v1/lots", map[string]any{"qty": 40, "unit": "kg", "crop_batch_id": batch["id"], "sources": []any{map[string]any{"plant_id": plant, "qty": 40}}})
	done := post(a, "/v1/activities", map[string]any{"plant_id": plant, "type": lookup("activity_type", "weeding"), "status": "done"})
	post(a, "/v1/observations", map[string]any{"plant_id": plant, "kind": "disease", "severity": 1})
	pg := get(a, "/v1/insights/plants/"+plant)
	kinds := map[string]bool{}
	for _, e := range pg["timeline"].([]any) {
		kinds[e.(map[string]any)["kind"].(string)] = true
	}
	require.Equal(t, map[string]bool{"activity": true, "observation": true, "harvest": true}, kinds)
	seasons := pg["seasons"].([]any)
	require.Len(t, seasons, 1)
	require.Contains(t, seasons[0].(map[string]any)["season"], "-kharif")
	require.InDelta(t, 40.0, seasons[0].(map[string]any)["kg"], 0.001)
	_ = done
	ps := get(a, "/v1/plots/"+plot["id"].(string)+"/plant-stats")
	require.Equal(t, []any{plant}, ps["ids"])
	require.InDelta(t, 40.0, ps["yield_kg"].([]any)[0], 0.001)
	require.EqualValues(t, 0, ps["days_since_done"].([]any)[0])
	st, _ = call(t, app, "GET", "/v1/insights/plants/"+plant, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "GET", "/v1/plots/"+plot["id"].(string)+"/plant-stats", b, nil)
	require.Equal(t, http.StatusNotFound, st)
	// the field worker (visibility=assigned) sees only their own tasks/observations; harvest.view shows the lot
	wp := get(worker, "/v1/insights/plants/"+plant)
	require.Len(t, wp["timeline"], 1)
	require.Equal(t, "harvest", wp["timeline"].([]any)[0].(map[string]any)["kind"])
	_ = mohan
}
