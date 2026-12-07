package sensors

// Automation (M10b, RULES §10 "remote pump"): valve/pump commands with a manual confirm, interlocks and an audit
// trail. A model's `commands` make its devices actuators.
//
//	POST /v1/devices/:id/commands      automation.create  request {command, minutes}: interlocks checked → pending
//	POST /v1/commands/:id/confirm      automation.create  second step (≤ 5 min): interlocks checked again → queued
//	POST /v1/commands/:id/cancel       automation.create  pending/queued only
//	GET  /v1/commands[?device_id&status&source], /v1/commands/:id   automation.view (the audit trail)
//	/v1/interlocks                     automation.view/create/edit/delete
//	GET  /v1/ingest/commands           device token: queued commands for HTTP devices (marks them sent)
//	POST /v1/ingest/commands/:id/ack   device token: {ok, error}
//
// Delivery: LoRaWAN devices get a downlink job when the org has an ingest key with downlink settings
// (ChirpStack v4 REST or TTN v3); otherwise the command waits for the device to pull it. A command is acked by
// the device, or by an uplink whose state metric reports the command's expected value. Commands not acked
// within 30 min of the confirm fail (Sweep). On-commands carry a duration: the device switches itself off.
// Stop interlocks queue the model's safe command without a confirm when their meter crosses the value while the
// actuator reports on (unknown state: no automatic stop): on ingest, and every minute (TimedStops), which also
// stops on no reading for max_age_minutes.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/jobs"
	"app/internal/platform/kit"
	"app/internal/platform/listquery"
	"app/internal/platform/perm"
	"app/internal/platform/push"
	"app/internal/sensors/decode"
)

// JobDownlink sends one confirmed command to the org's network server.
const JobDownlink = "sensors.downlink"

type DownlinkJobIn struct {
	OrgID     uuid.UUID `json:"org_id"`
	CommandID uuid.UUID `json:"command_id"`
}

const (
	confirmWindow = 5 * time.Minute
	ackWindow     = 30 * time.Minute
)

func registerAutomation(group func(prefix string) fiber.Router, devices fiber.Router, m *Module) {
	r := devices
	r.Get("/:id/commands", perm.Require("automation.view"), m.deviceCommands)
	r.Post("/:id/commands", perm.Require("automation.create"), m.requestCommand)
	r = group("/commands")
	r.Get("/", perm.Require("automation.view"), m.listCommands)
	r.Get("/:id", perm.Require("automation.view"), m.getCommand)
	r.Post("/:id/confirm", perm.Require("automation.create"), m.confirmCommand)
	r.Post("/:id/cancel", perm.Require("automation.create"), m.cancelCommand)
	r = group("/interlocks")
	r.Get("/", perm.Require("automation.view"), m.listInterlocks)
	r.Post("/", perm.Require("automation.create"), m.createInterlock)
	r.Patch("/:id", perm.Require("automation.edit"), m.updateInterlock)
	r.Delete("/:id", perm.Require("automation.delete"), m.deleteInterlock)
}

// ---------------------------------------------------------------- commands

const commandSel = `to_jsonb(t) - 'org_id' - 'payload' || jsonb_build_object('payload_hex', encode(t.payload, 'hex'),
	'device_name', d.name, 'interlock_name', (SELECT i.name FROM interlocks i WHERE i.id=t.interlock_id))`

var commandSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"device_id": {Column: "t.device_id", Type: listquery.UUID}, "status": {Column: "t.status", Type: listquery.Text},
		"source": {Column: "t.source", Type: listquery.Text}},
	Sorts:       map[string]listquery.Field{"requested_at": {Column: "t.requested_at", Type: listquery.Time}},
	DefaultSort: "-requested_at", IDColumn: "t.id",
}

func devScope(c fiber.Ctx, next int) (string, []any) {
	s, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "d.farm_id"}, next)
	if s == "" {
		return "", nil
	}
	return " AND " + s, args
}

