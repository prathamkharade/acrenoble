// Package sensors is M10 (RULES §10, DATA_MODEL §Assets): the sensor-model catalogue (admin), an org's devices
// with per-device tokens and one meter per metric, ingest keys for LoRaWAN network-server webhooks, the ingest
// endpoints (ingest.go) and the rollup/retention/partition job (jobs.go). Sensor readings land in the same
// meters/readings tables as manual ones, so every report reads them without knowing where they came from.
// Alert rules on sensors (out of range, silent, battery) live with the other rules in internal/insights.
package sensors

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
	"app/internal/platform/secure"
	"app/internal/sensors/decode"
)

type Module struct {
	d          *kit.Deps
	vendorOnce sync.Once
	vendor     *http.Client
}

// JobAlerts is enqueued by ingest when a value is outside a meter's alert bounds; the worker runs the
// sensor alert rules for that org (internal/insights.RunSensorAlerts).
const JobAlerts = "sensors.alerts"

type AlertJob struct {
	OrgID uuid.UUID `json:"org_id"`
}

// Register mounts the org routes. group(prefix) must return a router that already runs Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d: d}
	r := group("/sensor-models")
	r.Get("/", perm.Require("sensors.view"), m.listModels)

	r = group("/devices")
	r.Get("/", perm.Require("sensors.view"), m.listDevices)
	r.Post("/", perm.Require("sensors.create"), m.createDevice)
	r.Get("/:id", perm.Require("sensors.view"), m.getDevice)
	r.Patch("/:id", perm.Require("sensors.edit"), m.updateDevice)
	r.Delete("/:id", perm.Require("sensors.delete"), m.deleteDevice)
	r.Post("/:id/token", perm.Require("sensors.edit"), m.rotateToken)
	registerAutomation(group, r, m)
	registerVendor(group, m)

	r = group("/ingest-keys")
	r.Get("/", perm.Require("sensors.view"), m.listKeys)
	r.Post("/", perm.Require("sensors.create"), m.createKey)
	r.Patch("/:id", perm.Require("sensors.edit"), m.updateKey)
	r.Delete("/:id", perm.Require("sensors.delete"), m.deleteKey)
}

func notFound() error { return httpx.ErrNotFound }
func bad() error      { return httpx.Err(400, "bad_request", "Malformed request body") }
func validation(f map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: f}
}

func idParam(c fiber.Ctx) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return id, notFound()
	}
	return id, nil
}

