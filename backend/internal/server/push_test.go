package server

// M10c-B3 e2e: push notifications against a fake FCM (token endpoint + messages:send). Devices register under
// /v1/me (validation, a token moves to the last user, delete), a newly opened medium alert is pushed once to the
// members who see its module in the inbox (not to a Field worker), a rules re-run does not push again, a dead token
// is deleted, switching alerts off stops alert pushes, an absence pushes "tasks moved to you" to the cover person,
// an event alert is never resolved by a rules run, the morning digest goes out at most once a day, FCM off = no-op.

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/insights"
	"app/internal/platform/push"
)

type fakeFCM struct {
	mu        sync.Mutex
	tokenHits int
	sent      []map[string]any // message objects
	dead      map[string]bool
	flaky     map[string]bool
}

func newFakeFCM(t *testing.T) (*fakeFCM, *httptest.Server) {
	f := &fakeFCM{dead: map[string]bool{}, flaky: map[string]bool{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/token":
			body, _ := io.ReadAll(r.Body)
			v, _ := url.ParseQuery(string(body))
			if v.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" || strings.Count(v.Get("assertion"), ".") != 2 {
				w.WriteHeader(400)
				return
			}
			f.tokenHits++
			_, _ = w.Write([]byte(`{"access_token":"fake-access","expires_in":3600,"token_type":"Bearer"}`))
		case r.URL.Path == "/v1/projects/demo-proj/messages:send":
			if r.Header.Get("Authorization") != "Bearer fake-access" {
				w.WriteHeader(401)
				return
			}
			var in struct {
				Message map[string]any `json:"message"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			tok, _ := in.Message["token"].(string)
			if f.dead[tok] {
				w.WriteHeader(404)
				_, _ = w.Write([]byte(`{"error":{"status":"NOT_FOUND","details":[{"errorCode":"UNREGISTERED"}]}}`))
				return
			}
			if f.flaky[tok] {
				w.WriteHeader(503)
				return
			}
			f.sent = append(f.sent, in.Message)
			_, _ = w.Write([]byte(`{"name":"projects/demo-proj/messages/1"}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeFCM) take() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

func serviceAccount(t *testing.T, tokenURI string) string {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	b, err := json.Marshal(map[string]string{"type": "service_account", "project_id": "demo-proj", "client_email": "push@demo-proj.iam.gserviceaccount.com",
		"private_key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), "token_uri": tokenURI})
	require.NoError(t, err)
	return string(b)
}

func TestPushFlow(t *testing.T) {
	app, d := setup(t)
	ctx := context.Background()
	fake, srv := newFakeFCM(t)
	sa := serviceAccount(t, srv.URL+"/token")
	fcm, err := push.NewFCM(sa, srv.URL)
	require.NoError(t, err)
	job := push.Job(d.DB, fcm, slog.New(slog.DiscardHandler))
	// drain runs every queued push job now (and returns how many ran)
	drain := func() int {
		t.Helper()
		n := 0
		for {
			var id int64
			var p json.RawMessage
			err := d.DB.QueryRow(ctx, `UPDATE jobs SET status='done' WHERE id=(SELECT id FROM jobs WHERE kind=$1 AND status='queued' AND run_at <= now() ORDER BY id LIMIT 1)
				RETURNING id, payload`, push.JobSend).Scan(&id, &p)
			if err != nil {
				return n
			}
			require.NoError(t, job(ctx, p))
			n++
		}
	}
	clearJobs := func() {
		_, err := d.DB.Exec(ctx, `DELETE FROM jobs WHERE kind=$1`, push.JobSend)
		require.NoError(t, err)
	}

	admin := adminLogin(t, app, "rootadmin", "admin-password-123", createTestAdmin(t, d, "rootadmin", "admin-password-123"))
	var state string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM regions WHERE code='IN-MH'`).Scan(&state))
	st, out := call(t, app, "POST", "/v1/admin/orgs", admin, map[string]any{"code": "pushfarm", "name": "Push farm", "country_code": "IN",
		"region_id": state, "owner": map[string]any{"name": "Owner", "login": "own"}, "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	o := out["owner"].(map[string]any)
	a := signInFirstTime(t, app, o["username"].(string), o["temporary_password"].(string))
	_, err = d.DB.Exec(ctx, `UPDATE plans SET max_members=NULL WHERE id=(SELECT plan_id FROM orgs WHERE code='pushfarm')`)
	require.NoError(t, err)
	var org uuid.UUID
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id FROM orgs WHERE code='pushfarm'`).Scan(&org))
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
	mgr, _ := member("Meena", "meena", "Manager")
	sup, sita := member("Sita", "sita", "Supervisor")
	reqOK := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, "%s %s: %v", method, path, out)
		return out
	}
	tokOwner, tokOwnerDead := "owner-phone-token-0000000001", "owner-tablet-token-000000002"
	tokWorker, tokMgr, tokSup := "worker-phone-token-00000003", "manager-phone-token-0000004", "supervisor-token-00000000005"

	// ---- registration
	reqOK(a, "POST", "/v1/me/push-devices", map[string]any{"token": "short", "platform": "android"}, 422)
	reqOK(a, "POST", "/v1/me/push-devices", map[string]any{"token": tokOwner, "platform": "fridge"}, 422)
	reqOK(a, "POST", "/v1/me/push-devices", map[string]any{"token": tokOwner}, 422)
	reqOK(worker, "POST", "/v1/me/push-devices", map[string]any{"token": tokOwner, "platform": "android"}, 204)
	reqOK(a, "POST", "/v1/me/push-devices", map[string]any{"token": tokOwner, "platform": "android"}, 204) // moves to the owner
	reqOK(a, "POST", "/v1/me/push-devices", map[string]any{"token": tokOwnerDead, "platform": "web"}, 204)
	reqOK(worker, "POST", "/v1/me/push-devices", map[string]any{"token": tokWorker, "platform": "android"}, 204)
	reqOK(mgr, "POST", "/v1/me/push-devices", map[string]any{"token": tokMgr, "platform": "ios"}, 204)
	reqOK(sup, "POST", "/v1/me/push-devices", map[string]any{"token": tokSup, "platform": "android"}, 204)
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM push_devices WHERE user_id=$1`, ravi).Scan(&n))
	require.Equal(t, 1, n, "the shared token moved to the owner")
	prefs := reqOK(a, "GET", "/v1/me/notifications", nil, 200)
	require.Equal(t, map[string]any{"alerts": true, "digest": true, "tasks": true, "push_enabled": false}, prefs, "push_enabled follows the server key")

	// ---- a medium alert (stock below minimum) is pushed once, to members who see stock alerts
	fake.dead[tokOwnerDead] = true
	lookupID := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	reqOK(a, "POST", "/v1/items", map[string]any{"name": "Urea", "category": lookupID("item_category", "fertilizer"), "unit": "kg", "min_stock": 10}, 201)
	clearJobs()
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	require.Equal(t, 1, drain())
	got := fake.take()
	to := map[string]bool{}
	for _, m := range got {
		to[m["token"].(string)] = true
		require.Equal(t, "Urea: below minimum stock", m["notification"].(map[string]any)["body"])
		require.Equal(t, "alert", m["data"].(map[string]any)["type"])
	}
	require.Equal(t, map[string]bool{tokOwner: true, tokMgr: true, tokSup: true}, to)
	require.False(t, to[tokWorker], "a Field worker does not see stock alerts")
	require.Equal(t, 1, fake.tokenHits, "one access token for all sends")
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM push_devices WHERE token=$1`, tokOwnerDead).Scan(&n))
	require.Zero(t, n, "FCM said unregistered: the token is gone")
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	require.Zero(t, drain(), "an alert is pushed once")

	// ---- a transient failure is retried (only for that device)
	fake.flaky[tokMgr] = true
	_, err = d.DB.Exec(ctx, `UPDATE alerts SET status='resolved' WHERE org_id=$1`, org)
	require.NoError(t, err)
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org)) // reopens → new alert → pushed
	require.Equal(t, 1, drain())
	require.Len(t, fake.take(), 2, "owner and supervisor got it, manager failed")
	var retry json.RawMessage
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT payload FROM jobs WHERE kind=$1 AND status='queued'`, push.JobSend).Scan(&retry))
	require.Contains(t, string(retry), `"try": 1`)
	delete(fake.flaky, tokMgr)
	_, err = d.DB.Exec(ctx, `UPDATE jobs SET run_at=now() WHERE kind=$1`, push.JobSend)
	require.NoError(t, err)
	require.Equal(t, 1, drain())
	got = fake.take()
	require.Len(t, got, 1)
	require.Equal(t, tokMgr, got[0]["token"])

	// ---- switching alerts off stops alert pushes for that person
	reqOK(mgr, "PUT", "/v1/me/notifications", map[string]any{"alerts": "no"}, 422)
	reqOK(mgr, "PUT", "/v1/me/notifications", map[string]any{"sms": true}, 422)
	p := reqOK(mgr, "PUT", "/v1/me/notifications", map[string]any{"alerts": false}, 200)
	require.Equal(t, false, p["alerts"])
	require.Equal(t, true, p["digest"])
	_, err = d.DB.Exec(ctx, `UPDATE alerts SET status='resolved' WHERE org_id=$1`, org)
	require.NoError(t, err)
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	drain()
	to = map[string]bool{}
	for _, m := range fake.take() {
		to[m["token"].(string)] = true
	}
	require.Equal(t, map[string]bool{tokOwner: true, tokSup: true}, to, "the manager switched alerts off")

	// ---- event alert (interlock stop kind): opened + pushed once; a rules run does not resolve it
	dev := uuid.New()
	ev := push.Event{Rule: "interlock_stop", Key: uuid.NewString(), Severity: "high", Entity: "devices", EntityID: &dev, Module: "automation", Title: "Pump stopped: Tank empty"}
	require.NoError(t, push.EventAlert(ctx, d.DB, org, ev))
	require.NoError(t, push.EventAlert(ctx, d.DB, org, ev))
	require.Equal(t, 1, drain())
	got = fake.take()
	require.Len(t, got, 1, "owner only: manager switched alerts off, supervisor has no automation")
	require.Equal(t, "Urgent alert", got[0]["notification"].(map[string]any)["title"])
	require.NoError(t, insights.RunAlerts(ctx, d.DB, org))
	var status string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT status FROM alerts WHERE org_id=$1 AND rule='interlock_stop'`, org).Scan(&status))
	require.Equal(t, "open", status)

	// ---- absence: the cover person hears that tasks moved to them (no names in the push)
	farm := reqOK(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	field := reqOK(a, "POST", "/v1/fields", map[string]any{"block_id": reqOK(a, "POST", "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"}, 201)["id"], "name": "F1"}, 201)
	ist := time.FixedZone("IST", 5*3600+1800)
	y, mo, dd := time.Now().In(ist).AddDate(0, 0, 2).Date()
	due := time.Date(y, mo, dd, 10, 0, 0, 0, ist)
	for range 2 {
		reqOK(a, "POST", "/v1/activities", map[string]any{"field_id": field["id"], "type": lookupID("activity_type", "weeding"), "title": "Weed",
			"assignee_id": ravi, "due_at": due.Format(time.RFC3339)}, 201)
	}
	clearJobs()
	reqOK(a, "POST", "/v1/absences", map[string]any{"user_id": ravi, "from_date": due.Format("2006-01-02"), "to_date": due.Format("2006-01-02"), "cover_user_id": sita}, 201)
	require.Equal(t, 1, drain())
	got = fake.take()
	require.Len(t, got, 1)
	require.Equal(t, tokSup, got[0]["token"])
	body := got[0]["notification"].(map[string]any)["body"].(string)
	require.Contains(t, body, "2 tasks while a teammate is away")
	require.NotContains(t, body, "Ravi")

	// ---- morning digest: at most once per org-local day (sent only from 07:00 local)
	clearJobs()
	digest := push.Digest(d.DB, true)
	require.NoError(t, digest(ctx))
	require.NoError(t, digest(ctx))
	var sent int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE kind=$1 AND payload->>'kind'='digest' AND payload->'users' ? $2`, push.JobSend, sita).Scan(&sent))
	require.LessOrEqual(t, sent, 1)
	if time.Now().In(ist).Hour() >= push.DigestHour { // the supervisor has two tasks the day after tomorrow, live alerts are owner/manager
		var sentOn *time.Time
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT digest_sent_on FROM memberships WHERE user_id=$1`, sita).Scan(&sentOn))
		require.NotNil(t, sentOn)
	}
	require.NoError(t, push.Digest(d.DB, false)(ctx), "FCM off: nothing")
	require.Equal(t, "2 tasks due today · 1 task overdue · 1 open alert", push.DigestText(2, 1, 1))
	require.Empty(t, push.DigestText(0, 0, 0))

	// ---- FCM off: the job does nothing; export lists devices; sign-out forgets a device
	require.NoError(t, push.Job(d.DB, nil, slog.New(slog.DiscardHandler))(ctx, json.RawMessage(`{}`)))
	st, raw := call(t, app, "GET", "/v1/me/export", a, nil)
	require.Equal(t, http.StatusOK, st)
	require.Len(t, raw["push_devices"], 1)
	reqOK(worker, "DELETE", "/v1/me/push-devices", map[string]any{"token": tokOwner}, 204) // not theirs: no effect
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM push_devices WHERE token=$1`, tokOwner).Scan(&n))
	require.Equal(t, 1, n)
	reqOK(a, "DELETE", "/v1/me/push-devices", map[string]any{"token": tokOwner}, 204)
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM push_devices WHERE token=$1`, tokOwner).Scan(&n))
	require.Zero(t, n)
}
