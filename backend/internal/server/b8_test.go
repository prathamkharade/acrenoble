package server

// M10c-B8 e2e: integrations & AI. Ask your farm against a fake Claude API (opt-in per org, the model's tools run
// with the asker's own rights, another org's data never reaches it, daily limit, refusal, no key → 503);
// vendor-cloud connection (token never returned, poll stores readings, pump starter command through the
// vendor API acked by the next poll); per-device downlink key; timed stop interlocks (silent tank sensor stops a
// running pump once).

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/sensors"
)

type fakeClaude struct {
	mu   sync.Mutex
	reqs []map[string]any
	srv  *httptest.Server
}

func newFakeClaude(t *testing.T) *fakeClaude {
	f := &fakeClaude{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" || (r.Header.Get("X-Api-Key") != "test-claude-key" && r.Header.Get("Authorization") != "Bearer test-claude-key") {
			w.WriteHeader(401)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var in map[string]any
		require.NoError(t, json.Unmarshal(b, &in))
		f.mu.Lock()
		f.reqs = append(f.reqs, in)
		f.mu.Unlock()
		msgs := in["messages"].([]any)
		last := msgs[len(msgs)-1].(map[string]any)
		w.Header().Set("Content-Type", "application/json")
		text := ""
		if s, ok := last["content"].(string); ok {
			text = s
		} else if blocks, ok := last["content"].([]any); ok {
			if b0 := blocks[0].(map[string]any); b0["type"] == "text" {
				text, _ = b0["text"].(string)
			}
		}
		switch {
		case strings.Contains(text, "refuse") && in["model"] == "fallback-model":
			_, _ = w.Write([]byte(`{"id":"msg_f","type":"message","role":"assistant","model":"fallback-model","content":[{"type":"text","text":"Answered by the fallback."}],
				"stop_reason":"end_turn","usage":{"input_tokens":5,"output_tokens":4}}`))
		case strings.Contains(text, "refuse"):
			_, _ = w.Write([]byte(`{"id":"msg_r","type":"message","role":"assistant","model":"m","content":[],"stop_reason":"refusal",
				"usage":{"input_tokens":5,"output_tokens":0}}`))
		case text != "": // a question: look at low stock first
			_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[
				{"type":"text","text":"Checking stock."},
				{"type":"tool_use","id":"toolu_1","name":"stock_items","input":{"low_stock":"true","limit":"999"}},
				{"type":"tool_use","id":"toolu_2","name":"no_such_tool","input":{}}],
				"stop_reason":"tool_use","usage":{"input_tokens":100,"output_tokens":20}}`))
		default: // tool results: answer with what came back
			res := last["content"].([]any)[0].(map[string]any)
			content, _ := json.Marshal(res["content"])
			ans := "No access."
			if res["is_error"] != true {
				ans = "Low: " + string(content)
			}
			out, _ := json.Marshal(map[string]any{"id": "msg_2", "type": "message", "role": "assistant", "model": "m",
				"content": []any{map[string]any{"type": "text", "text": ans}}, "stop_reason": "end_turn",
				"usage": map[string]any{"input_tokens": 200, "output_tokens": 30}})
			_, _ = w.Write(out)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func TestIntegrationsAIB8(t *testing.T) {
	claude := newFakeClaude(t)
	t.Setenv("ANTHROPIC_API_KEY", "test-claude-key")
	t.Setenv("ANTHROPIC_ENDPOINT", claude.srv.URL)
	t.Setenv("ASK_DAILY_LIMIT", "4")
	t.Setenv("VENDOR_ALLOW_PRIVATE", "true")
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
	a, b := enrol("askfarm"), enrol("rivalask")
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_id=(SELECT id FROM plans WHERE code='large') WHERE code IN ('askfarm','rivalask')`)
	require.NoError(t, err)
	req := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, "%s %s: %v", method, path, out)
		return out
	}
	errCode := func(out map[string]any) string { return out["error"].(map[string]any)["code"].(string) }
	member := func(name string, perms []any) string {
		role := req(a, "POST", "/v1/org/roles", map[string]any{"name": name, "permissions": perms}, 201)
		out := req(a, "POST", "/v1/org/members", map[string]any{"name": name, "login": strings.ToLower(name), "role_id": role["id"], "age_confirmed": true}, 201)
		uid := out["member"].(map[string]any)["id"].(string)
		_, err := d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
		require.NoError(t, err)
		tok, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
		require.NoError(t, err)
		return tok
	}
	req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	req(b, "POST", "/v1/farms", map[string]any{"name": "Rival"}, 201)
	lookup := func(list, code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM lookup_values WHERE list_key=$1 AND code=$2`, list, code).Scan(&id))
		return id
	}
	req(a, "POST", "/v1/items", map[string]any{"name": "Urea", "category": lookup("item_category", "fertilizer"), "unit": "kg", "min_stock": 50}, 201)
	req(b, "POST", "/v1/items", map[string]any{"name": "RivalSecretSeed", "category": lookup("item_category", "fertilizer"), "unit": "kg", "min_stock": 50}, 201)

	// ---------------------------------------------------------------- Ask your farm
	s := req(a, "GET", "/v1/ask/settings", nil, 200)
	require.Equal(t, true, s["available"])
	require.Equal(t, false, s["enabled"], "off until an admin turns it on")
	require.Equal(t, "ask_disabled", errCode(req(a, "POST", "/v1/ask", map[string]any{"question": "What is low?"}, 403)))
	viewer := member("Reporter", []any{"reports.view"})
	req(viewer, "PUT", "/v1/ask/settings", map[string]any{"enabled": true}, 403)
	req(a, "PUT", "/v1/ask/settings", map[string]any{}, 422)
	require.Equal(t, true, req(a, "PUT", "/v1/ask/settings", map[string]any{"enabled": true}, 200)["enabled"])
	req(a, "POST", "/v1/ask", map[string]any{"question": strings.Repeat("x", 1001)}, 422)
	req(a, "POST", "/v1/ask", map[string]any{"question": "  "}, 422)

	out := req(a, "POST", "/v1/ask", map[string]any{"question": "What is low on stock?",
		"history": []any{map[string]any{"q": "Hi", "a": "Hello"}}}, 200)
	require.Equal(t, true, out["ai"])
	require.Contains(t, out["answer"], "Urea")
	require.NotContains(t, out["answer"], "RivalSecretSeed")
	require.Equal(t, []any{"stock_items", "no_such_tool"}, out["tools"])
	// what the model saw: tools, system prompt cached, history, the tool path clamped to the tool's own keys
	claude.mu.Lock()
	first, second := claude.reqs[0], claude.reqs[1]
	claude.mu.Unlock()
	require.Equal(t, "claude-opus-5-5", first["model"])
	require.Len(t, first["messages"], 3, "history turn + question")
	sys := first["system"].([]any)
	require.NotNil(t, sys[0].(map[string]any)["cache_control"])
	tools := first["tools"].([]any)
	names := map[string]bool{}
	for _, x := range tools {
		names[x.(map[string]any)["name"].(string)] = true
	}
	require.True(t, names["stock_items"] && names["insights_summary"])
	require.False(t, names["people"] || names["members"] || names["parties"], "no personal-data endpoints")
	results := second["messages"].([]any)[4].(map[string]any)["content"].([]any)
	require.Len(t, results, 2, "both tool results in one user message")
	require.Equal(t, true, results[1].(map[string]any)["is_error"], "unknown tool → error result")
	sb, _ := json.Marshal(second)
	require.NotContains(t, string(sb), "RivalSecretSeed")

	// a role without stock.view: the same tool call comes back forbidden (rights apply inside the tools)
	out = req(viewer, "POST", "/v1/ask", map[string]any{"question": "What is low on stock?"}, 200)
	require.Equal(t, "No access.", out["answer"])
	req(b, "POST", "/v1/ask", map[string]any{"question": "x"}, 403) // the rival never turned it on
	d.Cfg.AskFallbackModel = ""
	require.Equal(t, "ask_refused", errCode(req(a, "POST", "/v1/ask", map[string]any{"question": "please refuse"}, 422)))
	// M10c-B11: with a fallback model the refused question is asked once more there
	d.Cfg.AskFallbackModel = "fallback-model"
	fb := req(a, "POST", "/v1/ask", map[string]any{"question": "please refuse"}, 200)
	require.Equal(t, "Answered by the fallback.", fb["answer"])
	require.Equal(t, "fallback-model", fb["model"])
	require.Equal(t, "ask_limit", errCode(req(a, "POST", "/v1/ask", map[string]any{"question": "again?"}, 429)), "limit 4 a day")
	s = req(a, "GET", "/v1/ask/settings", nil, 200)
	require.Equal(t, 4.0, s["used_today"])
	var inTok, outTok int64
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT input_tokens, output_tokens FROM ask_usage u JOIN orgs o ON o.id=u.org_id WHERE o.code='askfarm'`).Scan(&inTok, &outTok))
	require.Positive(t, inTok)
	require.Positive(t, outTok)
	var hist int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE entity='orgs' AND diff ? 'ask_enabled'`).Scan(&hist))
	require.Equal(t, 1, hist)

	// ---------------------------------------------------------------- vendor cloud
	type hit struct {
		method, path, auth string
		body               map[string]any
	}
	var mu sync.Mutex
	var hits []hit
	pumpState := "false"
	vendor := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bb, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(bb, &m)
		mu.Lock()
		hits = append(hits, hit{r.Method, r.URL.Path, r.Header.Get("X-Token"), m})
		st := pumpState
		mu.Unlock()
		if r.Header.Get("X-Token") != "Key vendor-secret-1" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/v1/stations/ps-0001/realtime":
			_, _ = w.Write([]byte(`{"data":{"pump":{"kw":"3.5","on":` + st + `},"kwh":120},"ts":` + itoa64(time.Now().Unix()) + `}`))
		case r.Method == "GET":
			w.WriteHeader(404)
		case r.URL.Path == "/api/v1/stations/ps-0001/control":
			w.WriteHeader(202)
		default:
			w.WriteHeader(400)
		}
	}))
	defer vendor.Close()
	connBody := map[string]any{"name": "Starter cloud", "base_url": vendor.URL + "/api/v1", "auth_header": "X-Token", "auth_prefix": "Key ",
		"token": "vendor-secret-1", "read_path": "/stations/{ext_id}/realtime",
		"value_paths": map[string]any{"power": "data.pump.kw", "state": "data.pump.on", "energy": "data.kwh"}, "ts_path": "ts",
		"command_path": "/stations/{ext_id}/control", "command_body": `{"cmd":"{command}","minutes":{minutes}}`, "poll_minutes": 5}
	bad := map[string]any{}
	for k, v := range connBody {
		bad[k] = v
	}
	bad["base_url"], bad["value_paths"] = "ftp://x", map[string]any{"Bad Key": "a..b"}
	out = req(a, "POST", "/v1/vendor-connections", bad, 422)
	fields := out["error"].(map[string]any)["fields"].(map[string]any)
	require.Contains(t, fields, "base_url")
	require.Contains(t, fields, "value_paths.Bad Key")
	conn := req(a, "POST", "/v1/vendor-connections", connBody, 201)
	require.Equal(t, true, conn["has_token"])
	cj, _ := json.Marshal(req(a, "GET", "/v1/vendor-connections", nil, 200))
	require.NotContains(t, string(cj), "vendor-secret-1")
	connID := conn["id"].(string)
	req(b, "PATCH", "/v1/vendor-connections/"+connID, map[string]any{"name": "x", "version": 1}, 404)
	var starterModel string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM sensor_models WHERE code='pump_starter'`).Scan(&starterModel))
	req(b, "POST", "/v1/devices", map[string]any{"model_id": starterModel, "ext_id": "ps-0009", "name": "x", "connection_id": connID}, 422)
	starter := req(a, "POST", "/v1/devices", map[string]any{"model_id": starterModel, "ext_id": "ps-0001", "name": "Starter", "connection_id": connID}, 201)
	require.Equal(t, connID, starter["connection_id"])
	starterID := starter["id"].(string)
	req(a, "POST", "/v1/devices", map[string]any{"model_id": starterModel, "ext_id": "ps-0404", "name": "Gone"}, 201)

	poll := req(a, "POST", "/v1/vendor-connections/"+connID+"/poll", nil, 200)["items"].([]any)
	require.Len(t, poll, 1, "only devices on the connection")
	p0 := poll[0].(map[string]any)
	require.Equal(t, true, p0["ok"], p0)
	require.Equal(t, map[string]any{"power": 3.5, "state": 0.0, "energy": 120.0}, p0["values"])
	dev := req(a, "GET", "/v1/devices/"+starterID, nil, 200)
	for _, x := range dev["meters"].([]any) {
		mt := x.(map[string]any)
		if mt["metric_key"] == "power" {
			require.Equal(t, 3.5, mt["last_value"])
		}
	}
	require.Equal(t, "ok", req(a, "GET", "/v1/vendor-connections", nil, 200)["items"].([]any)[0].(map[string]any)["last_status"])

	// the job polls due connections only
	_, err = d.DB.Exec(ctx, `UPDATE vendor_connections SET last_polled_at=now() - interval '6 minutes'`)
	require.NoError(t, err)
	n := len(hits)
	require.NoError(t, sensors.VendorPoll(d)(ctx))
	require.NoError(t, sensors.VendorPoll(d)(ctx))
	require.Equal(t, n+1, len(hits), "polled once, then not due")

	// a pump start goes out through the vendor API; the next poll's state acks it
	c := req(a, "POST", "/v1/devices/"+starterID+"/commands", map[string]any{"command": "start", "minutes": 10}, 201)
	req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 200)
	runVendor := func() int {
		rows, err := d.DB.Query(ctx, `UPDATE jobs SET status='done' WHERE kind=$1 AND status='queued' RETURNING payload`, sensors.JobVendorCommand)
		require.NoError(t, err)
		var ps [][]byte
		for rows.Next() {
			var p []byte
			require.NoError(t, rows.Scan(&p))
			ps = append(ps, p)
		}
		rows.Close()
		for _, p := range ps {
			_ = sensors.VendorCommandJob(d)(ctx, p)
		}
		return len(ps)
	}
	require.Equal(t, 1, runVendor())
	last := hits[len(hits)-1]
	require.Equal(t, "POST", last.method)
	require.Equal(t, "/api/v1/stations/ps-0001/control", last.path)
	require.Equal(t, map[string]any{"cmd": "start", "minutes": 10.0}, last.body)
	require.Equal(t, "sent", req(a, "GET", "/v1/commands/"+c["id"].(string), nil, 200)["status"])
	mu.Lock()
	pumpState = "true"
	mu.Unlock()
	req(a, "POST", "/v1/vendor-connections/"+connID+"/poll", nil, 200)
	require.Equal(t, "acked", req(a, "GET", "/v1/commands/"+c["id"].(string), nil, 200)["status"])

	// a bad token: the poll says so (no secret in the message) and the connection is marked failed
	conn = req(a, "GET", "/v1/vendor-connections", nil, 200)["items"].([]any)[0].(map[string]any)
	req(a, "PATCH", "/v1/vendor-connections/"+connID, map[string]any{"token": "wrong", "version": conn["version"]}, 200)
	p0 = req(a, "POST", "/v1/vendor-connections/"+connID+"/poll", nil, 200)["items"].([]any)[0].(map[string]any)
	require.Equal(t, false, p0["ok"])
	require.Contains(t, p0["error"], "401")
	conn = req(a, "GET", "/v1/vendor-connections", nil, 200)["items"].([]any)[0].(map[string]any)
	require.Equal(t, "failed", conn["last_status"])
	req(a, "PATCH", "/v1/vendor-connections/"+connID, map[string]any{"name": "x", "version": 1}, 409)
	req(a, "DELETE", "/v1/vendor-connections/"+connID, nil, 204)
	require.Nil(t, req(a, "GET", "/v1/devices/"+starterID, nil, 200)["connection_id"], "devices lose the link")

	// ---------------------------------------------------------------- per-device downlink key
	var dl []string
	ns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		dl = append(dl, r.Header.Get("Authorization"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ns.Close()
	k1 := req(a, "POST", "/v1/ingest-keys", map[string]any{"name": "Old NS", "network": "chirpstack", "downlink_url": ns.URL, "downlink_token": "token-old"}, 201)
	req(a, "POST", "/v1/ingest-keys", map[string]any{"name": "New NS", "network": "chirpstack", "downlink_url": ns.URL, "downlink_token": "token-new"}, 201)
	plain := req(a, "POST", "/v1/ingest-keys", map[string]any{"name": "Uplink only"}, 201)
	rivalKey := req(b, "POST", "/v1/ingest-keys", map[string]any{"name": "R", "network": "chirpstack", "downlink_url": ns.URL, "downlink_token": "rival-token-123"}, 201)
	var valveModel string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM sensor_models WHERE code='valve_controller'`).Scan(&valveModel))
	valve := req(a, "POST", "/v1/devices", map[string]any{"model_id": valveModel, "ext_id": "a840410000000099", "name": "Valve"}, 201)
	vID := valve["id"].(string)
	req(a, "PATCH", "/v1/devices/"+vID, map[string]any{"downlink_key_id": plain["id"], "version": 1}, 422)
	req(a, "PATCH", "/v1/devices/"+vID, map[string]any{"downlink_key_id": rivalKey["id"], "version": 1}, 422)
	runDL := func() {
		rows, err := d.DB.Query(ctx, `UPDATE jobs SET status='done' WHERE kind=$1 AND status='queued' RETURNING payload`, sensors.JobDownlink)
		require.NoError(t, err)
		var ps [][]byte
		for rows.Next() {
			var p []byte
			require.NoError(t, rows.Scan(&p))
			ps = append(ps, p)
		}
		rows.Close()
		for _, p := range ps {
			require.NoError(t, sensors.DownlinkJob(d)(ctx, p))
		}
	}
	sendClose := func() {
		c := req(a, "POST", "/v1/devices/"+vID+"/commands", map[string]any{"command": "close"}, 201)
		req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 200)
		runDL()
		_, err := d.DB.Exec(ctx, `UPDATE device_commands SET status='acked' WHERE device_id=$1 AND status='sent'`, vID)
		require.NoError(t, err)
	}
	sendClose()
	require.Equal(t, "Bearer token-new", dl[len(dl)-1], "default: the newest key")
	require.Equal(t, k1["id"], req(a, "PATCH", "/v1/devices/"+vID, map[string]any{"downlink_key_id": k1["id"], "version": 1}, 200)["downlink_key_id"])
	sendClose()
	require.Equal(t, "Bearer token-old", dl[len(dl)-1], "the device's own key")
	require.Nil(t, req(a, "PATCH", "/v1/devices/"+vID, map[string]any{"downlink_key_id": nil, "version": 2}, 200)["downlink_key_id"], "null clears")

	// ---------------------------------------------------------------- timed stop interlocks
	var pumpModel, tankModel string
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM sensor_models WHERE code='pump_controller'`).Scan(&pumpModel))
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM sensor_models WHERE code='tank_level_ultrasonic'`).Scan(&tankModel))
	pump := req(a, "POST", "/v1/devices", map[string]any{"model_id": pumpModel, "ext_id": "a840410000000101", "name": "Pump"}, 201)
	tank := req(a, "POST", "/v1/devices", map[string]any{"model_id": tankModel, "ext_id": "a840410000000102", "name": "Tank"}, 201)
	var level string
	for _, x := range tank["meters"].([]any) {
		if x.(map[string]any)["metric_key"] == "level" {
			level = x.(map[string]any)["id"].(string)
		}
	}
	req(pump["token"].(string), "POST", "/v1/ingest", map[string]any{"readings": []any{map[string]any{"values": map[string]any{"state": 1, "power": 3}}}}, 202)
	req(tank["token"].(string), "POST", "/v1/ingest", map[string]any{"readings": []any{map[string]any{"values": map[string]any{"level": 120}}}}, 202)
	req(a, "POST", "/v1/interlocks", map[string]any{"device_id": pump["id"], "name": "Tank empty", "kind": "stop", "meter_id": level, "op": "below",
		"value": 30, "max_age_minutes": 15}, 201)
	stopsOf := func() []any {
		return req(a, "GET", "/v1/commands?filter[device_id]="+pump["id"].(string)+"&filter[source]=interlock", nil, 200)["items"].([]any)
	}
	require.NoError(t, sensors.TimedStops(ctx, d.DB))
	require.Empty(t, stopsOf(), "fresh reading above the limit: nothing")
	_, err = d.DB.Exec(ctx, `UPDATE meters SET last_ts=now() - interval '20 minutes' WHERE id=$1`, level)
	require.NoError(t, err)
	require.NoError(t, sensors.TimedStops(ctx, d.DB))
	st := stopsOf()
	require.Len(t, st, 1, "silent tank sensor stops the running pump")
	require.Contains(t, st[0].(map[string]any)["reason"], "no recent reading")
	_, err = d.DB.Exec(ctx, `UPDATE device_commands SET status='failed' WHERE device_id=$1`, pump["id"])
	require.NoError(t, err)
	require.NoError(t, sensors.TimedStops(ctx, d.DB))
	require.Len(t, stopsOf(), 1, "once an hour per interlock")
	alerts := req(a, "GET", "/v1/alerts?rule=interlock_stop", nil, 200)["items"].([]any)
	require.Len(t, alerts, 1)
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
