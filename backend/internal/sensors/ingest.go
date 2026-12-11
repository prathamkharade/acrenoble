package sensors

import (
	"app/internal/coldchain"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/httpx"
	"app/internal/platform/jobs"
	"app/internal/platform/kit"
	"app/internal/platform/meterkind"
	"app/internal/platform/perm"
	"app/internal/sensors/decode"
)

// Ingest (no user session; devices and network servers authenticate with tokens):
//
//	POST /v1/ingest             Bearer dv_… (device token)  batched JSON: values or raw payloads
//	GET  /v1/ingest/device      Bearer dv_…                 the device's model spec (simulator)
//	POST /v1/ingest/chirpstack  Bearer ik_… (ingest key)    ChirpStack v4 HTTP integration (?event=up)
//	POST /v1/ingest/ttn         Bearer ik_…                 The Things Stack v3 webhook (uplink message)
//
// Limits: per-org rate limit (IngestPerMinute requests), ≤ 500 readings per request, timestamps from 30 days
// ago to 1 hour ahead, values inside the model's physical range. A LoRaWAN retry with the same timestamp is
// stored once.

const (
	IngestPerMinute = 600
	maxBatch        = 500
	maxAge          = 30 * 24 * time.Hour
)

type device struct {
	ID, Org, Model uuid.UUID
	Name, Ext      string
	LastSeen       *time.Time
}

const keyDevice = "sensors.device"
const keyOrg = "sensors.org"

func bearer(c fiber.Ctx, prefix string) (string, bool) {
	h := c.Get(fiber.HeaderAuthorization)
	tok, ok := strings.CutPrefix(h, "Bearer ")
	if !ok || !strings.HasPrefix(tok, prefix) || len(tok) > 200 {
		return "", false
	}
	return tok, true
}

var errToken = httpx.Err(401, "invalid_token", "Unknown or revoked token")

// RegisterIngest mounts the token-authenticated ingest routes on r (no user auth, no idempotency).
func RegisterIngest(r fiber.Router, d *kit.Deps) {
	m := &Module{d: d}
	perOrg := m.orgLimit
	// one network server posts every device from one IP, so the global per-IP limit skips /v1/ingest
	// (server.go) and this looser one applies before any token lookup
	r.Use(limiter.New(limiter.Config{Max: 10 * IngestPerMinute, Expiration: time.Minute,
		LimitReached: func(fiber.Ctx) error { return httpx.ErrRateLimited }}))
	r.Post("/", m.deviceAuth, perOrg, m.ingest)
	r.Get("/device", m.deviceAuth, m.whoami)
	r.Get("/commands", m.deviceAuth, m.pullCommands)
	r.Post("/commands/:id/ack", m.deviceAuth, m.ackCommand)
	r.Post("/chirpstack", m.keyAuth, perOrg, m.chirpstack)
	r.Post("/ttn", m.keyAuth, perOrg, m.ttn)
}

// orgLimit allows IngestPerMinute requests per org and minute across every API instance (ingest_counters).
func (m *Module) orgLimit(c fiber.Ctx) error {
	org, _ := c.Locals(keyOrg).(uuid.UUID)
	var n int
	if err := m.d.DB.QueryRow(c, `INSERT INTO ingest_counters(org_id, minute, n) VALUES ($1, date_trunc('minute', now()), 1)
		ON CONFLICT (org_id, minute) DO UPDATE SET n = ingest_counters.n + 1 RETURNING n`, org).Scan(&n); err != nil {
		return err
	}
	if n > IngestPerMinute {
		return httpx.ErrRateLimited
	}
	return c.Next()
}

