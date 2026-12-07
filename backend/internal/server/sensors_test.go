package server

// M10 e2e: sensors. Milestone check: the simulator posts soil moisture → a reading lands on the device's meter
// and, below the meter's alert bound, the queued sensors.alerts job opens a reading_out_of_range alert; a normal
// reading resolves it. Also: the simulator works for every model in the catalogue (each metric decoded into its
// own meter); plan sensor limit; token shown once, rotate revokes the old one; disabled/deleted devices are
// refused; ChirpStack and TTN webhooks with an org ingest key (raw payload and decoded object; unknown devEUI
// ignored; retries stored once); out-of-range values rejected; silent and battery alerts; daily rollups, raw
// retention and monthly partitions; another org's device → 404; a role without sensors cannot see devices.

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"app/internal/insights"
	"app/internal/platform/kit"
	"app/internal/platform/meterkind"
	"app/internal/sensors"
	"app/internal/sensors/decode"
	"app/internal/sensors/sim"
)

// simClient drives the simulator through the in-process app.
func simClient(t *testing.T, app *fiber.App, token string) sim.Client {
	return func(method, path string, body, out any) error {
		st, res := call(t, app, method, path, token, body)
		if st >= 300 {
			b, _ := json.Marshal(res)
			t.Fatalf("%s %s: %d %s", method, path, st, b)
		}
		if out == nil {
			return nil
		}
		b, _ := json.Marshal(res)
		return json.Unmarshal(b, out)
	}
}

// runSensorJobs runs what the worker would for queued sensors.alerts jobs.
func runSensorJobs(t *testing.T, d *kit.Deps) int {
	ctx := context.Background()
	rows, err := d.DB.Query(ctx, `UPDATE jobs SET status='done' WHERE kind=$1 AND status='queued' RETURNING payload`, sensors.JobAlerts)
	require.NoError(t, err)
	var orgs []uuid.UUID
	for rows.Next() {
		var p []byte
		require.NoError(t, rows.Scan(&p))
		var j sensors.AlertJob
		require.NoError(t, json.Unmarshal(p, &j))
		orgs = append(orgs, j.OrgID)
	}
	rows.Close()
	for _, o := range orgs {
		require.NoError(t, insights.RunSensorAlerts(ctx, d.DB, o))
	}
	return len(orgs)
}