func sendJSON(c fiber.Ctx, status int, j json.RawMessage) error {
	c.Status(status).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

// Tokens: "dv_" device tokens and "ik_" ingest keys; only a keyed hash is stored.
func newToken(prefix string) string { return prefix + secure.RandomToken(24) }

func (m *Module) hash(kind, tok string) []byte { return m.d.Keys.Index(kind, tok) }

// ---------------------------------------------------------------- catalogue (org view)

type model struct {
	ID       uuid.UUID        `json:"id"`
	Code     string           `json:"code"`
	Decoder  string           `json:"decoder"`
	Metrics  []decode.Metric  `json:"metrics"`
	Commands []decode.Command `json:"commands"`
}

func loadModel(c context.Context, q db.Querier, id uuid.UUID) (model, error) {
	var x model
	var raw, cmds []byte
	err := q.QueryRow(c, `SELECT id, code, decoder, metrics, commands FROM sensor_models WHERE id=$1`, id).Scan(&x.ID, &x.Code, &x.Decoder, &raw, &cmds)
	if err != nil {
		return x, err
	}
	if err := json.Unmarshal(cmds, &x.Commands); err != nil {
		return x, err
	}
	return x, json.Unmarshal(raw, &x.Metrics)
}

func (m *Module) listModels(c fiber.Ctx) error {
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(to_jsonb(t) - 'version' ORDER BY t.vendor, t.model), '[]'::jsonb)
		FROM sensor_models t WHERE t.active`).Scan(&j)
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderCacheControl, "private, max-age=300")
	return c.JSON(fiber.Map{"items": j})
}

// ---------------------------------------------------------------- devices

const deviceSel = `to_jsonb(t) - 'org_id' - 'token_hash' || jsonb_build_object(
	'model', (SELECT jsonb_build_object('id', sm.id, 'code', sm.code, 'vendor', sm.vendor, 'model', sm.model, 'transport', sm.transport,
			'actuator', jsonb_array_length(sm.commands) > 0)
		FROM sensor_models sm WHERE sm.id=t.model_id),
	'silent', t.status='active' AND (t.last_seen IS NULL OR t.last_seen < now() - interval '6 hours'),
	'meters', (SELECT coalesce(jsonb_agg(jsonb_build_object('id', mt.id, 'metric_key', mt.metric_key, 'kind', mt.kind, 'name', mt.name,
		'unit', mt.unit, 'cumulative', mt.cumulative, 'last_value', mt.last_value, 'last_ts', mt.last_ts,
		'alert_min', mt.alert_min, 'alert_max', mt.alert_max) ORDER BY mt.name), '[]'::jsonb)
		FROM meters mt WHERE mt.device_id=t.id AND mt.deleted_at IS NULL))`

var deviceSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"status": {Column: "t.status", Type: listquery.Text}, "model_id": {Column: "t.model_id", Type: listquery.UUID},
		"farm_id": {Column: "t.farm_id", Type: listquery.UUID}, "target_id": {Column: "t.target_id", Type: listquery.UUID}},
	Sorts: map[string]listquery.Field{"name": {Column: "t.name", Type: listquery.Text}, "last_seen": {Column: "t.last_seen", Type: listquery.Time},
		"updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "name", IDColumn: "t.id",
}

func scope(c fiber.Ctx, next int) (string, []any) {
	s, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "t.farm_id"}, next)
	if s == "" {
		return "", nil
	}
	return " AND " + s, args
}

// listDevices: ?silent=true lists active devices not heard from in 6 h (or never).
func (m *Module) listDevices(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, deviceSpec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	cond := "t.org_id = $1 AND t.deleted_at IS NULL"
	if c.Query("silent") == "true" {
		cond += " AND t.status='active' AND (t.last_seen IS NULL OR t.last_seen < now() - interval '6 hours')"
	}
	sc, sargs := scope(c, 2)
	sql, args := q.SQL("SELECT ("+deviceSel+"), "+q.SortColumn()+", t.id FROM devices t", cond+sc, append([]any{httpx.OrgID(c)}, sargs...)...)
	rows, err := m.d.DB.Query(c, sql, args...)
	if err != nil {
		return err
	}
	type row struct {
		J    json.RawMessage
		Sort any
		ID   uuid.UUID
	}
	items, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
		var x row
		return x, r.Scan(&x.J, &x.Sort, &x.ID)
	})
	if err != nil {
		return err
	}
	p := listquery.MakePage(q, items, func(x row) (any, string) { return x.Sort, x.ID.String() })
	out := listquery.Page[json.RawMessage]{Items: make([]json.RawMessage, len(p.Items)), NextCursor: p.NextCursor, HasMore: p.HasMore}
	for i, x := range p.Items {
		out.Items[i] = x.J
	}
	return c.JSON(out)
}

func fetchDevice(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	sc, sargs := scope(c, 3)
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+deviceSel+` FROM devices t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	return j, err
}

func (m *Module) getDevice(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	j, err := fetchDevice(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

type bounds struct {
	Min *float64 `json:"min"`
	Max *float64 `json:"max"`
}

type deviceIn struct {
	ID         *uuid.UUID        `json:"id"`
	ModelID    *uuid.UUID        `json:"model_id"`
	ExtID      *string           `json:"ext_id"`
	Name       *string           `json:"name"`
	FarmID     *uuid.UUID        `json:"farm_id"`
	TargetType *string           `json:"target_type"`
	TargetID   *uuid.UUID        `json:"target_id"`
	Status     *string           `json:"status"`
	Notes      *string           `json:"notes"`
	Alerts     map[string]bounds `json:"alerts"` // per metric key; overrides the model's default bounds
	Version    int               `json:"version"`
	// null or "" clears; a vendor connection (vendor-api models) and a downlink key (ingest key with downlink settings)
	ConnectionID  optID `json:"connection_id"`
	DownlinkKeyID optID `json:"downlink_key_id"`
}

// optID tells "absent" (set=false) from null / "" (set, clear) and an id.
type optID struct {
	set bool
	v   string
}

func (o *optID) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		return nil
	}
	return json.Unmarshal(b, &o.v)
}