func (m *Module) deviceAuth(c fiber.Ctx) error {
	tok, ok := bearer(c, "dv_")
	if !ok {
		return errToken
	}
	var dv device
	var status string
	var expires *time.Time
	err := m.d.DB.QueryRow(c, `SELECT d.id, d.org_id, d.model_id, d.name, d.ext_id, d.last_seen, d.status, o.plan_expires_at FROM devices d
		JOIN orgs o ON o.id=d.org_id AND o.status='active' WHERE d.token_hash=$1 AND d.deleted_at IS NULL`,
		m.hash("device", tok)).Scan(&dv.ID, &dv.Org, &dv.Model, &dv.Name, &dv.Ext, &dv.LastSeen, &status, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return errToken
	}
	if err != nil {
		return err
	}
	if status != "active" {
		return httpx.Err(403, "device_disabled", "This device is disabled")
	}
	if perm.PlanState(expires, time.Now()) == "expired" && c.Method() != fiber.MethodGet {
		return perm.ErrPlanExpired
	}
	c.Locals(keyDevice, dv)
	c.Locals(keyOrg, dv.Org)
	return c.Next()
}

func (m *Module) keyAuth(c fiber.Ctx) error {
	tok, ok := bearer(c, "ik_")
	if !ok {
		return errToken
	}
	var id, org uuid.UUID
	var used, expires *time.Time
	h := m.hash("ingest", tok)
	err := m.d.DB.QueryRow(c, `SELECT k.id, k.org_id, k.last_used_at, o.plan_expires_at FROM ingest_keys k JOIN orgs o ON o.id=k.org_id AND o.status='active'
		WHERE k.token_hash=$1 AND k.deleted_at IS NULL`, h).Scan(&id, &org, &used, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return errToken
	}
	if err != nil {
		return err
	}
	if perm.PlanState(expires, time.Now()) == "expired" {
		return perm.ErrPlanExpired
	}
	if used == nil || time.Since(*used) > time.Minute { // at most one write a minute per key
		if _, err := m.d.DB.Exec(c, `UPDATE ingest_keys SET last_used_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
	}
	c.Locals(keyOrg, org)
	return c.Next()
}

func (m *Module) whoami(c fiber.Ctx) error {
	dv := c.Locals(keyDevice).(device)
	mod, err := loadModel(c, m.d.DB, dv.Model)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"id": dv.ID, "name": dv.Name, "ext_id": dv.Ext, "model": mod})
}

// ---------------------------------------------------------------- generic batch

type rawItem struct {
	TS         string             `json:"ts"`
	Values     map[string]float64 `json:"values"`
	PayloadHex string             `json:"payload_hex"`
	PayloadB64 string             `json:"payload_b64"`
}

type health struct {
	Battery *float64 `json:"battery"`
	RSSI    *float64 `json:"rssi"`
	SNR     *float64 `json:"snr"`
}

type batchIn struct {
	health
	Readings []rawItem `json:"readings"`
}

type item struct {
	ts      time.Time
	values  map[string]float64
	payload []byte
}

type rejected struct {
	Index  int    `json:"index"`
	Key    string `json:"key,omitempty"`
	Reason string `json:"reason"`
}

type result struct {
	Accepted   int        `json:"accepted"`
	Duplicates int        `json:"duplicates"`
	Rejected   []rejected `json:"rejected"`
}

func (m *Module) ingest(c fiber.Ctx) error {
	var in batchIn
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return bad()
	}
	if len(in.Readings) == 0 || len(in.Readings) > maxBatch {
		return validation(map[string]string{"readings": "invalid"})
	}
	items := make([]item, len(in.Readings))
	var rej []rejected
	for i, r := range in.Readings {
		it := item{values: r.Values}
		if r.TS != "" {
			t, err := time.Parse(time.RFC3339, r.TS)
			if err != nil {
				rej = append(rej, rejected{Index: i, Reason: "ts"})
				continue
			}
			it.ts = t
		}
		var err error
		switch {
		case r.PayloadHex != "":
			it.payload, err = hex.DecodeString(r.PayloadHex)
		case r.PayloadB64 != "":
			it.payload, err = base64.StdEncoding.DecodeString(r.PayloadB64)
		}
		if err != nil {
			rej = append(rej, rejected{Index: i, Reason: "payload"})
			continue
		}
		items[i] = it
	}
	dv := c.Locals(keyDevice).(device)
	res, err := m.store(c, dv, items, in.health)
	if err != nil {
		return err
	}
	res.Rejected = append(rej, res.Rejected...)
	sort.SliceStable(res.Rejected, func(a, b int) bool { return res.Rejected[a].Index < res.Rejected[b].Index })
	return c.Status(202).JSON(res)
}

type meterRef struct {
	id       uuid.UUID
	min, max *float64
	kind     string
}

// store decodes, validates and writes one device's readings in one transaction. Items with a zero ts and no
// values/payload (already rejected by the caller) are skipped.
func (m *Module) store(c context.Context, dv device, items []item, h health) (result, error) {
	res := result{Rejected: []rejected{}}
	mod, err := loadModel(c, m.d.DB, dv.Model)
	if err != nil {
		return res, err
	}
	dec, ok := decode.Get(mod.Decoder)
	if !ok {
		return res, errors.New("sensors: model " + mod.Code + " names an unknown decoder")
	}
	spec := map[string]decode.Metric{}
	for _, x := range mod.Metrics {
		spec[x.Key] = x
	}
	rows, err := m.d.DB.Query(c, `SELECT metric_key, id, alert_min, alert_max, kind FROM meters
		WHERE org_id=$1 AND device_id=$2 AND deleted_at IS NULL AND metric_key IS NOT NULL`, dv.Org, dv.ID)
	if err != nil {
		return res, err
	}
	meters := map[string]meterRef{}
	for rows.Next() {
		var k string
		var r meterRef
		if err := rows.Scan(&k, &r.id, &r.min, &r.max, &r.kind); err != nil {
			rows.Close()
			return res, err
		}
		meters[k] = r
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}

	now := time.Now()
	var ids []uuid.UUID
	var tss []time.Time
	var vals []float64
	alert, livestock := false, false
	latest, latestTS := map[string]float64{}, map[string]time.Time{} // per metric, for command acks
	for i, it := range items {
		if it.values == nil && it.payload == nil {
			continue
		}
		if it.ts.IsZero() {
			it.ts = now
		}
		if it.ts.After(now.Add(time.Hour)) || it.ts.Before(now.Add(-maxAge)) {
			res.Rejected = append(res.Rejected, rejected{Index: i, Reason: "ts"})
			continue
		}
		values := it.values
		if it.payload != nil {
			v, err := dec.Decode(mod.Metrics, it.payload)
			if err != nil {
				res.Rejected = append(res.Rejected, rejected{Index: i, Reason: "payload"})
				continue
			}
			values = v
		}
		keys := make([]string, 0, len(values))
		for k := range values {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := values[k]
			x, known := spec[k]
			switch {
			case !known:
				res.Rejected = append(res.Rejected, rejected{Index: i, Key: k, Reason: "unknown_metric"})
				continue
			case !decode.InRange(x, v):
				res.Rejected = append(res.Rejected, rejected{Index: i, Key: k, Reason: "out_of_range"})
				continue
			case x.Kind == decode.Battery:
				if h.Battery == nil {
					b := v
					h.Battery = &b
				}
				continue
			}
			mt, ok := meters[k]
			if !ok { // meter deleted by the farm: drop quietly
				continue
			}
			ids, tss, vals = append(ids, mt.id), append(tss, it.ts), append(vals, v)
			if t, ok := latestTS[k]; !ok || !it.ts.Before(t) {
				latest[k], latestTS[k] = v, it.ts
			}
			if (mt.min != nil && v < *mt.min) || (mt.max != nil && v > *mt.max) {
				alert = true
			} else if slices.Contains(meterkind.Livestock, mt.kind) {
				livestock = true // collar heat/illness and barn THI are judged on every new reading (M12-B5)
			}
		}
	}
	if h.Battery != nil && (*h.Battery < 0 || *h.Battery > 100) {
		h.Battery = nil
	}

	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(c)
	if len(ids) > 0 {
		tag, err := tx.Exec(c, `INSERT INTO readings(org_id, meter_id, ts, value, source, device_id)
			SELECT DISTINCT ON (x.meter_id, x.ts) $1::uuid, x.meter_id, x.ts, x.value, 'sensor', $2::uuid
			FROM unnest($3::uuid[], $4::timestamptz[], $5::numeric[]) AS x(meter_id, ts, value)
			WHERE NOT EXISTS (SELECT 1 FROM readings r WHERE r.org_id=$1 AND r.meter_id=x.meter_id AND r.ts=x.ts AND r.source='sensor' AND r.deleted_at IS NULL)`,
			dv.Org, dv.ID, ids, tss, vals)
		if err != nil {
			return res, err
		}
		res.Accepted = int(tag.RowsAffected())
		res.Duplicates = len(ids) - res.Accepted
		if _, err := tx.Exec(c, `UPDATE meters mt SET last_value=x.value, last_ts=x.ts
			FROM (SELECT DISTINCT ON (meter_id) meter_id, ts, value FROM unnest($2::uuid[], $3::timestamptz[], $4::numeric[]) AS u(meter_id, ts, value)
				ORDER BY meter_id, ts DESC) x
			WHERE mt.id=x.meter_id AND mt.org_id=$1 AND (mt.last_ts IS NULL OR mt.last_ts <= x.ts)`, dv.Org, ids, tss, vals); err != nil {
			return res, err
		}
		// an hour meter on an asset moves the asset's hours (the maintenance job opens service tasks)
		if _, err := tx.Exec(c, `UPDATE assets a SET hour_meter=mt.last_value, version=a.version+1 FROM meters mt
			WHERE mt.org_id=$1 AND mt.id = ANY($2) AND mt.kind='machine_hours' AND mt.target_type='asset' AND a.id=mt.target_id
			  AND a.org_id=$1 AND a.hour_meter < mt.last_value`, dv.Org, ids); err != nil {
			return res, err
		}
	}
	if err := afterIngest(c, tx, dv.Org, dv.ID, latest, ids); err != nil {
		return res, err
	}
	if err := coldchain.CheckMeters(c, tx, dv.Org, ids); err != nil { // a logger on a trip: excursion at once (M13-B4)
		return res, err
	}
	if _, err := tx.Exec(c, `UPDATE devices SET last_seen=now(), battery=coalesce($3, battery), rssi=coalesce($4, rssi), snr=coalesce($5, snr)
		WHERE id=$1 AND org_id=$2`, dv.ID, dv.Org, h.Battery, h.RSSI, h.SNR); err != nil {
		return res, err
	}
	wasSilent := dv.LastSeen == nil || dv.LastSeen.Before(now.Add(-6*time.Hour))
	if !alert && !wasSilent && livestock {
		// collars report every few minutes: one queued run per org is enough (it reads every collar's latest data)
		var queued bool
		if err := tx.QueryRow(c, `SELECT EXISTS (SELECT 1 FROM jobs WHERE kind=$1 AND status='queued' AND payload->>'org_id'=$2)`,
			JobAlerts, dv.Org.String()).Scan(&queued); err != nil {
			return res, err
		}
		alert = !queued
	}
	if alert || wasSilent {
		if err := jobs.Enqueue(c, tx, JobAlerts, AlertJob{OrgID: dv.Org}); err != nil {
			return res, err
		}
	}
	return res, tx.Commit(c)
}

// ---------------------------------------------------------------- network-server webhooks

// uplink is what both adapters extract: the devEUI, time, decoded object (if the network server decoded it)
// and the raw payload.
type uplink struct {
	devEUI  string
	ts      time.Time
	object  map[string]any
	payload []byte
	rssi    *float64
	snr     *float64
}

func (m *Module) webhook(c fiber.Ctx, u uplink) error {
	org := c.Locals(keyOrg).(uuid.UUID)
	var dv device
	var status string
	err := m.d.DB.QueryRow(c, `SELECT id, org_id, model_id, name, ext_id, last_seen, status FROM devices
		WHERE org_id=$1 AND ext_id=$2 AND deleted_at IS NULL`, org, normExt(u.devEUI)).Scan(&dv.ID, &dv.Org, &dv.Model, &dv.Name, &dv.Ext, &dv.LastSeen, &status)
	if errors.Is(err, pgx.ErrNoRows) || status == "disabled" {
		// a network server sends every device of its application; unknown ones are not an error
		return c.Status(202).JSON(fiber.Map{"accepted": 0, "ignored": "unknown_device"})
	}
	if err != nil {
		return err
	}
	it := item{ts: u.ts, payload: u.payload}
	if vals := numbers(u.object); len(vals) > 0 {
		it.values, it.payload = vals, nil
	}
	if it.values == nil && it.payload == nil {
		return c.Status(202).JSON(fiber.Map{"accepted": 0, "ignored": "empty"})
	}
	res, err := m.store(c, dv, []item{it}, health{RSSI: u.rssi, SNR: u.snr})
	if err != nil {
		return err
	}
	return c.Status(202).JSON(res)
}

// numbers keeps the numeric fields of a network-server decoded object.
func numbers(o map[string]any) map[string]float64 {
	out := map[string]float64{}
	for k, v := range o {
		if f, ok := v.(float64); ok {
			out[k] = f
		}
	}
	return out
}

type rx struct {
	RSSI *float64 `json:"rssi"`
	SNR  *float64 `json:"snr"`
}

func best(rs []rx) (rssi, snr *float64) {
	for _, r := range rs {
		if r.RSSI != nil && (rssi == nil || *r.RSSI > *rssi) {
			rssi, snr = r.RSSI, r.SNR
		}
	}
	return
}

func (m *Module) chirpstack(c fiber.Ctx) error {
	if ev := c.Query("event", "up"); ev != "up" {
		return c.SendStatus(204) // join/status/ack/txack/log events carry no readings
	}
	var in struct {
		Time       string                  `json:"time"`
		DeviceInfo struct{ DevEui string } `json:"deviceInfo"`
		Data       string                  `json:"data"`
		Object     map[string]any          `json:"object"`
		RxInfo     []rx                    `json:"rxInfo"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil || in.DeviceInfo.DevEui == "" {
		return bad()
	}
	u := uplink{devEUI: in.DeviceInfo.DevEui, object: in.Object}
	u.ts, _ = time.Parse(time.RFC3339Nano, in.Time)
	if in.Data != "" {
		p, err := base64.StdEncoding.DecodeString(in.Data)
		if err != nil {
			return bad()
		}
		u.payload = p
	}
	u.rssi, u.snr = best(in.RxInfo)
	return m.webhook(c, u)
}

func (m *Module) ttn(c fiber.Ctx) error {
	var in struct {
		EndDeviceIDs struct {
			DevEUI string `json:"dev_eui"`
		} `json:"end_device_ids"`
		ReceivedAt string `json:"received_at"`
		Uplink     *struct {
			FrmPayload string         `json:"frm_payload"`
			Decoded    map[string]any `json:"decoded_payload"`
			RxMetadata []rx           `json:"rx_metadata"`
		} `json:"uplink_message"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil || in.EndDeviceIDs.DevEUI == "" {
		return bad()
	}
	if in.Uplink == nil {
		return c.SendStatus(204)
	}
	u := uplink{devEUI: in.EndDeviceIDs.DevEUI, object: in.Uplink.Decoded}
	u.ts, _ = time.Parse(time.RFC3339Nano, in.ReceivedAt)
	if in.Uplink.FrmPayload != "" {
		p, err := base64.StdEncoding.DecodeString(in.Uplink.FrmPayload)
		if err != nil {
			return bad()
		}
		u.payload = p
	}
	u.rssi, u.snr = best(in.Uplink.RxMetadata)
	return m.webhook(c, u)
}