func TestSensorsFlow(t *testing.T) {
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
	a, b := enrol("sensorfarm"), enrol("rivalsensors")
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
	modelID := func(code string) string {
		var id string
		require.NoError(t, d.DB.QueryRow(ctx, `SELECT id::text FROM sensor_models WHERE code=$1`, code).Scan(&id))
		return id
	}
	farm := post(a, "/v1/farms", map[string]any{"name": "Home", "place_text": "Nashik"})
	block := post(a, "/v1/blocks", map[string]any{"farm_id": farm["id"], "name": "B1"})
	field := post(a, "/v1/fields", map[string]any{"block_id": block["id"], "name": "Grapes 1"})
	post(b, "/v1/farms", map[string]any{"name": "Rival"})

	// ---- catalogue: every RULES §10 sensor kind is a model
	models := get(a, "/v1/sensor-models")["items"].([]any)
	require.GreaterOrEqual(t, len(models), 18)

	// ---- the free plan allows no sensors
	st, out := call(t, app, "POST", "/v1/devices", a, map[string]any{"model_id": modelID("soil_moisture_2d"), "ext_id": "70B3D57ED0000001", "name": "Soil 1"})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	require.Equal(t, "plan_limit_reached", out["error"].(map[string]any)["code"])
	_, err := d.DB.Exec(ctx, `UPDATE orgs SET plan_id=(SELECT id FROM plans WHERE code='large') WHERE code IN ('sensorfarm','rivalsensors')`)
	require.NoError(t, err)

	// ---- a soil moisture device on the field: one meter per metric, battery on the device, token once
	soil := post(a, "/v1/devices", map[string]any{"model_id": modelID("soil_moisture_2d"), "ext_id": "70:B3:D5:7E:D0:00:00:01",
		"name": "Soil 1", "target_type": "field", "target_id": field["id"]})
	require.Equal(t, "70b3d57ed0000001", soil["ext_id"], "devEUI normalised")
	require.Equal(t, farm["id"], soil["farm_id"], "farm from the placement")
	soilTok := soil["token"].(string)
	require.Regexp(t, `^dv_`, soilTok)
	require.Nil(t, soil["token_hash"])
	ms := soil["meters"].([]any)
	require.Len(t, ms, 4, "moisture ×2, temperature, EC; no battery meter")
	var moist map[string]any
	for _, x := range ms {
		if x.(map[string]any)["metric_key"] == "moisture_15" {
			moist = x.(map[string]any)
		}
	}
	require.Equal(t, 15.0, moist["alert_min"], "model default bound")
	require.Equal(t, "soil_moisture", moist["kind"])
	require.Nil(t, get(a, "/v1/devices/"+soil["id"].(string))["token"], "token is never shown again")
	st, _ = call(t, app, "POST", "/v1/devices", a, map[string]any{"model_id": modelID("soil_moisture_2d"), "ext_id": "70b3d57ed0000001", "name": "Dup"})
	require.Equal(t, http.StatusConflict, st)
	st, _ = call(t, app, "POST", "/v1/devices", a, map[string]any{"model_id": modelID("soil_moisture_2d"), "ext_id": "x!", "name": "Bad",
		"alerts": map[string]any{"battery": map[string]any{"min": 1}}})
	require.Equal(t, http.StatusUnprocessableEntity, st)

	// ---- milestone check: the simulator posts dry soil → reading + alert
	base := time.Now().UTC().Truncate(time.Second)
	at := func(d time.Duration) func() time.Time { return func() time.Time { return base.Add(d) } }
	res, err := sim.Run(simClient(t, app, soilTok), sim.Options{N: 3, Set: map[string]float64{"moisture_15": 9.5}, Now: at(0)})
	require.NoError(t, err)
	require.Equal(t, "soil_moisture_2d", res.Spec.Model.Code)
	require.Equal(t, 12, res.Accepted, "3 readings × 4 metrics")
	require.Zero(t, res.Rejected)
	m := get(a, "/v1/meters/"+moist["id"].(string))
	require.Equal(t, 9.5, m["last_value"])
	rd := get(a, "/v1/meters/"+moist["id"].(string)+"/readings")["items"].([]any)
	require.Len(t, rd, 3)
	require.Equal(t, "sensor", rd[0].(map[string]any)["source"])
	require.Equal(t, soil["id"], rd[0].(map[string]any)["device_id"])
	dev := get(a, "/v1/devices/"+soil["id"].(string))
	require.NotNil(t, dev["last_seen"])
	require.Equal(t, false, dev["silent"])
	require.NotNil(t, dev["battery"])
	require.Equal(t, 1, runSensorJobs(t, d), "ingest queued the alert job")
	alerts := get(a, "/v1/alerts?rule=reading_out_of_range")["items"].([]any)
	require.Len(t, alerts, 1, "%v", alerts)
	al := alerts[0].(map[string]any)
	require.Equal(t, moist["id"], al["entity_id"])
	require.Contains(t, al["title"], "9.5 %, below 15")

	// same batch again (LoRaWAN retry): stored once
	again, err := sim.Run(simClient(t, app, soilTok), sim.Options{N: 1, Set: map[string]float64{"moisture_15": 9.5}, Now: at(0)})
	require.NoError(t, err)
	require.Equal(t, 0, again.Accepted)
	require.Equal(t, 4, again.Duplicates)
	// wet soil resolves the alert
	_, err = sim.Run(simClient(t, app, soilTok), sim.Options{N: 1, Set: map[string]float64{"moisture_15": 31}, Now: at(2 * time.Minute)})
	require.NoError(t, err)
	require.NoError(t, insights.RunSensorAlerts(ctx, d.DB, uuid.MustParse(orgOf(t, d, "sensorfarm"))))
	require.Empty(t, get(a, "/v1/alerts?rule=reading_out_of_range&status=open")["items"])

	// ---- raw ingest: duplicates, unknown metric, out-of-range (0xFFFF sensor error), bad ts, bad token
	ts := time.Now().UTC().Add(-time.Hour).Truncate(time.Second).Format(time.RFC3339)
	st, out = call(t, app, "POST", "/v1/ingest", soilTok, map[string]any{"rssi": -101, "snr": 6.5, "readings": []any{
		map[string]any{"ts": ts, "values": map[string]any{"moisture_45": 40, "bogus": 1}},
		map[string]any{"ts": ts, "values": map[string]any{"moisture_45": 40}},
		map[string]any{"ts": ts, "payload_hex": "FFFF00C8001E005050"},
		map[string]any{"ts": "2001-01-01T00:00:00Z", "values": map[string]any{"moisture_45": 40}},
	}})
	require.Equal(t, http.StatusAccepted, st, out)
	require.Equal(t, 3.0, out["accepted"], "moisture_45 + payload temp/ec (payload moisture_15 0xFFFF out of range)")
	require.Equal(t, 2.0, out["duplicates"], "moisture_45 at the same ts three times")
	rj, _ := json.Marshal(out["rejected"])
	require.Contains(t, string(rj), "unknown_metric")
	require.Contains(t, string(rj), "out_of_range")
	require.Contains(t, string(rj), `"reason":"ts"`)
	require.Equal(t, -101.0, get(a, "/v1/devices/"+soil["id"].(string))["rssi"])
	st, _ = call(t, app, "POST", "/v1/ingest", "dv_nope", map[string]any{"readings": []any{map[string]any{"values": map[string]any{"moisture_15": 1}}}})
	require.Equal(t, http.StatusUnauthorized, st)
	st, _ = call(t, app, "POST", "/v1/ingest", a, map[string]any{"readings": []any{}})
	require.Equal(t, http.StatusUnauthorized, st, "a user session is not a device token")

	// ---- every model in the catalogue can be simulated end to end
	var codes []string
	rows, err := d.DB.Query(ctx, `SELECT code FROM sensor_models WHERE active ORDER BY code`)
	require.NoError(t, err)
	for rows.Next() {
		var c string
		require.NoError(t, rows.Scan(&c))
		codes = append(codes, c)
	}
	rows.Close()
	for i, code := range codes {
		dv := post(a, "/v1/devices", map[string]any{"model_id": modelID(code), "ext_id": "a0" + hex.EncodeToString([]byte{byte(i)}) + "000000000001", "name": "Sim " + code})
		r, err := sim.Run(simClient(t, app, dv["token"].(string)), sim.Options{N: 5})
		require.NoError(t, err, code)
		require.Zero(t, r.Rejected, code)
		require.Equal(t, 5*len(dv["meters"].([]any)), r.Accepted, code)
	}

	// ---- token rotation revokes the old token; disabled devices are refused
	st, rot := call(t, app, "POST", "/v1/devices/"+soil["id"].(string)+"/token", a, nil)
	require.Equal(t, http.StatusOK, st, rot)
	st, _ = call(t, app, "GET", "/v1/ingest/device", soilTok, nil)
	require.Equal(t, http.StatusUnauthorized, st)
	soilTok = rot["token"].(string)
	get(soilTok, "/v1/ingest/device")
	st, out = call(t, app, "PATCH", "/v1/devices/"+soil["id"].(string), a, map[string]any{"status": "disabled", "version": rot["version"]})
	require.Equal(t, http.StatusOK, st, out)
	st, _ = call(t, app, "GET", "/v1/ingest/device", soilTok, nil)
	require.Equal(t, http.StatusForbidden, st)
	st, out = call(t, app, "PATCH", "/v1/devices/"+soil["id"].(string), a, map[string]any{"status": "active", "version": out["version"]})
	require.Equal(t, http.StatusOK, st, out)

	// ---- network-server webhooks with an org ingest key
	key := post(a, "/v1/ingest-keys", map[string]any{"name": "ChirpStack farm app"})
	ik := key["token"].(string)
	require.Regexp(t, `^ik_`, ik)
	spec := []decode.Metric{}
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT metrics FROM sensor_models WHERE code='soil_moisture_2d'`).Scan(&spec))
	fixed, _ := decode.Get("fixed")
	payload, err := fixed.Encode(spec, map[string]float64{"moisture_15": 12.5, "moisture_45": 30, "temp_15": 24.1, "ec_15": 0.8, "battery": 64})
	require.NoError(t, err)
	up := time.Now().UTC().Add(-30 * time.Minute).Format(time.RFC3339Nano)
	cs := map[string]any{"time": up, "deviceInfo": map[string]any{"devEui": "70b3d57ed0000001"}, "fPort": 2,
		"data": base64.StdEncoding.EncodeToString(payload), "rxInfo": []any{map[string]any{"rssi": -90, "snr": 9}, map[string]any{"rssi": -110, "snr": 1}}}
	st, out = call(t, app, "POST", "/v1/ingest/chirpstack?event=up", ik, cs)
	require.Equal(t, http.StatusAccepted, st, out)
	require.Equal(t, 4.0, out["accepted"])
	st, out = call(t, app, "POST", "/v1/ingest/chirpstack?event=up", ik, cs)
	require.Equal(t, 0.0, out["accepted"], "retry stored once")
	require.Equal(t, 4.0, out["duplicates"])
	dev = get(a, "/v1/devices/"+soil["id"].(string))
	require.Equal(t, 64.0, dev["battery"], "battery from the payload")
	require.Equal(t, -90.0, dev["rssi"], "best gateway")
	st, _ = call(t, app, "POST", "/v1/ingest/chirpstack?event=join", ik, cs)
	require.Equal(t, http.StatusNoContent, st)
	cs["deviceInfo"] = map[string]any{"devEui": "ffffffffffffffff"}
	st, out = call(t, app, "POST", "/v1/ingest/chirpstack", ik, cs)
	require.Equal(t, http.StatusAccepted, st)
	require.Equal(t, "unknown_device", out["ignored"])
	st, _ = call(t, app, "POST", "/v1/ingest/chirpstack", soilTok, cs)
	require.Equal(t, http.StatusUnauthorized, st, "device token is not an ingest key")
	// TTN with a decoded payload (network-server codec) wins over the raw bytes
	ttn := map[string]any{"end_device_ids": map[string]any{"dev_eui": "70B3D57ED0000001"}, "received_at": time.Now().UTC().Add(5 * time.Minute).Format(time.RFC3339Nano),
		"uplink_message": map[string]any{"frm_payload": base64.StdEncoding.EncodeToString(payload), "decoded_payload": map[string]any{"moisture_15": 22.2, "note": "x"},
			"rx_metadata": []any{map[string]any{"rssi": -80, "snr": 10}}}}
	st, out = call(t, app, "POST", "/v1/ingest/ttn", ik, ttn)
	require.Equal(t, http.StatusAccepted, st, out)
	require.Equal(t, 1.0, out["accepted"])
	require.Equal(t, 22.2, get(a, "/v1/meters/"+moist["id"].(string))["last_value"])
	st, _ = call(t, app, "POST", "/v1/ingest/ttn", ik, map[string]any{"end_device_ids": map[string]any{"dev_eui": "70B3D57ED0000001"}})
	require.Equal(t, http.StatusNoContent, st, "join/other messages")
	st, _ = call(t, app, "DELETE", "/v1/ingest-keys/"+key["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	st, _ = call(t, app, "POST", "/v1/ingest/ttn", ik, ttn)
	require.Equal(t, http.StatusUnauthorized, st, "revoked key")

	// ---- alert bounds on any meter (also manual): PATCH and validation
	st, out = call(t, app, "PATCH", "/v1/meters/"+moist["id"].(string), a, map[string]any{"alert_min": 25, "alert_max": 20, "version": m["version"]})
	require.Equal(t, http.StatusUnprocessableEntity, st, out)
	st, out = call(t, app, "PATCH", "/v1/meters/"+moist["id"].(string), a, map[string]any{"alert_max": 10, "version": m["version"]})
	require.Equal(t, http.StatusUnprocessableEntity, st, "max below the stored min: %v", out)
	st, out = call(t, app, "PATCH", "/v1/meters/"+moist["id"].(string), a, map[string]any{"alert_min": 25, "version": m["version"]})
	require.Equal(t, http.StatusOK, st, out)
	require.NoError(t, insights.RunSensorAlerts(ctx, d.DB, uuid.MustParse(orgOf(t, d, "sensorfarm"))))
	require.Len(t, get(a, "/v1/alerts?rule=reading_out_of_range&status=open")["items"], 1, "22.2 < 25")

	// ---- device health: silent and battery alerts; ?silent=true
	_, err = d.DB.Exec(ctx, `UPDATE devices SET last_seen=now() - interval '7 hours' WHERE id=$1`, soil["id"])
	require.NoError(t, err)
	tank := post(a, "/v1/devices", map[string]any{"model_id": modelID("tank_level_ultrasonic"), "ext_id": "b0000000000000aa", "name": "Tank"})
	st, out = call(t, app, "POST", "/v1/ingest", tank["token"].(string), map[string]any{"battery": 12, "readings": []any{map[string]any{"values": map[string]any{"level": 120}}}})
	require.Equal(t, http.StatusAccepted, st, out)
	require.NoError(t, err)
	require.NoError(t, insights.RunSensorAlerts(ctx, d.DB, uuid.MustParse(orgOf(t, d, "sensorfarm"))))
	silent := get(a, "/v1/devices?silent=true")["items"].([]any)
	require.Len(t, silent, 1)
	require.Equal(t, soil["id"], silent[0].(map[string]any)["id"])
	require.Len(t, get(a, "/v1/alerts?rule=sensor_silent&status=open")["items"], 1)
	bat := get(a, "/v1/alerts?rule=sensor_battery&status=open")["items"].([]any)
	require.Len(t, bat, 1)
	require.Contains(t, bat[0].(map[string]any)["title"], "Tank: battery 12%")
	// the silent device speaks → job queued → silent alert resolves
	_, err = sim.Run(simClient(t, app, soilTok), sim.Options{N: 1, Now: at(10 * time.Minute)})
	require.NoError(t, err)
	require.GreaterOrEqual(t, runSensorJobs(t, d), 1)
	require.Empty(t, get(a, "/v1/alerts?rule=sensor_silent&status=open")["items"])

	// ---- rollups + raw retention + partitions
	org := uuid.MustParse(orgOf(t, d, "sensorfarm"))
	old := time.Now().UTC().AddDate(0, 0, -120)
	day := old.In(time.FixedZone("IST", 5*3600+1800)).Format("2006-01-02") // the org's local day
	_, err = d.DB.Exec(ctx, `INSERT INTO readings(org_id, meter_id, ts, value, source, device_id) VALUES
		($1,$2,$3,10,'sensor',$4), ($1,$2,$3::timestamptz + interval '1 hour',20,'sensor',$4), ($1,$2,$3::timestamptz + interval '2 hours',30,'manual',NULL)`,
		org, moist["id"], old, soil["id"])
	require.NoError(t, err)
	_, err = d.DB.Exec(ctx, `INSERT INTO reading_daily(org_id, meter_id, day, min, max, avg, sum, count, first, last)
		VALUES ($1,$2,$3::date,10,30,20,60,3,10,30)`, org, moist["id"], day)
	require.NoError(t, err)
	require.NoError(t, sensors.RollupOrg(ctx, d.DB, org))
	var raw, daily int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM readings WHERE meter_id=$1 AND ts < now() - interval '100 days'`, moist["id"]).Scan(&raw))
	require.Equal(t, 1, raw, "sensor rows past 90 days deleted, the manual one kept")
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM reading_daily WHERE meter_id=$1`, moist["id"]).Scan(&daily))
	require.GreaterOrEqual(t, daily, 1)
	ru := get(a, "/v1/meters/"+moist["id"].(string)+"/rollup?bucket=day&from="+day+"&to="+day)
	items := ru["items"].([]any)
	require.Len(t, items, 1, "%v", ru)
	require.Equal(t, 3.0, items[0].(map[string]any)["count"], "old day from reading_daily, not the 1 surviving raw row")
	require.Equal(t, 60.0, items[0].(map[string]any)["sum"])
	require.NoError(t, sensors.EnsurePartitions(ctx, d.DB, time.Now()))
	var parts int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM pg_inherits WHERE inhparent='readings'::regclass`).Scan(&parts))
	require.GreaterOrEqual(t, parts, 6, "default + months from the oldest row to +2")
	var inDefault int
	require.NoError(t, d.DB.QueryRow(ctx, `SELECT count(*) FROM readings_default`).Scan(&inDefault))
	require.Zero(t, inDefault, "rows moved out of DEFAULT")
	require.Len(t, get(a, "/v1/meters/"+moist["id"].(string)+"/readings?limit=100")["items"], 8, "readings still readable after the move: 3 + wet + ChirpStack + TTN + after silence + old manual")
	require.NoError(t, sensors.EnsurePartitions(ctx, d.DB, time.Now()), "idempotent")

	// ---- tenancy and permissions
	st, _ = call(t, app, "GET", "/v1/devices/"+soil["id"].(string), b, nil)
	require.Equal(t, http.StatusNotFound, st)
	require.Empty(t, get(b, "/v1/devices")["items"])
	st, _ = call(t, app, "PATCH", "/v1/devices/"+soil["id"].(string), b, map[string]any{"name": "Mine", "version": 1})
	require.Equal(t, http.StatusNotFound, st)
	role := post(a, "/v1/org/roles", map[string]any{"name": "Water only", "permissions": []any{"water.view"}})
	st, out = call(t, app, "POST", "/v1/org/members", a, map[string]any{"name": "Waterman", "login": "waterman", "role_id": role["id"], "age_confirmed": true})
	require.Equal(t, http.StatusCreated, st, out)
	uid := out["member"].(map[string]any)["id"].(string)
	_, err = d.DB.Exec(ctx, `UPDATE users SET must_change_password=false WHERE id=$1`, uid)
	require.NoError(t, err)
	water, _, err := d.Tokens.Issue(uuid.MustParse(uid), uuid.New(), "member")
	require.NoError(t, err)
	st, _ = call(t, app, "GET", "/v1/devices", water, nil)
	require.Equal(t, http.StatusNotFound, st, "a module the role cannot see is 404")
	get(water, "/v1/meters/"+moist["id"].(string)) // soil moisture meters stay under water

	// ---- delete: token dead, meters and readings kept
	st, _ = call(t, app, "DELETE", "/v1/devices/"+soil["id"].(string), a, nil)
	require.Equal(t, http.StatusNoContent, st)
	st, _ = call(t, app, "GET", "/v1/ingest/device", soilTok, nil)
	require.Equal(t, http.StatusUnauthorized, st)
	get(a, "/v1/meters/"+moist["id"].(string))
}

func orgOf(t *testing.T, d *kit.Deps, code string) string {
	var id string
	require.NoError(t, d.DB.QueryRow(context.Background(), `SELECT id::text FROM orgs WHERE code=$1`, code).Scan(&id))
	return id
}

// The Go meter-kind list (platform/meterkind) and the meters.kind CHECK must name the same kinds.
func TestMeterKindsMatchCheck(t *testing.T) {
	_, d := setup(t)
	var def string
	require.NoError(t, d.DB.QueryRow(context.Background(),
		`SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE conname='meters_kind_check'`).Scan(&def))
	n := strings.Count(def, "'") / 2
	for k := range meterkind.Kinds {
		require.Contains(t, def, "'"+k+"'", k)
	}
	require.Equal(t, len(meterkind.Kinds), n, def)
}
