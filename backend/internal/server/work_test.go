package server

// M3 e2e: crop batch + areas + stage log; activity created offline (client id +
// Idempotency-Key) syncs exactly once on replay; derived crop batch; status → done sets
// done_at; overdue task appears in Today for the assignee and their manager; schedule
// generates occurrences idempotently; observation with catalogue pest; assigned-only
// worker sees only their tasks and cannot assign others; other org → 404; work sync.

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func callIdem(t *testing.T, app *fiber.App, path, bearer, key string, body any) (int, map[string]any, bool) {
	t.Helper()
	b, _ := json.Marshal(body)
	hit(app, "POST", path)
	req := httptest.NewRequest("POST", path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Client", "mobile")
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Idempotency-Key", key)
	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out, resp.Header.Get("Idempotent-Replay") == "true"
}

func TestWorkFlow(t *testing.T) {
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
	a, b := enrol("mangoes"), enrol("rivalfarm")
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	_, err := d.DB.Exec(ctx, `INSERT INTO catalog_items(kind, name, status) VALUES ('pest','Mango hopper','approved')`)
	require.NoError(t, err)
	catalog := func(kind string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM catalog_items WHERE kind=$1 AND status='approved' LIMIT 1`, kind).Scan(&id))
		return id
	}
	post := func(tok, path string, body map[string]any) map[string]any {
		t.Helper()
		st, out := call(t, app, "POST", path, tok, body)
		require.Equal(t, http.StatusCreated, st, out)
		return out
	}

	farm := post(a, "/v1/farms", map[string]any{"name": "Home"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	field := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "F1"})
	plot := post(a, "/v1/plots", map[string]any{"field_id": field["id"], "name": "P1"})

	// ---- crop batch + area + stage log
	st, out := call(t, app, "POST", "/v1/crop-batches", a, map[string]any{"farm_id": farm["id"]})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	require.Equal(t, "required", out["error"].(map[string]any)["fields"].(map[string]any)["crop_id"])
	st, _ = call(t, app, "POST", "/v1/crop-batches", a, map[string]any{"field_id": field["id"], "crop_id": catalog("crop")})
	require.Equal(t, http.StatusUnprocessableEntity, st, "a batch targets a farm")
	batch := post(a, "/v1/crop-batches", map[string]any{"farm_id": farm["id"], "crop_id": catalog("crop"), "name": "Mango 2026",
		"season": lookup("season", "kharif"), "start_date": "2026-06-01", "perennial": true})
	require.Equal(t, float64(2026), batch["year"], "year defaults from start date")
	require.Equal(t, "active", batch["status"])
	post(a, "/v1/batch-areas", map[string]any{"batch_id": batch["id"], "field_id": field["id"], "area_m2": 4000, "plant_count": 100})
	st, _ = call(t, app, "POST", "/v1/batch-areas", a, map[string]any{"batch_id": batch["id"], "farm_id": farm["id"]})
	require.Equal(t, http.StatusUnprocessableEntity, st, "an area needs a field")
	sl := post(a, "/v1/stage-logs", map[string]any{"batch_id": batch["id"], "stage": lookup("growth_stage", "flowering"), "condition": 3})
	require.Equal(t, farm["id"], sl["farm_id"])
	require.NotEmpty(t, sl["date"], "date defaults to today")
	_, list := call(t, app, "GET", "/v1/crop-batches?filter[field_id]="+field["id"].(string), a, nil)
	require.Len(t, list["items"], 1)

	// ---- offline-created activity: client id + Idempotency-Key, replayed → one row
	actID := uuid.Must(uuid.NewV7()).String()
	key := uuid.NewString()
	body := map[string]any{"id": actID, "plot_id": plot["id"], "type": lookup("activity_type", "irrigation"), "title": "Water P1",
		"status": "done", "device_time": time.Now().Add(-3 * time.Hour).Format(time.RFC3339)}
	st, first, replay := callIdem(t, app, "/v1/activities", a, key, body)
	require.Equal(t, http.StatusCreated, st, first)
	require.False(t, replay)
	require.Equal(t, actID, first["id"])
	require.Equal(t, field["id"], first["field_id"], "ancestors derived from the plot")
	require.Equal(t, batch["id"], first["crop_batch_id"], "crop batch derived from the field's area")
	require.NotNil(t, first["done_at"], "done sets done_at")
	require.NotNil(t, first["device_time"])
	st, second, replay := callIdem(t, app, "/v1/activities", a, key, body)
	require.Equal(t, http.StatusCreated, st)
	require.True(t, replay, "the retry is answered from the idempotency store")
	require.Equal(t, first["id"], second["id"])
	st, _, _ = callIdem(t, app, "/v1/activities", a, uuid.NewString(), body)
	require.Equal(t, http.StatusConflict, st, "same client id under a new key is not a second row")
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM activities WHERE id=$1`, actID).Scan(&n))
	require.Equal(t, 1, n)
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE entity='activities' AND entity_id=$1`, actID).Scan(&n))
	require.Equal(t, 1, n, "history written once")

	// ---- members: a manager and a field worker reporting to them
	_, roles := call(t, app, "GET", "/v1/org/roles", a, nil)
	roleID := func(name string) any {
		for _, r := range roles["items"].([]any) {
			if r.(map[string]any)["name"] == name {
				return r.(map[string]any)["id"]
			}
		}
		t.Fatalf("role %s missing", name)
		return nil
	}
	st, mgr := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Manju", "login": "manju", "role_id": roleID("Supervisor"), "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, mgr)
	mgrID := mgr["member"].(map[string]any)["id"]
	sup := signInFirstTime(t, app, "mangoes.manju", mgr["temporary_password"].(string))
	st, wk := call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Ravi", "login": "ravi", "role_id": roleID("Field worker"),
		"age_confirmed": true, "reports_to": mgrID})
	require.Equal(t, http.StatusCreated, st, wk)
	wkID := wk["member"].(map[string]any)["id"]
	worker := signInFirstTime(t, app, "mangoes.ravi", wk["temporary_password"].(string))

	// ---- overdue task for the worker appears in Today (worker + their manager)
	overdue := post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "spray"), "title": "Spray F1",
		"assignee_id": wkID, "priority": "urgent", "due_at": time.Now().Add(-26 * time.Hour).Format(time.RFC3339)})
	post(a, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "weeding"), "title": "Later",
		"assignee_id": wkID, "due_at": time.Now().Add(72 * time.Hour).Format(time.RFC3339)})
	for _, tok := range []string{worker, sup} {
		st, today := call(t, app, "GET", "/v1/today", tok, nil)
		require.Equal(t, http.StatusOK, st, today)
		require.Len(t, today["overdue"], 1)
		require.Equal(t, overdue["id"], today["overdue"].([]any)[0].(map[string]any)["id"])
	}
	_, today := call(t, app, "GET", "/v1/today", a, nil)
	require.Len(t, today["overdue"], 0, "owner is not assigned and the worker does not report to them")
	_, list = call(t, app, "GET", "/v1/activities?overdue=true", a, nil)
	require.Len(t, list["items"], 1)

	// ---- assigned-only worker
	_, list = call(t, app, "GET", "/v1/activities", worker, nil)
	require.Len(t, list["items"], 2, "worker sees only tasks assigned to them")
	st, _ = call(t, app, "GET", "/v1/activities/"+actID, worker, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "POST", "/v1/activities", worker, map[string]any{"field_id": field["id"], "type": lookup("activity_type", "other"), "assignee_id": mgrID})
	require.Equal(t, http.StatusForbidden, st, "no tasks_assign")
	mine := post(worker, "/v1/activities", map[string]any{"field_id": field["id"], "type": lookup("activity_type", "other")})
	require.Equal(t, wkID, mine["assignee_id"], "assignee defaults to me")
	st, _ = call(t, app, "PATCH", "/v1/activities/"+actID, worker, map[string]any{"status": "todo", "version": 1})
	require.Equal(t, http.StatusNotFound, st, "a worker cannot edit a task that is not theirs")
	st, _ = call(t, app, "PATCH", "/v1/activities/"+overdue["id"].(string), worker, map[string]any{"assignee_id": mgrID, "version": 1})
	require.Equal(t, http.StatusForbidden, st, "a worker cannot reassign without tasks_assign")
	st, out = call(t, app, "PATCH", "/v1/activities/"+overdue["id"].(string), worker, map[string]any{"status": "done", "version": 1})
	require.Equal(t, http.StatusOK, st, out)
	require.NotNil(t, out["done_at"], "the worker ticks their own task done")
	_, today = call(t, app, "GET", "/v1/today", worker, nil)
	require.Len(t, today["overdue"], 0)
	st, out = call(t, app, "PATCH", "/v1/activities/"+overdue["id"].(string), sup, map[string]any{"field_id": plot["id"], "version": 2})
	require.Equal(t, http.StatusUnprocessableEntity, st, "the place is fixed after create")

	// ---- observation
	obs := post(worker, "/v1/observations", map[string]any{"plot_id": plot["id"], "kind": "pest", "subject_id": catalog("pest"), "severity": 2, "count": 14})
	require.Equal(t, batch["id"], obs["crop_batch_id"])
	st, _ = call(t, app, "POST", "/v1/observations", a, map[string]any{"plot_id": plot["id"], "kind": "pest", "subject_id": catalog("crop")})
	require.Equal(t, http.StatusUnprocessableEntity, st, "subject must be a pest/disease/weed")
	_, list = call(t, app, "GET", "/v1/observations?filter[kind]=pest&filter[severity][gte]=2", a, nil)
	require.Len(t, list["items"], 1)

	// ---- schedule: daily from 3 days ago → occurrences up to tomorrow, generated once
	start := time.Now().AddDate(0, 0, -3).Format("2006-01-02")
	sch := post(a, "/v1/schedules", map[string]any{"field_id": field["id"], "title": "Check drip", "type": lookup("activity_type", "irrigation"),
		"rrule": map[string]any{"freq": "daily"}, "next_run": start})
	st, _ = call(t, app, "POST", "/v1/schedules", a, map[string]any{"field_id": field["id"], "title": "x", "type": lookup("activity_type", "irrigation"),
		"rrule": map[string]any{"freq": "hourly"}})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	_, list = call(t, app, "GET", "/v1/activities?filter[schedule_id]="+sch["id"].(string)+"&limit=50", a, nil)
	got := len(list["items"].([]any))
	require.GreaterOrEqual(t, got, 4)
	require.LessOrEqual(t, got, 5)
	st, _ = call(t, app, "POST", "/v1/schedules-run", a, map[string]any{})
	require.Equal(t, http.StatusNoContent, st)
	_, list = call(t, app, "GET", "/v1/activities?filter[schedule_id]="+sch["id"].(string)+"&limit=50", a, nil)
	require.Len(t, list["items"], got, "re-running generates nothing new")

	// ---- other org: 404 / invalid references
	st, _ = call(t, app, "GET", "/v1/activities/"+actID, b, nil)
	require.Equal(t, http.StatusNotFound, st)
	st, _ = call(t, app, "POST", "/v1/activities", b, map[string]any{"field_id": field["id"], "type": lookup("activity_type", "other")})
	require.Equal(t, http.StatusUnprocessableEntity, st)
	_, list = call(t, app, "GET", "/v1/crop-batches", b, nil)
	require.Len(t, list["items"], 0)

	// ---- work sync: delta + tombstone
	st, s := call(t, app, "GET", "/v1/work-sync", a, nil)
	require.Equal(t, http.StatusOK, st, s)
	require.Len(t, s["crop_batches"], 1)
	since := s["next_since"].(string)
	time.Sleep(10 * time.Millisecond)
	st, _ = call(t, app, "DELETE", "/v1/crop-batches/"+batch["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	_, s = call(t, app, "GET", "/v1/work-sync?since="+since, a, nil)
	require.Len(t, s["batch_areas"], 1, "deleting a batch tombstones its areas")
	require.NotNil(t, s["batch_areas"].([]any)[0].(map[string]any)["deleted_at"])
}
