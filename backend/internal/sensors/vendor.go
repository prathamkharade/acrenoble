package sensors

// Vendor-cloud connections (M10c-B8, TODO 30/31): solar inverters and pump starters whose data lives in the
// vendor's cloud. One configurable HTTP/JSON adapter instead of code per vendor:
//
//	GET/POST /v1/vendor-connections, PATCH/DELETE /:id   sensors.view/create/edit/delete
//	POST     /v1/vendor-connections/:id/poll             sensors.edit: poll now, answer per device (setup check)
//
// Poll (job sensors.vendor_poll, every minute; each connection every poll_minutes): GET base_url+read_path
// ({ext_id} = the device's vendor id) for each active device on the connection, pick value_paths
// {"metric_key": "data.0.power"} out of the JSON (numbers, numeric strings, true/false → 1/0) and ts_path
// (RFC 3339 or unix seconds/ms; default now), and store them like any ingest (alerts, interlocks, command acks).
// Commands (job sensors.vendor_command): command_method base_url+command_path with command_body, both with
// {ext_id} {command} {minutes} {state} {fport} {payload_hex} replaced; 2xx = sent, 4xx = failed, else retry.
// The acknowledgement comes from the next poll's state metric, as for LoRaWAN.
// Outbound calls refuse private, loopback and link-local addresses (VENDOR_ALLOW_PRIVATE for local simulators;
// refused in production) and https is required in production. The token is never returned or logged.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/jobs"
	"app/internal/platform/kit"
	"app/internal/platform/perm"
)

const JobVendorCommand = "sensors.vendor_command"

func registerVendor(group func(prefix string) fiber.Router, m *Module) {
	r := group("/vendor-connections")
	r.Get("/", perm.Require("sensors.view"), m.listConns)
	r.Post("/", perm.Require("sensors.create"), m.createConn)
	r.Patch("/:id", perm.Require("sensors.edit"), m.updateConn)
	r.Delete("/:id", perm.Require("sensors.delete"), m.deleteConn)
	r.Post("/:id/poll", perm.Require("sensors.edit"), m.pollNow)
}

// ---------------------------------------------------------------- outbound HTTP