func (m *Module) listCommands(c fiber.Ctx) error {
	q, err := listquery.Parse(c.Query, commandSpec)
	if err != nil {
		return httpx.Err(400, "invalid_query", err.Error())
	}
	sc, sargs := devScope(c, 2)
	sql, args := q.SQL("SELECT ("+commandSel+"), "+q.SortColumn()+", t.id FROM device_commands t JOIN devices d ON d.id=t.device_id",
		"t.org_id = $1"+sc, append([]any{httpx.OrgID(c)}, sargs...)...)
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

// deviceCommands: the device's model commands, its interlock checks right now and the last 20 commands.
func (m *Module) deviceCommands(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	dv, err := m.actuator(c, m.d.DB, id)
	if err != nil {
		return err
	}
	checks, err := blockChecks(c, m.d.DB, dv.org, dv.id)
	if err != nil {
		return err
	}
	var recent json.RawMessage
	if err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(x.j ORDER BY x.at DESC), '[]'::jsonb) FROM (SELECT (`+commandSel+`) j, t.requested_at at
		FROM device_commands t JOIN devices d ON d.id=t.device_id WHERE t.org_id=$1 AND t.device_id=$2 ORDER BY t.requested_at DESC LIMIT 20) x`,
		dv.org, dv.id).Scan(&recent); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"commands": dv.mod.Commands, "checks": checks, "items": recent})
}

func fetchCommand(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	sc, sargs := devScope(c, 3)
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+commandSel+` FROM device_commands t JOIN devices d ON d.id=t.device_id WHERE t.id=$1 AND t.org_id=$2`+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	return j, err
}

func (m *Module) getCommand(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	j, err := fetchCommand(c, m.d.DB, id)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

type actuatorDev struct {
	id, org uuid.UUID
	ext     string
	status  string
	mod     model
}

// actuator loads an org device (in the member's scope) whose model has commands.
func (m *Module) actuator(c fiber.Ctx, q db.Querier, id uuid.UUID) (actuatorDev, error) {
	dv := actuatorDev{id: id, org: httpx.OrgID(c)}
	sc, sargs := devScope(c, 3)
	var modelID uuid.UUID
	err := q.QueryRow(c, `SELECT d.model_id, d.ext_id, d.status FROM devices d WHERE d.id=$1 AND d.org_id=$2 AND d.deleted_at IS NULL`+sc,
		append([]any{id, dv.org}, sargs...)...).Scan(&modelID, &dv.ext, &dv.status)
	if errors.Is(err, pgx.ErrNoRows) {
		return dv, notFound()
	}
	if err != nil {
		return dv, err
	}
	if dv.mod, err = loadModel(c, q, modelID); err != nil {
		return dv, err
	}
	if len(dv.mod.Commands) == 0 {
		return dv, httpx.Err(422, "not_an_actuator", "This device takes no commands")
	}
	return dv, nil
}

// Check is one block interlock evaluated now.
type Check struct {
	ID     uuid.UUID `json:"interlock_id"`
	Name   string    `json:"name"`
	OK     bool      `json:"ok"`
	Value  *float64  `json:"value"`
	Reason string    `json:"reason,omitempty"` // below | above | no_recent_reading
}

func blockChecks(ctx context.Context, q db.Querier, org, device uuid.UUID) ([]Check, error) {
	rows, err := q.Query(ctx, `SELECT i.id, i.name, i.op, i.value::float8, mt.last_value::float8,
			mt.last_ts IS NOT NULL AND mt.last_ts >= now() - make_interval(mins => i.max_age_minutes)
		FROM interlocks i LEFT JOIN meters mt ON mt.id=i.meter_id AND mt.deleted_at IS NULL
		WHERE i.org_id=$1 AND i.device_id=$2 AND i.kind='block' AND i.active AND i.deleted_at IS NULL ORDER BY i.name, i.id`, org, device)
	if err != nil {
		return nil, err
	}
	out := []Check{}
	for rows.Next() {
		var x Check
		var op string
		var lim float64
		var fresh bool
		if err := rows.Scan(&x.ID, &x.Name, &op, &lim, &x.Value, &fresh); err != nil {
			rows.Close()
			return nil, err
		}
		switch {
		case x.Value == nil || !fresh:
			x.Reason = "no_recent_reading"
		case op == "below" && *x.Value < lim, op == "above" && *x.Value > lim:
			x.Reason = op
		default:
			x.OK = true
		}
		out = append(out, x)
	}
	rows.Close()
	return out, rows.Err()
}

func failed(checks []Check) (string, map[string]string) {
	var names []string
	f := map[string]string{}
	for _, x := range checks {
		if !x.OK {
			names = append(names, x.Name)
			f["interlock."+x.ID.String()] = x.Reason
		}
	}
	return strings.Join(names, ", "), f
}

func blockedErr(names string, f map[string]string, id uuid.UUID) error {
	f["command_id"] = id.String()
	return &httpx.APIError{Status: 409, Code: "interlock_blocked", Message: "Blocked by interlock: " + names, Fields: f}
}

func (m *Module) requestCommand(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in struct {
		ID      *uuid.UUID `json:"id"`
		Command string     `json:"command"`
		Minutes *int       `json:"minutes"`
	}
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	// one request at a time per device (row lock)
	if _, err := tx.Exec(c, `SELECT 1 FROM devices WHERE id=$1 AND org_id=$2 FOR UPDATE`, id, org); err != nil {
		return err
	}
	dv, err := m.actuator(c, tx, id)
	if err != nil {
		return err
	}
	if dv.status != "active" {
		return httpx.Err(409, "device_disabled", "This device is disabled")
	}
	cmd, ok := decode.Find(dv.mod.Commands, in.Command)
	f := map[string]string{}
	minutes := 0
	switch {
	case !ok:
		f["command"] = "invalid"
	case cmd.Duration && (in.Minutes == nil || *in.Minutes < 1 || *in.Minutes > decode.MaxMinutes):
		f["minutes"] = "invalid"
	case !cmd.Duration && in.Minutes != nil:
		f["minutes"] = "not_allowed"
	case cmd.Duration:
		minutes = *in.Minutes
	}
	if len(f) > 0 {
		return validation(f)
	}
	if !cmd.Safe {
		var busy bool
		if err := tx.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM device_commands WHERE device_id=$1 AND status IN ('pending','queued','sent'))`, id).Scan(&busy); err != nil {
			return err
		}
		if busy {
			return httpx.Err(409, "command_in_progress", "Another command for this device is not finished yet")
		}
	}
	var checks []Check
	if !cmd.Safe {
		if checks, err = blockChecks(c, tx, org, id); err != nil {
			return err
		}
	}
	names, ff := failed(checks)
	status, reason := "pending", ""
	if names != "" {
		status, reason = "blocked", "Blocked by interlock: "+names
	}
	cid := uuid.Must(uuid.NewV7())
	if in.ID != nil {
		cid = *in.ID
	}
	if err := insertCommand(c, tx, cid, org, id, cmd, minutes, status, "user", nil, reason, &by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "device_commands", EntityID: cid, Op: "create", By: by,
		Diff: map[string]any{"command": cmd.Key, "minutes": minutes, "status": status}}); err != nil {
		return err
	}
	j, err := fetchCommand(c, tx, cid)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	if status == "blocked" {
		return blockedErr(names, ff, cid)
	}
	var out map[string]any
	_ = json.Unmarshal(j, &out)
	out["checks"] = checks
	return c.Status(201).JSON(out)
}