// links checks connection_id / downlink_key_id against the org and puts them in set (nil = clear).
func links(c fiber.Ctx, q db.Querier, org uuid.UUID, in *deviceIn, f map[string]string, set map[string]any) error {
	for _, l := range []struct {
		v     optID
		col   string
		check string
	}{
		{in.ConnectionID, "connection_id", `SELECT 1 FROM vendor_connections WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`},
		{in.DownlinkKeyID, "downlink_key_id", `SELECT 1 FROM ingest_keys WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL AND network IS NOT NULL`},
	} {
		if !l.v.set {
			continue
		}
		if l.v.v == "" {
			set[l.col] = nil
			continue
		}
		id, err := uuid.Parse(l.v.v)
		if err != nil {
			f[l.col] = "invalid"
			continue
		}
		ok, err := exists(c, q, l.check, id, org)
		if err != nil {
			return err
		}
		if !ok {
			f[l.col] = "invalid"
			continue
		}
		set[l.col] = id
	}
	return nil
}

var extRe = regexp.MustCompile(`^[0-9a-z_-]{4,64}$`)

// normExt lower-cases a devEUI and drops ':' separators ("70:B3:D5…" → "70b3d5…").
func normExt(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
}

var targetTables = map[string]string{"feature": "features", "field": "fields", "plot": "plots", "asset": "assets",
	"animal": "animals", "animal_group": "animal_groups", "trip": "trips"} // animals since M12-B5 (collars), trips M13-B4 (cold-chain logger)