// vendorClient refuses private addresses at dial time (after DNS), so a name that resolves inside our network
// cannot be used to reach it.
func vendorClient(allowPrivate bool) *http.Client {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		if allowPrivate {
			return nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
			ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast() {
			return errors.New("vendor: address not allowed")
		}
		return nil
	}}
	tr := &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConnsPerHost: 2, Proxy: nil}
	return &http.Client{Timeout: 20 * time.Second, Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (m *Module) vendorHTTP() *http.Client {
	m.vendorOnce.Do(func() { m.vendor = vendorClient(m.d.Cfg.VendorAllowPrivate) })
	return m.vendor
}

// ---------------------------------------------------------------- CRUD

const connSel = `to_jsonb(t) - 'org_id' - 'token' || jsonb_build_object('has_token', t.token IS NOT NULL,
	'devices', (SELECT count(*) FROM devices d WHERE d.connection_id=t.id AND d.deleted_at IS NULL))`

func (m *Module) listConns(c fiber.Ctx) error {
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg((`+connSel+`) ORDER BY t.name, t.id), '[]'::jsonb)
		FROM vendor_connections t WHERE t.org_id=$1 AND t.deleted_at IS NULL`, httpx.OrgID(c)).Scan(&j)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": j})
}

func fetchConn(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id, org uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(ctx, `SELECT `+connSel+` FROM vendor_connections t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`, id, org).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, notFound()
	}
	return j, err
}

type connIn struct {
	Name          *string            `json:"name"`
	BaseURL       *string            `json:"base_url"`
	AuthHeader    *string            `json:"auth_header"`
	AuthPrefix    *string            `json:"auth_prefix"`
	Token         *string            `json:"token"` // "" clears
	ReadPath      *string            `json:"read_path"`
	ValuePaths    *map[string]string `json:"value_paths"`
	TSPath        *string            `json:"ts_path"`
	CommandPath   *string            `json:"command_path"` // "" clears
	CommandMethod *string            `json:"command_method"`
	CommandBody   *string            `json:"command_body"`
	PollMinutes   *int               `json:"poll_minutes"`
	Active        *bool              `json:"active"`
	Version       int                `json:"version"`
}

var (
	headerRe  = regexp.MustCompile(`^[A-Za-z0-9-]{1,40}$`)
	pathRe    = regexp.MustCompile(`^/[^\s]{0,299}$`)
	jsonPthRe = regexp.MustCompile(`^[A-Za-z0-9_$-]{1,60}(\.[A-Za-z0-9_$-]{1,60}){0,9}$`)
	metricRe  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
)

// check validates the fields present and returns column → value.
func (m *Module) connCheck(in *connIn, creating bool, f map[string]string) (map[string]any, error) {
	set := map[string]any{}
	if in.Name != nil || creating {
		nm := name(in.Name, f)
		if len([]rune(nm)) > 80 {
			f["name"] = "invalid"
		}
		set["name"] = nm
	}
	if in.BaseURL != nil || creating {
		raw := ""
		if in.BaseURL != nil {
			raw = strings.TrimSpace(*in.BaseURL)
		}
		u, err := url.Parse(raw)
		if raw == "" {
			f["base_url"] = "required"
		} else if err != nil || u.Host == "" || len(raw) > 300 || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
			!(u.Scheme == "https" || (u.Scheme == "http" && !m.d.Cfg.IsProd())) {
			f["base_url"] = "invalid" // https only in production
		} else {
			set["base_url"] = strings.TrimRight(u.String(), "/")
		}
	}
	if in.AuthHeader != nil {
		if !headerRe.MatchString(*in.AuthHeader) {
			f["auth_header"] = "invalid"
		}
		set["auth_header"] = *in.AuthHeader
	}
	if in.AuthPrefix != nil {
		if len(*in.AuthPrefix) > 20 || strings.ContainsAny(*in.AuthPrefix, "\r\n") {
			f["auth_prefix"] = "invalid"
		}
		set["auth_prefix"] = *in.AuthPrefix
	}
	if in.Token != nil {
		if *in.Token == "" {
			set["token"] = nil
		} else if len(*in.Token) > 2000 || strings.ContainsAny(*in.Token, "\r\n") {
			f["token"] = "invalid"
		} else {
			enc, err := m.d.Keys.Encrypt([]byte(*in.Token))
			if err != nil {
				return nil, err
			}
			set["token"] = enc
		}
	}
	if in.ReadPath != nil || creating {
		if in.ReadPath == nil || !pathRe.MatchString(*in.ReadPath) {
			f["read_path"] = "invalid"
		} else {
			set["read_path"] = *in.ReadPath
		}
	}
	if in.ValuePaths != nil || creating {
		vp := map[string]string{}
		if in.ValuePaths != nil {
			vp = *in.ValuePaths
		}
		if len(vp) == 0 || len(vp) > 30 {
			f["value_paths"] = "invalid"
		}
		for k, p := range vp {
			if !metricRe.MatchString(k) || !jsonPthRe.MatchString(p) {
				f["value_paths."+k] = "invalid"
			}
		}
		b, _ := json.Marshal(vp)
		set["value_paths"] = string(b)
	}
	if in.TSPath != nil {
		if *in.TSPath != "" && !jsonPthRe.MatchString(*in.TSPath) {
			f["ts_path"] = "invalid"
		}
		set["ts_path"] = *in.TSPath
	}
	if in.CommandPath != nil {
		if *in.CommandPath == "" {
			set["command_path"] = nil
		} else if !pathRe.MatchString(*in.CommandPath) {
			f["command_path"] = "invalid"
		} else {
			set["command_path"] = *in.CommandPath
		}
	}
	if in.CommandMethod != nil {
		if *in.CommandMethod != "POST" && *in.CommandMethod != "PUT" {
			f["command_method"] = "invalid"
		}
		set["command_method"] = *in.CommandMethod
	}
	if in.CommandBody != nil {
		if len(*in.CommandBody) > 2000 {
			f["command_body"] = "too_long"
		}
		set["command_body"] = *in.CommandBody
	}
	if in.PollMinutes != nil {
		if *in.PollMinutes < 1 || *in.PollMinutes > 1440 {
			f["poll_minutes"] = "invalid"
		}
		set["poll_minutes"] = *in.PollMinutes
	}
	if in.Active != nil {
		set["active"] = *in.Active
	}
	return set, nil
}

// audit: what changed, never the token itself.
func connDiff(set map[string]any) map[string]any {
	d := map[string]any{}
	for k, v := range set {
		if k == "token" {
			d[k] = v != nil
			continue
		}
		if k == "value_paths" {
			d[k] = json.RawMessage(v.(string))
			continue
		}
		d[k] = v
	}
	return d
}

func (m *Module) createConn(c fiber.Ctx) error {
	var in connIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	f := map[string]string{}
	set, err := m.connCheck(&in, true, f)
	if err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	id := uuid.Must(uuid.NewV7())
	cols, ph, args := []string{"id", "org_id", "created_by", "updated_by"}, []string{"$1", "$2", "$3", "$3"}, []any{id, org, by}
	for k, v := range set {
		args = append(args, v)
		cols, ph = append(cols, k), append(ph, "$"+itoa(len(args)))
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := tx.Exec(c, `INSERT INTO vendor_connections(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(ph, ",")+`)`, args...); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "vendor_connections", EntityID: id, Op: "create", By: by, Diff: connDiff(set)}); err != nil {
		return err
	}
	j, err := fetchConn(c, tx, id, org)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 201, j)
}