func insertCommand(ctx context.Context, q db.Querier, id, org, device uuid.UUID, cmd decode.Command, minutes int, status, source string,
	interlock *uuid.UUID, reason string, by *uuid.UUID) error {
	p, err := cmd.Payload(minutes)
	if err != nil {
		return err
	}
	var mins *int
	if cmd.Duration {
		mins = &minutes
	}
	var key *string
	if cmd.StateKey != "" {
		key = &cmd.StateKey
	}
	var expires, finished, confirmed any
	switch status {
	case "pending":
		expires = time.Now().Add(confirmWindow)
	case "blocked":
		finished = time.Now()
	case "queued":
		confirmed = time.Now()
	}
	_, err = q.Exec(ctx, `INSERT INTO device_commands(id, org_id, device_id, command, minutes, status, source, fport, payload, expect_key, expect_value,
			interlock_id, reason, requested_by, expires_at, finished_at, confirmed_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
		id, org, device, cmd.Key, mins, status, source, cmd.FPort, p, key, cmd.State, interlock, reason, by, expires, finished, confirmed)
	return err
}

// commandFor locks one of the org's commands (in scope).
func commandFor(c fiber.Ctx, tx pgx.Tx, id uuid.UUID) (device uuid.UUID, command, status string, expires *time.Time, err error) {
	sc, sargs := devScope(c, 3)
	err = tx.QueryRow(c, `SELECT t.device_id, t.command, t.status, t.expires_at FROM device_commands t JOIN devices d ON d.id=t.device_id
		WHERE t.id=$1 AND t.org_id=$2`+sc+` FOR UPDATE OF t`, append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&device, &command, &status, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		err = notFound()
	}
	return
}

func (m *Module) confirmCommand(c fiber.Ctx) error {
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
	device, command, status, expires, err := commandFor(c, tx, id)
	if err != nil {
		return err
	}
	if status != "pending" {
		return httpx.Err(409, "command_not_pending", "This command is "+status)
	}
	if expires != nil && time.Now().After(*expires) {
		if _, err := tx.Exec(c, `UPDATE device_commands SET status='expired', finished_at=now() WHERE id=$1`, id); err != nil {
			return err
		}
		if err := tx.Commit(c); err != nil {
			return err
		}
		return httpx.Err(409, "command_expired", "Not confirmed within 5 minutes. Request it again.")
	}
	dv, err := m.actuator(c, tx, device)
	if err != nil {
		return err
	}
	cmd, _ := decode.Find(dv.mod.Commands, command)
	var names string
	var ff map[string]string
	if !cmd.Safe {
		checks, err := blockChecks(c, tx, org, device)
		if err != nil {
			return err
		}
		names, ff = failed(checks)
	}
	if dv.status != "active" {
		names, ff = "device disabled", map[string]string{}
	}
	if names != "" {
		if _, err := tx.Exec(c, `UPDATE device_commands SET status='blocked', finished_at=now(), confirmed_by=$2, confirmed_at=now(), reason=$3 WHERE id=$1`,
			id, by, "Blocked by interlock: "+names); err != nil {
			return err
		}
	} else {
		if cmd.Safe { // a stop supersedes anything still waiting
			if _, err := tx.Exec(c, `UPDATE device_commands SET status='cancelled', finished_at=now(), reason='superseded by '||$3
				WHERE device_id=$1 AND id<>$2 AND status IN ('pending','queued')`, device, id, cmd.Key); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(c, `UPDATE device_commands SET status='queued', confirmed_by=$2, confirmed_at=now() WHERE id=$1`, id, by); err != nil {
			return err
		}
		if err := dispatch(c, tx, org, device, id); err != nil {
			return err
		}
	}
	st := "queued"
	if names != "" {
		st = "blocked"
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "device_commands", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"status": st}}); err != nil {
		return err
	}
	j, err := fetchCommand(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	if names != "" {
		return blockedErr(names, ff, id)
	}
	return sendJSON(c, 200, j)
}

func (m *Module) cancelCommand(c fiber.Ctx) error {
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
	_, _, status, _, err := commandFor(c, tx, id)
	if err != nil {
		return err
	}
	if status != "pending" && status != "queued" {
		return httpx.Err(409, "command_not_cancellable", "This command is "+status)
	}
	if _, err := tx.Exec(c, `UPDATE device_commands SET status='cancelled', finished_at=now() WHERE id=$1`, id); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "device_commands", EntityID: id, Op: "update", By: by,
		Diff: map[string]any{"status": "cancelled"}}); err != nil {
		return err
	}
	j, err := fetchCommand(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// dispatch queues a downlink job when the device is on LoRaWAN and the org has a network server with downlink
// settings; otherwise the command waits for the device to pull it.
// Vendor-cloud devices (vendor-api models on a connection with a command path) get a vendor command job.
func dispatch(ctx context.Context, q db.Querier, org, device, id uuid.UUID) error {
	var lora, vendor bool
	err := q.QueryRow(ctx, `SELECT sm.transport IN ('lorawan','modbus-gw') AND EXISTS(SELECT 1 FROM ingest_keys k
			WHERE k.org_id=$1 AND k.deleted_at IS NULL AND k.network IS NOT NULL),
			sm.transport='vendor-api' AND EXISTS(SELECT 1 FROM vendor_connections vc WHERE vc.id=d.connection_id AND vc.org_id=$1
				AND vc.deleted_at IS NULL AND vc.active AND vc.command_path IS NOT NULL)
		FROM devices d JOIN sensor_models sm ON sm.id=d.model_id WHERE d.id=$2 AND d.org_id=$1`, org, device).Scan(&lora, &vendor)
	switch {
	case err != nil:
		return err
	case lora:
		return jobs.Enqueue(ctx, q, JobDownlink, DownlinkJobIn{OrgID: org, CommandID: id}, jobs.MaxAttempts(4))
	case vendor:
		return jobs.Enqueue(ctx, q, JobVendorCommand, DownlinkJobIn{OrgID: org, CommandID: id}, jobs.MaxAttempts(4))
	}
	return nil
}

// ---------------------------------------------------------------- ingest side (device token)

func (m *Module) pullCommands(c fiber.Ctx) error {
	dv := c.Locals(keyDevice).(device)
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `WITH s AS (UPDATE device_commands SET status='sent', sent_at=now()
			WHERE org_id=$1 AND device_id=$2 AND status='queued' RETURNING id, command, minutes, fport, payload, requested_at)
		SELECT coalesce(jsonb_agg(jsonb_build_object('id', id, 'command', command, 'minutes', minutes, 'fport', fport,
			'payload_hex', encode(payload, 'hex')) ORDER BY requested_at), '[]'::jsonb) FROM s`, dv.Org, dv.ID).Scan(&j)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": j})
}

func (m *Module) ackCommand(c fiber.Ctx) error {
	dv := c.Locals(keyDevice).(device)
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in struct {
		OK    *bool  `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(c.Body(), &in); err != nil || in.OK == nil {
		return bad()
	}
	reason := []rune(strings.TrimSpace(in.Error))
	if len(reason) > 200 {
		reason = reason[:200]
	}
	st := "acked"
	if !*in.OK {
		st = "failed"
	}
	tag, err := m.d.DB.Exec(c, `UPDATE device_commands SET status=$4, acked_at=CASE WHEN $4='acked' THEN now() END, finished_at=now(),
			reason=CASE WHEN $4='failed' THEN 'device: '||$5 ELSE reason END
		WHERE id=$1 AND org_id=$2 AND device_id=$3 AND status IN ('queued','sent')`, id, dv.Org, dv.ID, st, string(reason))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return notFound()
	}
	return c.SendStatus(204)
}