// target resolves the placement and returns its farm.
func target(c fiber.Ctx, q db.Querier, typ *string, id *uuid.UUID, f map[string]string) (*uuid.UUID, error) {
	if typ == nil || *typ == "" {
		return nil, nil
	}
	table, ok := targetTables[*typ]
	if !ok || id == nil {
		f["target_type"] = "invalid"
		return nil, nil
	}
	var farm uuid.UUID
	err := q.QueryRow(c, `SELECT farm_id FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, *id, httpx.OrgID(c)).Scan(&farm)
	if errors.Is(err, pgx.ErrNoRows) {
		f["target_id"] = "invalid"
		return nil, nil
	}
	return &farm, err
}

func name(s *string, f map[string]string) string {
	if s == nil {
		f["name"] = "required"
		return ""
	}
	n := strings.TrimSpace(*s)
	if n == "" || len([]rune(n)) > 120 {
		f["name"] = "invalid"
	}
	return n
}

var errSensorLimit = &httpx.APIError{Status: 422, Code: "plan_limit_reached",
	Message: "Your plan's sensor limit is reached. Ask us to upgrade the plan.", Fields: map[string]string{"plan": "max_sensors"}}

// checkSensorLimit locks the org row so two concurrent creates cannot both pass. Disabled devices still count.
func checkSensorLimit(c fiber.Ctx, q db.Querier, org uuid.UUID) error {
	var limit *int
	if err := q.QueryRow(c, `SELECT p.max_sensors FROM orgs o LEFT JOIN plans p ON p.id=o.plan_id WHERE o.id=$1 FOR UPDATE OF o`, org).Scan(&limit); err != nil {
		return err
	}
	if limit == nil {
		return nil
	}
	var n int
	if err := q.QueryRow(c, `SELECT count(*) FROM devices WHERE org_id=$1 AND deleted_at IS NULL`, org).Scan(&n); err != nil {
		return err
	}
	if n >= *limit {
		return errSensorLimit
	}
	return nil
}

func validBounds(b bounds) bool { return b.Min == nil || b.Max == nil || *b.Min < *b.Max }

// createDevice adds a device and one meter per metric (battery goes on the device). The token is in the
// response once and never again (rotate with POST /devices/:id/token).
func (m *Module) createDevice(c fiber.Ctx) error {
	var in deviceIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	q := m.d.DB
	f := map[string]string{}
	var mod model
	if in.ModelID == nil {
		f["model_id"] = "required"
	} else if x, err := loadModel(c, q, *in.ModelID); errors.Is(err, pgx.ErrNoRows) {
		f["model_id"] = "invalid"
	} else if err != nil {
		return err
	} else {
		mod = x
	}
	ext := ""
	if in.ExtID != nil {
		ext = normExt(*in.ExtID)
	}
	if !extRe.MatchString(ext) {
		f["ext_id"] = "invalid"
	}
	nm := name(in.Name, f)
	farm, err := target(c, q, in.TargetType, in.TargetID, f)
	if err != nil {
		return err
	}
	if farm == nil && in.FarmID != nil {
		farm = in.FarmID
	}
	if farm == nil { // default: the org's only farm
		var only uuid.UUID
		if err := q.QueryRow(c, `SELECT id FROM farms WHERE org_id=$1 AND deleted_at IS NULL`, org).Scan(&only); err == nil {
			farm = &only
		}
	}
	if farm == nil {
		f["farm_id"] = "required"
	} else if ok, err := exists(c, q, `SELECT 1 FROM farms WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, *farm, org); err != nil {
		return err
	} else if !ok {
		f["farm_id"] = "invalid"
	}
	if farm != nil {
		if sc, sargs := scope(c, 2); sc != "" {
			if ok, err := exists(c, q, `SELECT 1 FROM farms t WHERE t.id=$1`+sc, append([]any{*farm}, sargs...)...); err != nil {
				return err
			} else if !ok {
				f["farm_id"] = "invalid"
			}
		}
	}
	keys := map[string]decode.Metric{}
	for _, x := range mod.Metrics {
		keys[x.Key] = x
	}
	for k, b := range in.Alerts {
		if x, ok := keys[k]; !ok || x.Kind == decode.Battery || !validBounds(b) {
			f["alerts."+k] = "invalid"
		}
	}
	notes := ""
	if in.Notes != nil {
		notes = strings.TrimSpace(*in.Notes)
		if len([]rune(notes)) > 2000 {
			f["notes"] = "too_long"
		}
	}
	ln := map[string]any{}
	if err := links(c, q, org, &in, f, ln); err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	tok := newToken("dv_")
	tx, err := q.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if err := checkSensorLimit(c, tx, org); err != nil {
		return err
	}
	if ok, err := exists(c, tx, `SELECT 1 FROM devices WHERE org_id=$1 AND ext_id=$2 AND deleted_at IS NULL`, org, ext); err != nil {
		return err
	} else if ok {
		return &httpx.APIError{Status: 409, Code: "already_exists", Message: "A device with this id is already registered", Fields: map[string]string{"ext_id": "taken"}}
	}
	id := uuid.Must(uuid.NewV7())
	if in.ID != nil {
		id = *in.ID
	}
	var tt *string
	var tid *uuid.UUID
	if in.TargetType != nil && *in.TargetType != "" {
		tt, tid = in.TargetType, in.TargetID
	}
	if _, err := tx.Exec(c, `INSERT INTO devices(id, org_id, farm_id, model_id, ext_id, name, token_hash, target_type, target_id, notes, created_by, updated_by,
			connection_id, downlink_key_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11,$12,$13)`, id, org, *farm, mod.ID, ext, nm, m.hash("device", tok), tt, tid, notes, by,
		ln["connection_id"], ln["downlink_key_id"]); err != nil {
		return err
	}
	for _, x := range mod.Metrics {
		if x.Kind == decode.Battery {
			continue
		}
		lo, hi := x.AlertMin, x.AlertMax
		if b, ok := in.Alerts[x.Key]; ok {
			lo, hi = b.Min, b.Max
		}
		label := x.Label
		if label == "" {
			label = x.Key
		}
		mn := []rune(nm + " · " + label)
		if len(mn) > 120 {
			mn = mn[:120]
		}
		if _, err := tx.Exec(c, `INSERT INTO meters(org_id, farm_id, kind, name, unit, cumulative, target_type, target_id, device_id, metric_key,
				alert_min, alert_max, created_by, updated_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$13)`,
			org, *farm, x.Kind, string(mn), x.Unit, x.IsCumulative(), tt, tid, id, x.Key, lo, hi, by); err != nil {
			return err
		}
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "devices", EntityID: id, Op: "create", By: by,
		Diff: map[string]any{"model": mod.Code, "ext_id": ext, "name": nm}}); err != nil {
		return err
	}
	j, err := fetchDevice(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 201, withToken(j, tok))
}