func (m *Module) updateConn(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in connIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	f := map[string]string{}
	set, err := m.connCheck(&in, false, f)
	if err != nil {
		return err
	}
	if len(f) > 0 {
		return validation(f)
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	var v int
	err = tx.QueryRow(c, `SELECT version FROM vendor_connections WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, id, org).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	}
	if err != nil {
		return err
	}
	if v != in.Version {
		return httpx.Err(409, "version_conflict", "Changed by someone else; reload")
	}
	cols, args := []string{}, []any{id, org, by}
	for k, val := range set {
		args = append(args, val)
		cols = append(cols, k+"=$"+itoa(len(args)))
	}
	if _, err := tx.Exec(c, `UPDATE vendor_connections SET `+strings.Join(append(cols, "version=version+1", "updated_by=$3"), ",")+`
		WHERE id=$1 AND org_id=$2`, args...); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "vendor_connections", EntityID: id, Op: "update", By: by, Diff: connDiff(set)}); err != nil {
		return err
	}
	j, err := fetchConn(c, tx, id, org)
	if err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// deleteConn soft-deletes; its devices stop being polled (they keep their readings) and lose the link.
func (m *Module) deleteConn(c fiber.Ctx) error {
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
	tag, err := tx.Exec(c, `UPDATE vendor_connections SET deleted_at=now(), token=NULL, updated_by=$3 WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org, by)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return notFound()
	}
	if _, err := tx.Exec(c, `UPDATE devices SET connection_id=NULL, version=version+1, updated_by=$3 WHERE connection_id=$1 AND org_id=$2`, id, org, by); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "vendor_connections", EntityID: id, Op: "delete", By: by}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

// ---------------------------------------------------------------- poll

type conn struct {
	ID, Org              uuid.UUID
	Base, Header, Prefix string
	Token                []byte
	ReadPath, TSPath     string
	Paths                map[string]string
	CmdPath              *string
	CmdMethod, CmdBody   string
}

const connCols = `id, org_id, base_url, auth_header, auth_prefix, token, read_path, ts_path, value_paths, command_path, command_method, command_body`

func scanConn(row pgx.Row) (conn, error) {
	var x conn
	var raw []byte
	err := row.Scan(&x.ID, &x.Org, &x.Base, &x.Header, &x.Prefix, &x.Token, &x.ReadPath, &x.TSPath, &raw, &x.CmdPath, &x.CmdMethod, &x.CmdBody)
	if err == nil {
		err = json.Unmarshal(raw, &x.Paths)
	}
	return x, err
}

// DeviceResult is one device's poll outcome.
type DeviceResult struct {
	DeviceID uuid.UUID          `json:"device_id"`
	Name     string             `json:"name"`
	OK       bool               `json:"ok"`
	Values   map[string]float64 `json:"values,omitempty"`
	Error    string             `json:"error,omitempty"`
	Accepted int                `json:"accepted"`
}

func (m *Module) do(ctx context.Context, x conn, method, path string, body []byte) (int, []byte, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, x.Base+path, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if x.Token != nil {
		tok, err := m.d.Keys.Decrypt(x.Token)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set(x.Header, x.Prefix+string(tok))
	}
	resp, err := m.vendorHTTP().Do(req)
	if err != nil {
		return 0, nil, errors.New("request failed") // no URL/token: it may carry the device id or a key
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

func fill(tmpl string, vals map[string]string, esc func(string) string) string {
	for k, v := range vals {
		tmpl = strings.ReplaceAll(tmpl, "{"+k+"}", esc(v))
	}
	return tmpl
}

// pick walks a dotted path through decoded JSON (array indexes as numbers).
func pick(v any, path string) (any, bool) {
	for _, p := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			var ok bool
			if v, ok = x[p]; !ok {
				return nil, false
			}
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil || i < 0 || i >= len(x) {
				return nil, false
			}
			v = x[i]
		default:
			return nil, false
		}
	}
	return v, true
}