// afterIngest runs in store()'s transaction: an uplink's state metric acks waiting commands, and stop interlocks on
// the meters just written queue a safe command for actuators that are on.
func afterIngest(ctx context.Context, tx pgx.Tx, org, device uuid.UUID, latest map[string]float64, meters []uuid.UUID) error {
	for k, v := range latest {
		if _, err := tx.Exec(ctx, `UPDATE device_commands SET status='acked', acked_at=now(), finished_at=now()
			WHERE org_id=$1 AND device_id=$2 AND status IN ('queued','sent') AND expect_key=$3 AND expect_value=$4`, org, device, k, v); err != nil {
			return err
		}
	}
	if len(meters) == 0 {
		return nil
	}
	return stops(ctx, tx, org, meters)
}

// stops queues the safe command for actuators that are on whose stop interlock trips. meters != nil: only
// interlocks on those meters (just written; reading past the value). meters == nil: the timed check (every
// minute, TimedStops): a reading past the value, or no reading for max_age_minutes (a silent sensor must not
// leave a pump running blind); an interlock that already stopped its device in the last hour is skipped.
func stops(ctx context.Context, tx pgx.Tx, org uuid.UUID, meters []uuid.UUID) error {
	timed := meters == nil
	rows, err := tx.Query(ctx, `SELECT i.id, i.device_id, i.name, mt.last_value::float8, sm.commands,
			mt.last_value IS NULL OR mt.last_ts IS NULL OR mt.last_ts < now() - make_interval(mins => i.max_age_minutes)
		FROM interlocks i JOIN meters mt ON mt.id=i.meter_id JOIN devices d ON d.id=i.device_id AND d.deleted_at IS NULL AND d.status='active'
		JOIN sensor_models sm ON sm.id=d.model_id
		WHERE i.org_id=$1 AND i.kind='stop' AND i.active AND i.deleted_at IS NULL
		  AND ($2::uuid[] IS NULL OR i.meter_id = ANY($2))
		  AND ((i.op='below' AND mt.last_value < i.value) OR (i.op='above' AND mt.last_value > i.value)
		    OR ($3 AND (mt.last_value IS NULL OR mt.last_ts IS NULL OR mt.last_ts < now() - make_interval(mins => i.max_age_minutes))))
		  AND NOT ($3 AND EXISTS(SELECT 1 FROM device_commands c WHERE c.interlock_id=i.id AND c.source='interlock'
		    AND c.requested_at > now() - interval '1 hour'))`, org, meters, timed)
	if err != nil {
		return err
	}
	type hit struct {
		id, device uuid.UUID
		name       string
		value      *float64
		stale      bool
		cmds       []decode.Command
	}
	var hits []hit
	for rows.Next() {
		var h hit
		var raw []byte
		if err := rows.Scan(&h.id, &h.device, &h.name, &h.value, &raw, &h.stale); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(raw, &h.cmds); err != nil {
			rows.Close()
			return err
		}
		hits = append(hits, h)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, h := range hits {
		var safe *decode.Command
		for i := range h.cmds {
			if h.cmds[i].Safe {
				safe = &h.cmds[i]
				break
			}
		}
		if safe == nil {
			continue
		}
		// on = the state metric reports something other than the safe command's state; unknown = leave it
		var on bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM meters WHERE org_id=$1 AND device_id=$2 AND metric_key=$3 AND deleted_at IS NULL
				AND last_value IS NOT NULL AND last_value IS DISTINCT FROM $4)
			AND NOT EXISTS(SELECT 1 FROM device_commands WHERE device_id=$2 AND command=$5 AND status IN ('pending','queued','sent'))`,
			org, h.device, safe.StateKey, safe.State, safe.Key).Scan(&on); err != nil {
			return err
		}
		if !on {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE device_commands SET status='cancelled', finished_at=now(), reason='superseded by interlock stop'
			WHERE device_id=$1 AND status IN ('pending','queued')`, h.device); err != nil {
			return err
		}
		id := uuid.Must(uuid.NewV7())
		what := "no recent reading"
		if h.value != nil && !(timed && h.stale) {
			what = fmt.Sprintf("reading %g", *h.value)
		}
		reason := fmt.Sprintf("Interlock: %s (%s)", h.name, what)
		iid := h.id
		if err := insertCommand(ctx, tx, id, org, h.device, *safe, 0, "queued", "interlock", &iid, reason, nil); err != nil {
			return err
		}
		if err := history.Record(ctx, tx, history.Entry{OrgID: org, Entity: "device_commands", EntityID: id, Op: "create", Source: "sensor",
			Diff: map[string]any{"command": safe.Key, "interlock": h.name, "timed": timed}}); err != nil {
			return err
		}
		if err := dispatch(ctx, tx, org, h.device, id); err != nil {
			return err
		}
		// TODO 31: a stop is something a person must hear about now: open an alert (pushed to phones).
		var devName string
		if err := tx.QueryRow(ctx, `SELECT name FROM devices WHERE id=$1`, h.device).Scan(&devName); err != nil {
			return err
		}
		dev := h.device
		if err := push.EventAlert(ctx, tx, org, push.Event{Rule: "interlock_stop", Key: id.String(), Severity: "high",
			Entity: "devices", EntityID: &dev, Module: "automation",
			Title: fmt.Sprintf("%s stopped: %s (%s)", devName, h.name, what),
			Params: map[string]any{"command_id": id, "command": safe.Key, "interlock_id": h.id, "interlock": h.name, "value": h.value,
				"stale": timed && h.stale}}); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- downlink job + sweep

// HTTPClient sends downlinks (tests may swap it).
var HTTPClient = &http.Client{Timeout: 15 * time.Second}

// DownlinkJob sends a queued command to the org's network server and marks it sent; a 4xx answer fails the
// command (permanent), other errors retry.
func DownlinkJob(d *kit.Deps) jobs.Handler {
	return func(ctx context.Context, p json.RawMessage) error {
		var j DownlinkJobIn
		if err := json.Unmarshal(p, &j); err != nil {
			return jobs.Permanent{Err: err}
		}
		var ext, network, base string
		var app *string
		var tok []byte
		var fport int
		var payload []byte
		err := d.DB.QueryRow(ctx, `SELECT d.ext_id, t.fport, t.payload, k.network, k.downlink_url, k.downlink_app, k.downlink_token
			FROM device_commands t JOIN devices d ON d.id=t.device_id
			JOIN LATERAL (SELECT * FROM ingest_keys k WHERE k.org_id=t.org_id AND k.deleted_at IS NULL AND k.network IS NOT NULL
				ORDER BY k.id IS NOT DISTINCT FROM d.downlink_key_id DESC, k.created_at DESC LIMIT 1) k ON true
			WHERE t.id=$1 AND t.org_id=$2 AND t.status='queued'`, j.CommandID, j.OrgID).Scan(&ext, &fport, &payload, &network, &base, &app, &tok)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // cancelled, already sent, or no network server any more (the device may still pull it)
		}
		if err != nil {
			return err
		}
		secret, err := d.Keys.Decrypt(tok)
		if err != nil {
			return jobs.Permanent{Err: err}
		}
		status, err := sendDownlink(ctx, network, strings.TrimRight(base, "/"), app, ext, fport, payload, string(secret))
		if err != nil {
			return err
		}
		if status >= 400 && status < 500 {
			_, err := d.DB.Exec(ctx, `UPDATE device_commands SET status='failed', finished_at=now(), reason=$3 WHERE id=$1 AND org_id=$2 AND status='queued'`,
				j.CommandID, j.OrgID, fmt.Sprintf("network server refused the downlink (%d)", status))
			if err != nil {
				return err
			}
			return jobs.Permanent{Err: fmt.Errorf("downlink: %d", status)}
		}
		if status >= 300 {
			return fmt.Errorf("downlink: %d", status)
		}
		_, err = d.DB.Exec(ctx, `UPDATE device_commands SET status='sent', sent_at=now() WHERE id=$1 AND org_id=$2 AND status='queued'`, j.CommandID, j.OrgID)
		return err
	}
}