func withToken(j json.RawMessage, tok string) json.RawMessage {
	var o map[string]any
	_ = json.Unmarshal(j, &o)
	o["token"] = tok
	b, _ := json.Marshal(o)
	return b
}

func exists(c fiber.Ctx, q db.Querier, sql string, args ...any) (bool, error) {
	var one int
	err := q.QueryRow(c, sql, args...).Scan(&one)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// lockDevice locks a visible device row and checks the version.
func lockDevice(c fiber.Ctx, tx pgx.Tx, id uuid.UUID, version int) (cur map[string]any, err error) {
	sc, sargs := scope(c, 3)
	var j []byte
	var v int
	err = tx.QueryRow(c, `SELECT to_jsonb(t) - 'token_hash', t.version FROM devices t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`+sc+` FOR UPDATE`,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&j, &v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	if version != 0 && version != v {
		return nil, httpx.Err(409, "version_conflict", "Someone else changed this. Reload and try again.")
	}
	_ = json.Unmarshal(j, &cur)
	return cur, nil
}

// updateDevice: name, status (active/disabled), placement and notes; placement also moves its meters.
func (m *Module) updateDevice(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in deviceIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	if in.ModelID != nil || in.ExtID != nil {
		return validation(map[string]string{"model_id": "read_only"})
	}
	f, set := map[string]string{}, map[string]any{}
	if in.Name != nil {
		set["name"] = name(in.Name, f)
	}
	if in.Status != nil {
		if *in.Status != "active" && *in.Status != "disabled" {
			f["status"] = "invalid"
		}
		set["status"] = *in.Status
	}
	if in.Notes != nil {
		n := strings.TrimSpace(*in.Notes)
		if len([]rune(n)) > 2000 {
			f["notes"] = "too_long"
		}
		set["notes"] = n
	}
	moved := in.TargetType != nil
	var farm *uuid.UUID
	if moved {
		if farm, err = target(c, m.d.DB, in.TargetType, in.TargetID, f); err != nil {
			return err
		}
		if *in.TargetType == "" {
			set["target_type"], set["target_id"] = nil, nil
		} else {
			set["target_type"], set["target_id"] = *in.TargetType, in.TargetID
		}
		if farm != nil {
			set["farm_id"] = *farm
		}
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	if err := links(c, m.d.DB, org, &in, f, set); err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	cur, err := lockDevice(c, tx, id, in.Version)
	if err != nil {
		return err
	}
	cols, args := []string{}, []any{id, org, by}
	diff := map[string]any{}
	for k, v := range set {
		args = append(args, v)
		cols = append(cols, k+"=$"+itoa(len(args)))
		diff[k] = map[string]any{"from": cur[k], "to": v}
	}
	if len(cols) > 0 {
		if _, err := tx.Exec(c, `UPDATE devices SET `+strings.Join(cols, ",")+`, version=version+1, updated_by=$3 WHERE id=$1 AND org_id=$2`, args...); err != nil {
			return err
		}
	}
	if moved {
		// M13-B4: a logger leaving a trip leaves its meters (and readings) with that trip: they stop taking readings
		// (no metric key) and the device gets fresh meters for its new place, so a trip's cold-chain record stays whole.
		rows, err := tx.Query(c, `UPDATE meters m SET metric_key=NULL, version=m.version+1, updated_by=$3
			FROM (SELECT id, metric_key FROM meters WHERE org_id=$2 AND device_id=$1 AND target_type='trip' AND metric_key IS NOT NULL
				AND deleted_at IS NULL AND target_id IS DISTINCT FROM $4::uuid FOR UPDATE) o
			WHERE m.id=o.id RETURNING m.id, o.metric_key`, id, org, by, in.TargetID)
		if err != nil {
			return err
		}
		type kept struct {
			ID  uuid.UUID
			Key string
		}
		old, err := pgx.CollectRows(rows, pgx.RowToStructByPos[kept])
		if err != nil {
			return err
		}
		for _, o := range old {
			if _, err := tx.Exec(c, `INSERT INTO meters(org_id, farm_id, kind, name, unit, cumulative, target_type, target_id, device_id, metric_key,
					alert_min, alert_max, created_by, updated_by)
				SELECT org_id, farm_id, kind, name, unit, cumulative, target_type, target_id, device_id, $2, alert_min, alert_max, $3, $3
				FROM meters WHERE id=$1`, o.ID, o.Key, by); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(c, `UPDATE meters SET target_type=d.target_type, target_id=d.target_id, farm_id=d.farm_id, version=meters.version+1, updated_by=$3
			FROM devices d WHERE d.id=$1 AND d.org_id=$2 AND meters.device_id=d.id AND meters.deleted_at IS NULL AND meters.metric_key IS NOT NULL`, id, org, by); err != nil {
			return err
		}
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "devices", EntityID: id, Op: "update", By: by, Diff: diff}); err != nil {
		return err
	}
	j, err := fetchDevice(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// deleteDevice soft-deletes the device; its meters and readings stay (history, reports). Its token stops working.
func (m *Module) deleteDevice(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := lockDevice(c, tx, id, 0); err != nil {
		return err
	}
	// the token hash is replaced so a deleted device can never authenticate again
	if _, err := tx.Exec(c, `UPDATE devices SET deleted_at=now(), status='disabled', token_hash=$3, updated_by=$4 WHERE id=$1 AND org_id=$2`,
		id, org, m.hash("device", newToken("x_")), by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "devices", EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (m *Module) rotateToken(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tok := newToken("dv_")
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := lockDevice(c, tx, id, 0); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE devices SET token_hash=$3, version=version+1, updated_by=$4 WHERE id=$1 AND org_id=$2`, id, org, m.hash("device", tok), by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "devices", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"token": "rotated"}}); err != nil {
		return err
	}
	j, err := fetchDevice(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 200, withToken(j, tok))
}

// ---------------------------------------------------------------- ingest keys

func (m *Module) listKeys(c fiber.Ctx) error {
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(jsonb_build_object('id', id, 'name', name, 'last_used_at', last_used_at,
		'created_at', created_at, 'network', network, 'downlink_url', downlink_url, 'downlink_app', downlink_app) ORDER BY created_at DESC), '[]'::jsonb) FROM ingest_keys WHERE org_id=$1 AND deleted_at IS NULL`, httpx.OrgID(c)).Scan(&j)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": j})
}

func (m *Module) createKey(c fiber.Ctx) error {
	var in keyIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f := map[string]string{}
	nm := name(in.Name, f)
	if len([]rune(nm)) > 80 {
		f["name"] = "invalid"
	}
	dl, err := m.downlink(&in, f)
	if err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tok := newToken("ik_")
	var id uuid.UUID
	if err := m.d.DB.QueryRow(c, `INSERT INTO ingest_keys(org_id, name, token_hash, created_by, network, downlink_url, downlink_app, downlink_token)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id`,
		org, nm, m.hash("ingest", tok), by, dl.network, dl.url, dl.app, dl.token).Scan(&id); err != nil {
		return err
	}
	if err := history.Record(c, m.d.DB, history.Entry{OrgID: org, Entity: "ingest_keys", EntityID: id, Op: "create", By: by}); err != nil {
		return err
	}
	return c.Status(201).JSON(fiber.Map{"id": id, "name": nm, "token": tok})
}

// keyIn: downlink settings (M10b) are all-or-nothing; network "" clears them on update.
type keyIn struct {
	Name          *string `json:"name"`
	Network       *string `json:"network"` // chirpstack | ttn
	DownlinkURL   *string `json:"downlink_url"`
	DownlinkApp   *string `json:"downlink_app"` // TTN: "application-id/webhook-id"
	DownlinkToken *string `json:"downlink_token"`
}

type downlinkCfg struct {
	set          bool
	network, url *string
	app          *string
	token        []byte
}

var appRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}(/[a-z0-9][a-z0-9_-]{0,63})?$`)

func (m *Module) downlink(in *keyIn, f map[string]string) (downlinkCfg, error) {
	var d downlinkCfg
	if in.Network == nil {
		return d, nil
	}
	d.set = true
	if *in.Network == "" {
		return d, nil
	}
	n := *in.Network
	if n != "chirpstack" && n != "ttn" {
		f["network"] = "invalid"
		return d, nil
	}
	d.network = &n
	if in.DownlinkURL == nil {
		f["downlink_url"] = "required"
	} else if u, err := url.Parse(strings.TrimSpace(*in.DownlinkURL)); err != nil || u.Host == "" || len(*in.DownlinkURL) > 200 ||
		!(u.Scheme == "https" || (u.Scheme == "http" && !m.d.Cfg.IsProd())) || u.User != nil || u.RawQuery != "" {
		f["downlink_url"] = "invalid" // https only in production
	} else {
		s := strings.TrimRight(u.String(), "/")
		d.url = &s
	}
	if n == "ttn" {
		if in.DownlinkApp == nil || !appRe.MatchString(*in.DownlinkApp) || !strings.Contains(*in.DownlinkApp, "/") {
			f["downlink_app"] = "invalid"
		} else {
			d.app = in.DownlinkApp
		}
	}
	if in.DownlinkToken == nil || len(strings.TrimSpace(*in.DownlinkToken)) < 8 || len(*in.DownlinkToken) > 2000 {
		f["downlink_token"] = "invalid"
	} else {
		enc, err := m.d.Keys.Encrypt([]byte(strings.TrimSpace(*in.DownlinkToken)))
		if err != nil {
			return d, err
		}
		d.token = enc
	}
	return d, nil
}

// updateKey renames a key or sets/clears its downlink settings (the token is write-only).
func (m *Module) updateKey(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in keyIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f := map[string]string{}
	var nm *string
	if in.Name != nil {
		s := name(in.Name, f)
		if len([]rune(s)) > 80 {
			f["name"] = "invalid"
		}
		nm = &s
	}
	dl, err := m.downlink(&in, f)
	if err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tag, err := m.d.DB.Exec(c, `UPDATE ingest_keys SET name=coalesce($3, name),
			network=CASE WHEN $4 THEN $5 ELSE network END, downlink_url=CASE WHEN $4 THEN $6 ELSE downlink_url END,
			downlink_app=CASE WHEN $4 THEN $7 ELSE downlink_app END, downlink_token=CASE WHEN $4 THEN $8 ELSE downlink_token END
		WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org, nm, dl.set, dl.network, dl.url, dl.app, dl.token)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return notFound()
	}
	diff := map[string]any{}
	if nm != nil {
		diff["name"] = *nm
	}
	if dl.set {
		diff["downlink"] = dl.network != nil
	}
	if err := history.Record(c, m.d.DB, history.Entry{OrgID: org, Entity: "ingest_keys", EntityID: id, Op: "update", By: by, Diff: diff}); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func (m *Module) deleteKey(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	tag, err := m.d.DB.Exec(c, `UPDATE ingest_keys SET deleted_at=now(), token_hash=$3 WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`,
		id, org, m.hash("ingest", newToken("x_")))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return notFound()
	}
	if err := history.Record(c, m.d.DB, history.Entry{OrgID: org, Entity: "ingest_keys", EntityID: id, Op: "delete", By: httpx.UserID(c)}); err != nil {
		return err
	}
	return c.SendStatus(204)
}

func itoa(i int) string { return strconv.Itoa(i) }