// Extract reads the configured values and timestamp out of a vendor JSON answer.
func Extract(body []byte, paths map[string]string, tsPath string) (map[string]float64, time.Time, error) {
	var doc any
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, time.Time{}, errors.New("answer is not JSON")
	}
	out := map[string]float64{}
	for k, p := range paths {
		v, ok := pick(doc, p)
		if !ok {
			continue
		}
		var f float64
		var err error
		switch x := v.(type) {
		case json.Number:
			f, err = x.Float64()
		case string:
			f, err = strconv.ParseFloat(strings.TrimSpace(x), 64)
		case bool:
			if x {
				f = 1
			}
		default:
			continue
		}
		if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			out[k] = f
		}
	}
	var ts time.Time
	if tsPath != "" {
		if v, ok := pick(doc, tsPath); ok {
			switch x := v.(type) {
			case string:
				if t, err := time.Parse(time.RFC3339, x); err == nil {
					ts = t
				} else if n, err := strconv.ParseFloat(x, 64); err == nil {
					ts = unix(n)
				}
			case json.Number:
				if n, err := x.Float64(); err == nil {
					ts = unix(n)
				}
			}
		}
	}
	if len(out) == 0 {
		return nil, ts, errors.New("no configured value found in the answer")
	}
	return out, ts, nil
}

func unix(n float64) time.Time {
	if n > 1e12 {
		return time.UnixMilli(int64(n))
	}
	return time.Unix(int64(n), 0)
}

// pollConn polls every active device on one connection and records the outcome on the connection.
func (m *Module) pollConn(ctx context.Context, x conn) ([]DeviceResult, error) {
	rows, err := m.d.DB.Query(ctx, `SELECT id, org_id, model_id, name, ext_id, last_seen FROM devices
		WHERE connection_id=$1 AND org_id=$2 AND deleted_at IS NULL AND status='active' ORDER BY name, id`, x.ID, x.Org)
	if err != nil {
		return nil, err
	}
	var devs []device
	for rows.Next() {
		var dv device
		if err := rows.Scan(&dv.ID, &dv.Org, &dv.Model, &dv.Name, &dv.Ext, &dv.LastSeen); err != nil {
			rows.Close()
			return nil, err
		}
		devs = append(devs, dv)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]DeviceResult, 0, len(devs))
	okN := 0
	lastErr := ""
	for _, dv := range devs {
		r := DeviceResult{DeviceID: dv.ID, Name: dv.Name}
		status, body, err := m.do(ctx, x, http.MethodGet, fill(x.ReadPath, map[string]string{"ext_id": dv.Ext}, url.PathEscape), nil)
		switch {
		case err != nil:
			r.Error = err.Error()
		case status != http.StatusOK:
			r.Error = fmt.Sprintf("vendor answered %d", status)
		default:
			vals, ts, err := Extract(body, x.Paths, x.TSPath)
			if err != nil {
				r.Error = err.Error()
				break
			}
			res, err := m.store(ctx, dv, []item{{ts: ts, values: vals}}, health{})
			if err != nil {
				return out, err
			}
			r.OK, r.Values, r.Accepted = true, vals, res.Accepted
			for _, rj := range res.Rejected {
				r.Error = strings.TrimSpace(r.Error + " " + rj.Key + ":" + rj.Reason)
			}
		}
		if r.OK {
			okN++
		} else {
			lastErr = dv.Name + ": " + r.Error
		}
		out = append(out, r)
	}
	st := "ok"
	switch {
	case len(devs) > 0 && okN == 0:
		st = "failed"
	case okN < len(devs):
		st = "partial"
	}
	if len([]rune(lastErr)) > 200 {
		lastErr = string([]rune(lastErr)[:200])
	}
	var le *string
	if lastErr != "" {
		le = &lastErr
	}
	_, err = m.d.DB.Exec(ctx, `UPDATE vendor_connections SET last_polled_at=now(), last_status=$2, last_error=$3 WHERE id=$1`, x.ID, st, le)
	return out, err
}