// sendDownlink: ChirpStack v4 REST API (POST /api/devices/{devEui}/queue) or TTN v3
// (POST /api/v3/as/applications/{app}/webhooks/{webhook}/devices/eui-{devEui}/down/push). The token is never logged.
func sendDownlink(ctx context.Context, network, base string, app *string, ext string, fport int, payload []byte, token string) (int, error) {
	data := base64.StdEncoding.EncodeToString(payload)
	var u string
	var body any
	switch network {
	case "chirpstack":
		u = base + "/api/devices/" + url.PathEscape(ext) + "/queue"
		body = map[string]any{"queueItem": map[string]any{"confirmed": true, "fPort": fport, "data": data}}
	case "ttn":
		if app == nil {
			return 0, jobs.Permanent{Err: errors.New("ttn: no application/webhook")}
		}
		a, wh, _ := strings.Cut(*app, "/")
		u = base + "/api/v3/as/applications/" + url.PathEscape(a) + "/webhooks/" + url.PathEscape(wh) + "/devices/eui-" + url.PathEscape(ext) + "/down/push"
		body = map[string]any{"downlinks": []any{map[string]any{"f_port": fport, "frm_payload": data, "priority": "HIGH", "confirmed": true}}}
	default:
		return 0, jobs.Permanent{Err: errors.New("unknown network " + network)}
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return 0, jobs.Permanent{Err: err}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if network == "chirpstack" {
		req.Header.Set("Grpc-Metadata-Authorization", "Bearer "+token)
	}
	resp, err := HTTPClient.Do(req)
	if err != nil {
		return 0, errors.New("downlink: request failed") // no URL/token in the error (logged by the worker)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	resp.Body.Close()
	return resp.StatusCode, nil
}

// Sweep ends commands nobody confirmed within 5 min and confirmed ones not acked within 30 min.
func Sweep(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error {
		if _, err := pool.Exec(ctx, `UPDATE device_commands SET status='expired', finished_at=now()
			WHERE status='pending' AND expires_at < now()`); err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, `UPDATE device_commands SET status='failed', finished_at=now(), reason='no acknowledgement from the device'
			WHERE status IN ('queued','sent') AND coalesce(confirmed_at, requested_at) < now() - make_interval(mins => $1)`, int(ackWindow.Minutes())); err != nil {
			return err
		}
		if _, err := pool.Exec(ctx, `DELETE FROM ingest_counters WHERE minute < now() - interval '1 hour'`); err != nil {
			return err
		}
		return TimedStops(ctx, pool)
	}
}

// TimedStops evaluates every org's stop interlocks on a timer (TODO 31), so a reading that never arrives, or a
// value written without an uplink of the interlock's own meter, still stops the actuator. One transaction per org.
func TimedStops(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `SELECT DISTINCT org_id FROM interlocks WHERE kind='stop' AND active AND deleted_at IS NULL`)
	if err != nil {
		return err
	}
	orgs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, org := range orgs {
		tx, err := pool.Begin(ctx)
		if err != nil {
			return err
		}
		if err := stops(ctx, tx, org, nil); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

// ---------------------------------------------------------------- interlocks

const interlockSel = `to_jsonb(t) - 'org_id' || jsonb_build_object('device_name', d.name,
	'meter', (SELECT jsonb_build_object('id', mt.id, 'name', mt.name, 'unit', mt.unit, 'last_value', mt.last_value, 'last_ts', mt.last_ts)
		FROM meters mt WHERE mt.id=t.meter_id))`

func (m *Module) listInterlocks(c fiber.Ctx) error {
	sc, sargs := devScope(c, 2)
	args := append([]any{httpx.OrgID(c)}, sargs...)
	cond := ""
	if v := c.Query("device_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return httpx.Err(400, "invalid_query", "device_id")
		}
		args = append(args, id)
		cond = fmt.Sprintf(" AND t.device_id=$%d", len(args))
	}
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg((`+interlockSel+`) ORDER BY d.name, t.name), '[]'::jsonb)
		FROM interlocks t JOIN devices d ON d.id=t.device_id WHERE t.org_id=$1 AND t.deleted_at IS NULL`+sc+cond, args...).Scan(&j)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": j})
}

func fetchInterlock(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	sc, sargs := devScope(c, 3)
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+interlockSel+` FROM interlocks t JOIN devices d ON d.id=t.device_id
		WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`+sc, append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	return j, err
}

type interlockIn struct {
	ID       *uuid.UUID `json:"id"`
	DeviceID *uuid.UUID `json:"device_id"`
	Name     *string    `json:"name"`
	Kind     *string    `json:"kind"`
	MeterID  *uuid.UUID `json:"meter_id"`
	Op       *string    `json:"op"`
	Value    *float64   `json:"value"`
	MaxAge   *int       `json:"max_age_minutes"`
	Active   *bool      `json:"active"`
	Version  int        `json:"version"`
}

func (in *interlockIn) common(f map[string]string) {
	if in.Op != nil && *in.Op != "below" && *in.Op != "above" {
		f["op"] = "invalid"
	}
	if in.MaxAge != nil && (*in.MaxAge < 1 || *in.MaxAge > 10080) {
		f["max_age_minutes"] = "invalid"
	}
	if in.Name != nil {
		name(in.Name, f)
	}
}

func (m *Module) createInterlock(c fiber.Ctx) error {
	var in interlockIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f := map[string]string{}
	nm := name(in.Name, f)
	in.common(f)
	if in.Kind == nil || (*in.Kind != "block" && *in.Kind != "stop") {
		f["kind"] = "invalid"
	}
	if in.Op == nil {
		f["op"] = "required"
	}
	if in.Value == nil {
		f["value"] = "required"
	}
	if in.DeviceID == nil {
		f["device_id"] = "required"
	} else if _, err := m.actuator(c, m.d.DB, *in.DeviceID); err != nil {
		var ae *httpx.APIError
		if !errors.As(err, &ae) {
			return err
		}
		f["device_id"] = "invalid"
	}
	if in.MeterID == nil {
		f["meter_id"] = "required"
	} else if ok, err := exists(c, m.d.DB, `SELECT 1 FROM meters WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, *in.MeterID, org); err != nil {
		return err
	} else if !ok {
		f["meter_id"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	maxAge := 60
	if in.MaxAge != nil {
		maxAge = *in.MaxAge
	}
	active := true
	if in.Active != nil {
		active = *in.Active
	}
	id := uuid.Must(uuid.NewV7())
	if in.ID != nil {
		id = *in.ID
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := tx.Exec(c, `INSERT INTO interlocks(id, org_id, device_id, name, kind, meter_id, op, value, max_age_minutes, active, created_by, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$11)`, id, org, *in.DeviceID, nm, *in.Kind, *in.MeterID, *in.Op, *in.Value, maxAge, active, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "interlocks", EntityID: id, Op: "create", By: by,
		Diff: map[string]any{"name": nm, "kind": *in.Kind, "op": *in.Op, "value": *in.Value}}); err != nil {
		return err
	}
	j, err := fetchInterlock(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 201, j)
}

// updateInterlock: name, op, value, max_age_minutes, active (device, meter and kind are fixed: make a new one).
func (m *Module) updateInterlock(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in interlockIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f := map[string]string{}
	if in.Version == 0 {
		f["version"] = "required"
	}
	if in.DeviceID != nil || in.MeterID != nil || in.Kind != nil {
		f["device_id"] = "read_only"
	}
	in.common(f)
	if len(f) > 0 {
		return validation(f)
	}
	if _, err := fetchInterlock(c, m.d.DB, id); err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	sets, args, diff := []string{}, []any{id, org, in.Version, by}, map[string]any{}
	add := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s=$%d", col, len(args)))
		diff[col] = v
	}
	if in.Name != nil {
		add("name", strings.TrimSpace(*in.Name))
	}
	if in.Op != nil {
		add("op", *in.Op)
	}
	if in.Value != nil {
		add("value", *in.Value)
	}
	if in.MaxAge != nil {
		add("max_age_minutes", *in.MaxAge)
	}
	if in.Active != nil {
		add("active", *in.Active)
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	tag, err := tx.Exec(c, `UPDATE interlocks SET `+strings.Join(append(sets, "version=version+1", "updated_by=$4"), ",")+`
		WHERE id=$1 AND org_id=$2 AND version=$3 AND deleted_at IS NULL`, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.Err(409, "version_conflict", "Someone else changed this. Reload and try again.")
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "interlocks", EntityID: id, Op: "update", By: by, Diff: diff}); err != nil {
		return err
	}
	j, err := fetchInterlock(c, tx, id)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) deleteInterlock(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	if _, err := fetchInterlock(c, m.d.DB, id); err != nil {
		return err
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	if _, err := m.d.DB.Exec(c, `UPDATE interlocks SET deleted_at=now(), updated_by=$3 WHERE id=$1 AND org_id=$2`, id, org, by); err != nil {
		return err
	}
	if err := history.Record(c, m.d.DB, history.Entry{OrgID: org, Entity: "interlocks", EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	return c.SendStatus(204)
}
