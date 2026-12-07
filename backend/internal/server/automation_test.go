package server

// M10b e2e: automation. Milestone check, with the simulator as pump/valve/tank: a pump start is refused while the
// tank level is unknown or low (block interlock; the refusal is in the audit trail), a request needs a second
// confirm, the simulated pump pulls the command, acks it and reports running; a low tank reading then queues a
// stop by itself (stop interlock) which the pump carries out; the dry-run interlock (pump on, power ≈ 0) stops it
// too. Also: one command at a time, confirm window, cancel, LoRaWAN downlink through ChirpStack and TTN (fake
// servers) acked by the uplink's state, downlink token never returned, view-only role, another org → 404.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/sensors"
	"app/internal/sensors/sim"
)

func TestAutomationFlow(t *testing.T) {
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
	a, b := enrol("pumpfarm"), enrol("rivalpump")
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_id=(SELECT id FROM plans WHERE code='large') WHERE code IN ('pumpfarm','rivalpump')`)
	require.NoError(t, err)
	req := func(tok, method, path string, body any, want int) map[string]any {
		t.Helper()
		st, out := call(t, app, method, path, tok, body)
		require.Equal(t, want, st, "%s %s: %v", method, path, out)
		return out
	}
	modelID := func(code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM sensor_models WHERE code=$1`, code).Scan(&id))
		return id
	}
	meterOf := func(dev map[string]any, key string) string {
		for _, x := range dev["meters"].([]any) {
			if x.(map[string]any)["metric_key"] == key {
				return x.(map[string]any)["id"].(string)
			}
		}
		t.Fatalf("no meter %s", key)
		return ""
	}
	errCode := func(out map[string]any) string { return out["error"].(map[string]any)["code"].(string) }
	req(a, "POST", "/v1/farms", map[string]any{"name": "Home"}, 201)
	req(b, "POST", "/v1/farms", map[string]any{"name": "Rival"}, 201)

	pump := req(a, "POST", "/v1/devices", map[string]any{"model_id": modelID("pump_controller"), "ext_id": "a840410000000001", "name": "Borewell pump"}, 201)
	tank := req(a, "POST", "/v1/devices", map[string]any{"model_id": modelID("tank_level_ultrasonic"), "ext_id": "a840410000000002", "name": "Tank"}, 201)
	pumpID, pumpTok, tankTok := pump["id"].(string), pump["token"].(string), tank["token"].(string)
	require.Len(t, pump["meters"], 2, "state + power")
	tankLevel := meterOf(tank, "level")

	// a sensor is not an actuator; unknown command; minutes required for a start
	out := req(a, "POST", "/v1/devices/"+tank["id"].(string)+"/commands", map[string]any{"command": "start", "minutes": 5}, 422)
	require.Equal(t, "not_an_actuator", errCode(out))
	req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "explode"}, 422)
	req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start"}, 422)
	req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 721}, 422)

	// interlocks: tank below 50 cm blocks a start; below 30 cm stops a running pump; power below 0.5 kW while on = dry run
	req(a, "POST", "/v1/interlocks", map[string]any{"device_id": tank["id"], "name": "x", "kind": "block", "meter_id": tankLevel, "op": "below", "value": 1}, 422)
	il := req(a, "POST", "/v1/interlocks", map[string]any{"device_id": pumpID, "name": "Tank low", "kind": "block", "meter_id": tankLevel, "op": "below", "value": 50, "max_age_minutes": 30}, 201)
	req(a, "POST", "/v1/interlocks", map[string]any{"device_id": pumpID, "name": "Tank empty", "kind": "stop", "meter_id": tankLevel, "op": "below", "value": 30}, 201)
	req(a, "POST", "/v1/interlocks", map[string]any{"device_id": pumpID, "name": "Dry run", "kind": "stop", "meter_id": meterOf(pump, "power"), "op": "below", "value": 0.5}, 201)
	require.Len(t, req(a, "GET", "/v1/interlocks?device_id="+pumpID, nil, 200)["items"], 3)

	// ---- milestone check, step 1: no tank reading yet → blocked (fail safe), and the refusal is audited
	out = req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 30}, 409)
	require.Equal(t, "interlock_blocked", errCode(out))
	require.Contains(t, out["error"].(map[string]any)["message"], "Tank low")
	blockedID := out["error"].(map[string]any)["fields"].(map[string]any)["command_id"].(string)
	c := req(a, "GET", "/v1/commands/"+blockedID, nil, 200)
	require.Equal(t, "blocked", c["status"])
	require.Equal(t, "user", c["source"])
	require.Contains(t, c["reason"], "Tank low")

	// low tank: still blocked
	run := func(tok string, o sim.Options) sim.Result {
		t.Helper()
		r, err := sim.Run(simClient(t, app, tok), o)
		require.NoError(t, err)
		return r
	}
	run(tankTok, sim.Options{N: 1, Set: map[string]float64{"level": 40}})
	req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 30}, 409)

	// ---- step 2: tank full → request (pending, checks shown) → confirm → the pump pulls, acks and runs
	run(tankTok, sim.Options{N: 1, Set: map[string]float64{"level": 120}, Now: func() time.Time { return time.Now().Add(time.Second) }})
	c = req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 30}, 201)
	require.Equal(t, "pending", c["status"])
	require.Equal(t, "01001e", c["payload_hex"], "start + 30 min")
	require.Equal(t, true, c["checks"].([]any)[0].(map[string]any)["ok"])
	startID := c["id"].(string)
	require.Empty(t, run(pumpTok, sim.Options{N: 1, Act: true, Set: map[string]float64{"state": 0, "power": 0}}).Commands, "nothing before the confirm")
	out = req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 10}, 409)
	require.Equal(t, "command_in_progress", errCode(out))
	c = req(a, "POST", "/v1/commands/"+startID+"/confirm", nil, 200)
	require.Equal(t, "queued", c["status"])
	require.NotNil(t, c["confirmed_by"])
	req(a, "POST", "/v1/commands/"+startID+"/confirm", nil, 409)
	r := run(pumpTok, sim.Options{N: 1, Act: true, Set: map[string]float64{"power": 3.2}, Now: func() time.Time { return time.Now().Add(2 * time.Second) }})
	require.Equal(t, []string{"start"}, r.Commands)
	c = req(a, "GET", "/v1/commands/"+startID, nil, 200)
	require.Equal(t, "acked", c["status"])
	require.NotNil(t, c["sent_at"])
	require.Equal(t, 1.0, req(a, "GET", "/v1/meters/"+meterOf(pump, "state"), nil, 200)["last_value"], "pump reports running")

	// ---- step 3: the tank runs low → stop queued without a confirm → the pump stops
	run(tankTok, sim.Options{N: 1, Set: map[string]float64{"level": 25}, Now: func() time.Time { return time.Now().Add(3 * time.Second) }})
	stops := req(a, "GET", "/v1/commands?filter[device_id]="+pumpID+"&filter[source]=interlock", nil, 200)["items"].([]any)
	require.Len(t, stops, 1)
	stop := stops[0].(map[string]any)
	require.Equal(t, "stop", stop["command"])
	require.Equal(t, "queued", stop["status"])
	require.Equal(t, "Tank empty", stop["interlock_name"])
	require.Contains(t, stop["reason"], "reading 25")
	run(tankTok, sim.Options{N: 1, Set: map[string]float64{"level": 24}, Now: func() time.Time { return time.Now().Add(4 * time.Second) }})
	require.Len(t, req(a, "GET", "/v1/commands?filter[device_id]="+pumpID+"&filter[source]=interlock", nil, 200)["items"], 1, "one stop while it is open")
	// TODO 31: the stop opened a high alert on the pump (pushed to phones when FCM is on), once
	stopAlerts := req(a, "GET", "/v1/alerts?rule=interlock_stop", nil, 200)["items"].([]any)
	require.Len(t, stopAlerts, 1)
	require.Equal(t, "high", stopAlerts[0].(map[string]any)["severity"])
	require.Equal(t, pumpID, stopAlerts[0].(map[string]any)["entity_id"])
	require.Contains(t, stopAlerts[0].(map[string]any)["title"], "Borewell pump stopped: Tank empty")
	r = run(pumpTok, sim.Options{N: 1, Act: true, Set: map[string]float64{"power": 0}, Now: func() time.Time { return time.Now().Add(5 * time.Second) }})
	require.Equal(t, []string{"stop"}, r.Commands)
	require.Equal(t, "acked", req(a, "GET", "/v1/commands/"+stop["id"].(string), nil, 200)["status"])
	run(tankTok, sim.Options{N: 1, Set: map[string]float64{"level": 20}, Now: func() time.Time { return time.Now().Add(6 * time.Second) }})
	require.Len(t, req(a, "GET", "/v1/commands?filter[device_id]="+pumpID+"&filter[source]=interlock", nil, 200)["items"], 1, "pump is off: no new stop")

	// ---- dry run: tank full, pump started, but it reports running with no power → stopped
	run(tankTok, sim.Options{N: 1, Set: map[string]float64{"level": 150}, Now: func() time.Time { return time.Now().Add(7 * time.Second) }})
	c = req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 60}, 201)
	req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 200)
	run(pumpTok, sim.Options{N: 1, Act: true, Set: map[string]float64{"power": 0.1}, Now: func() time.Time { return time.Now().Add(8 * time.Second) }})
	stops = req(a, "GET", "/v1/commands?filter[device_id]="+pumpID+"&filter[source]=interlock&filter[status]=queued", nil, 200)["items"].([]any)
	require.Len(t, stops, 1)
	require.Equal(t, "Dry run", stops[0].(map[string]any)["interlock_name"])
	run(pumpTok, sim.Options{N: 1, Act: true, Set: map[string]float64{"power": 0}, Now: func() time.Time { return time.Now().Add(9 * time.Second) }})

	// ---- a manual stop needs no interlock check; the device may also refuse a command
	c = req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "stop"}, 201)
	require.Empty(t, c["checks"])
	req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 200)
	q := req(pumpTok, "GET", "/v1/ingest/commands", nil, 200)["items"].([]any)
	require.Len(t, q, 1)
	req(pumpTok, "POST", "/v1/ingest/commands/"+q[0].(map[string]any)["id"].(string)+"/ack", map[string]any{"ok": false, "error": "relay stuck"}, 204)
	c = req(a, "GET", "/v1/commands/"+c["id"].(string), nil, 200)
	require.Equal(t, "failed", c["status"])
	require.Equal(t, "device: relay stuck", c["reason"])
	req(tankTok, "POST", "/v1/ingest/commands/"+c["id"].(string)+"/ack", map[string]any{"ok": true}, 404)

	// ---- confirm window, cancel, sweep
	c = req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 5}, 201)
	_, err = d.DB.Exec(ctx, `UPDATE device_commands SET expires_at=now()-interval '1 second' WHERE id=$1`, c["id"])
	require.NoError(t, err)
	out = req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 409)
	require.Equal(t, "command_expired", errCode(out))
	c = req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 5}, 201)
	require.Equal(t, "cancelled", req(a, "POST", "/v1/commands/"+c["id"].(string)+"/cancel", nil, 200)["status"])
	req(a, "POST", "/v1/commands/"+c["id"].(string)+"/cancel", nil, 409)
	c = req(a, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "start", "minutes": 5}, 201)
	req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 200)
	_, err = d.DB.Exec(ctx, `UPDATE device_commands SET confirmed_at=now()-interval '31 minutes' WHERE id=$1`, c["id"])
	require.NoError(t, err)
	require.NoError(t, sensors.Sweep(d.DB)(ctx))
	require.Equal(t, "failed", req(a, "GET", "/v1/commands/"+c["id"].(string), nil, 200)["status"])

	// interlock edits; the audit trail keeps every command
	req(a, "PATCH", "/v1/interlocks/"+il["id"].(string), map[string]any{"value": 60, "version": 1}, 200)
	req(a, "PATCH", "/v1/interlocks/"+il["id"].(string), map[string]any{"value": 70, "version": 1}, 409)
	req(a, "PATCH", "/v1/interlocks/"+il["id"].(string), map[string]any{"kind": "stop", "version": 2}, 422)
	all := req(a, "GET", "/v1/commands?filter[device_id]="+pumpID+"&limit=100", nil, 200)["items"].([]any)
	seen := map[string]int{}
	for _, x := range all {
		seen[x.(map[string]any)["status"].(string)]++
	}
	require.Equal(t, map[string]int{"blocked": 2, "acked": 4, "failed": 2, "expired": 1, "cancelled": 1}, seen)
	dc := req(a, "GET", "/v1/devices/"+pumpID+"/commands", nil, 200)
	require.Len(t, dc["commands"], 2)
	require.Len(t, dc["checks"], 1)

	// ---- LoRaWAN downlinks: ChirpStack and TTN (fake servers), acked by the uplink's state
	type got struct {
		path, auth string
		body       map[string]any
	}
	var mu sync.Mutex
	var hits []got
	ns := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bb, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(bb, &m)
		mu.Lock()
		hits = append(hits, got{r.URL.Path, r.Header.Get("Authorization"), m})
		mu.Unlock()
		if r.URL.Query().Get("x") == "" && len(hits) > 2 {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Write([]byte(`{}`))
	}))
	defer ns.Close()
	req(a, "POST", "/v1/ingest-keys", map[string]any{"name": "CS", "network": "chirpstack", "downlink_url": "ftp://x"}, 422)
	key := req(a, "POST", "/v1/ingest-keys", map[string]any{"name": "ChirpStack", "network": "chirpstack", "downlink_url": ns.URL, "downlink_token": "cs-api-token-123"}, 201)
	keys := req(a, "GET", "/v1/ingest-keys", nil, 200)["items"].([]any)
	kj, _ := json.Marshal(keys)
	require.NotContains(t, string(kj), "cs-api-token-123")
	require.Contains(t, string(kj), `"network":"chirpstack"`)
	valve := req(a, "POST", "/v1/devices", map[string]any{"model_id": modelID("valve_controller"), "ext_id": "a840410000000003", "name": "Zone 1 valve"}, 201)
	runJobs := func() int {
		t.Helper()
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
			_ = sensors.DownlinkJob(d)(ctx, p)
		}
		return len(ps)
	}
	c = req(a, "POST", "/v1/devices/"+valve["id"].(string)+"/commands", map[string]any{"command": "open", "minutes": 10}, 201)
	req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 200)
	require.Equal(t, 1, runJobs())
	require.Len(t, hits, 1)
	require.Equal(t, "/api/devices/a840410000000003/queue", hits[0].path)
	require.Equal(t, "Bearer cs-api-token-123", hits[0].auth)
	qi := hits[0].body["queueItem"].(map[string]any)
	require.Equal(t, 10.0, qi["fPort"])
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte{1, 0, 10}), qi["data"])
	require.Equal(t, "sent", req(a, "GET", "/v1/commands/"+c["id"].(string), nil, 200)["status"])
	// the valve's next uplink (state=1, battery) acks it
	req(key["token"].(string), "POST", "/v1/ingest/chirpstack?event=up", map[string]any{"time": time.Now().UTC().Format(time.RFC3339Nano),
		"deviceInfo": map[string]any{"devEui": "a840410000000003"}, "data": base64.StdEncoding.EncodeToString([]byte{1, 90})}, 202)
	require.Equal(t, "acked", req(a, "GET", "/v1/commands/"+c["id"].(string), nil, 200)["status"])

	// TTN, and a network server that refuses (403) fails the command
	req(a, "PATCH", "/v1/ingest-keys/"+key["id"].(string), map[string]any{"network": "ttn", "downlink_url": ns.URL, "downlink_app": "farm-app"}, 422)
	req(a, "PATCH", "/v1/ingest-keys/"+key["id"].(string), map[string]any{"network": "ttn", "downlink_url": ns.URL,
		"downlink_app": "farm-app/agri", "downlink_token": "NNSXS.ttn-key"}, 204)
	c = req(a, "POST", "/v1/devices/"+valve["id"].(string)+"/commands", map[string]any{"command": "close"}, 201)
	req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 200)
	runJobs()
	require.Equal(t, "/api/v3/as/applications/farm-app/webhooks/agri/devices/eui-a840410000000003/down/push", hits[1].path)
	dl := hits[1].body["downlinks"].([]any)[0].(map[string]any)
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte{0}), dl["frm_payload"])
	c = req(a, "POST", "/v1/devices/"+valve["id"].(string)+"/commands", map[string]any{"command": "open", "minutes": 1}, 409) // close not acked yet
	_, err = d.DB.Exec(ctx, `UPDATE device_commands SET status='acked' WHERE device_id=$1 AND status='sent'`, valve["id"])
	require.NoError(t, err)
	c = req(a, "POST", "/v1/devices/"+valve["id"].(string)+"/commands", map[string]any{"command": "open", "minutes": 1}, 201)
	req(a, "POST", "/v1/commands/"+c["id"].(string)+"/confirm", nil, 200)
	runJobs()
	c = req(a, "GET", "/v1/commands/"+c["id"].(string), nil, 200)
	require.Equal(t, "failed", c["status"])
	require.Contains(t, c["reason"], "403")
	req(a, "PATCH", "/v1/ingest-keys/"+key["id"].(string), map[string]any{"network": ""}, 204)

	// ---- access: another org → 404; a view-only role sees but cannot command
	req(b, "GET", "/v1/commands/"+startID, nil, 404)
	req(b, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "stop"}, 404)
	req(b, "PATCH", "/v1/interlocks/"+il["id"].(string), map[string]any{"value": 1, "version": 2}, 404)
	require.Empty(t, req(b, "GET", "/v1/commands", nil, 200)["items"])
	role := req(a, "POST", "/v1/org/roles", map[string]any{"name": "Pump watcher", "permissions": []any{"automation.view", "sensors.view"}}, 201)
	out = req(a, "POST", "/v1/org/members", map[string]any{"name": "Watcher", "login": "watcher", "role_id": role["id"], "age_confirmed": true}, 201)
	uid := out["member"].(map[string]any)["id"].(string)
	_, err = d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
	require.NoError(t, err)
	watcher, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
	require.NoError(t, err)
	req(watcher, "GET", "/v1/commands/"+startID, nil, 200)
	req(watcher, "POST", "/v1/devices/"+pumpID+"/commands", map[string]any{"command": "stop"}, 403)

	// history records the confirm with the person
	var n int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM record_history WHERE entity='device_commands' AND entity_id=$1`, startID).Scan(&n))
	require.Equal(t, 2, n, "request + confirm")

	// B9: an interlock is removed; another org cannot; the watcher (view only) cannot
	req(b, "DELETE", "/v1/interlocks/"+il["id"].(string), nil, 404)
	req(watcher, "DELETE", "/v1/interlocks/"+il["id"].(string), nil, 403)
	req(a, "DELETE", "/v1/interlocks/"+il["id"].(string), nil, 204)
	req(a, "PATCH", "/v1/interlocks/"+il["id"].(string), map[string]any{"value": 1, "version": 3}, 404)
}