func (m *Module) pollNow(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	x, err := scanConn(m.d.DB.QueryRow(c, `SELECT `+connCols+` FROM vendor_connections WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, httpx.OrgID(c)))
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	}
	if err != nil {
		return err
	}
	res, err := m.pollConn(c, x)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": res})
}

// VendorPoll (every minute) polls the connections that are due. A connection is claimed by moving its
// last_polled_at first, so two workers never poll it in the same minute.
func VendorPoll(d *kit.Deps) func(context.Context) error {
	m := &Module{d: d}
	return func(ctx context.Context) error {
		rows, err := d.DB.Query(ctx, `UPDATE vendor_connections vc SET last_polled_at=now()
			FROM orgs o WHERE o.id=vc.org_id AND o.status='active' AND vc.deleted_at IS NULL AND vc.active
			  AND (vc.last_polled_at IS NULL OR vc.last_polled_at <= now() - make_interval(mins => vc.poll_minutes) + interval '5 seconds')
			RETURNING `+prefixed("vc.", connCols))
		if err != nil {
			return err
		}
		var due []conn
		for rows.Next() {
			x, err := scanConn(rows)
			if err != nil {
				rows.Close()
				return err
			}
			due = append(due, x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, x := range due {
			if _, err := m.pollConn(ctx, x); err != nil {
				d.Log.Warn("vendor poll failed", "connection_id", x.ID, "err", err)
			}
		}
		return nil
	}
}

func prefixed(p, cols string) string {
	parts := strings.Split(cols, ", ")
	for i := range parts {
		parts[i] = p + parts[i]
	}
	return strings.Join(parts, ", ")
}

// ---------------------------------------------------------------- commands

// VendorCommandJob sends a queued command through the device's vendor connection.
func VendorCommandJob(d *kit.Deps) jobs.Handler {
	m := &Module{d: d}
	return func(ctx context.Context, p json.RawMessage) error {
		var j DownlinkJobIn
		if err := json.Unmarshal(p, &j); err != nil {
			return jobs.Permanent{Err: err}
		}
		var ext, command string
		var minutes, fport int
		var payload []byte
		var state *float64
		var connID *uuid.UUID
		err := d.DB.QueryRow(ctx, `SELECT d.ext_id, t.command, coalesce(t.minutes, 0), t.fport, t.payload, t.expect_value::float8, d.connection_id
			FROM device_commands t JOIN devices d ON d.id=t.device_id
			WHERE t.id=$1 AND t.org_id=$2 AND t.status='queued'`, j.CommandID, j.OrgID).Scan(&ext, &command, &minutes, &fport, &payload, &state, &connID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && connID == nil) {
			return nil // cancelled, already sent, or no connection any more
		}
		if err != nil {
			return err
		}
		x, err := scanConn(d.DB.QueryRow(ctx, `SELECT `+connCols+` FROM vendor_connections WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL AND active`, *connID, j.OrgID))
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && x.CmdPath == nil) {
			return nil
		}
		if err != nil {
			return err
		}
		st := ""
		if state != nil {
			st = strconv.FormatFloat(*state, 'f', -1, 64)
		}
		vals := map[string]string{"ext_id": ext, "command": command, "minutes": strconv.Itoa(minutes), "state": st,
			"fport": strconv.Itoa(fport), "payload_hex": hex.EncodeToString(payload)}
		body := fill(x.CmdBody, vals, func(s string) string { b, _ := json.Marshal(s); return strings.Trim(string(b), `"`) })
		var bb []byte
		if body != "" {
			bb = []byte(body)
		}
		status, _, err := m.do(ctx, x, x.CmdMethod, fill(*x.CmdPath, vals, url.PathEscape), bb)
		if err != nil {
			return err
		}
		if status >= 400 && status < 500 {
			if _, err := d.DB.Exec(ctx, `UPDATE device_commands SET status='failed', finished_at=now(), reason=$3 WHERE id=$1 AND org_id=$2 AND status='queued'`,
				j.CommandID, j.OrgID, fmt.Sprintf("vendor cloud refused the command (%d)", status)); err != nil {
				return err
			}
			return jobs.Permanent{Err: fmt.Errorf("vendor command: %d", status)}
		}
		if status >= 300 || status == 0 {
			return fmt.Errorf("vendor command: %d", status)
		}
		_, err = d.DB.Exec(ctx, `UPDATE device_commands SET status='sent', sent_at=now() WHERE id=$1 AND org_id=$2 AND status='queued'`, j.CommandID, j.OrgID)
		return err
	}
}
