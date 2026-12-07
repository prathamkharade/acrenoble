package sensors

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/sensors/decode"
)

// RegisterAdmin mounts the sensor-model catalogue editor (platform admins: super_admin, catalog_editor).
// Models are never deleted (devices point at them): set active=false to hide one from new devices.
func RegisterAdmin(r fiber.Router, d *kit.Deps) {
	m := &Module{d: d}
	g := r.Group("/sensor-models", httpx.RequireRole("super_admin", "catalog_editor"))
	g.Get("/", m.adminList)
	g.Post("/", m.adminCreate)
	g.Patch("/:id", m.adminUpdate)
	g.Get("/decoders", func(c fiber.Ctx) error { return c.JSON(fiber.Map{"items": decode.Names()}) })
}

type modelIn struct {
	Code        *string           `json:"code"`
	Vendor      *string           `json:"vendor"`
	Model       *string           `json:"model"`
	Transport   *string           `json:"transport"`
	Decoder     *string           `json:"decoder"`
	Metrics     *[]decode.Metric  `json:"metrics"`
	Commands    *[]decode.Command `json:"commands"` // M10b: actuator downlinks
	BatteryLife *int              `json:"battery_life_months"`
	Notes       *string           `json:"notes"`
	Active      *bool             `json:"active"`
	Version     int               `json:"version"`
}

var codeRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)
var transports = map[string]bool{"lorawan": true, "http": true, "modbus-gw": true, "vendor-api": true}

func (m *Module) adminList(c fiber.Ctx) error {
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(to_jsonb(t) || jsonb_build_object('devices',
		(SELECT count(*) FROM devices d WHERE d.model_id=t.id AND d.deleted_at IS NULL)) ORDER BY t.active DESC, t.vendor, t.model), '[]'::jsonb)
		FROM sensor_models t`).Scan(&j)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": j})
}

// check validates the fields present; on create every required field must be there. decoder/metrics are checked
// together (against cur for a partial update).
func check(in *modelIn, creating bool, curDecoder string, curMetrics []decode.Metric, curCmds []decode.Command) (map[string]any, map[string]string) {
	f, v := map[string]string{}, map[string]any{}
	str := func(key string, p *string, max int, re *regexp.Regexp) {
		if p == nil {
			if creating {
				f[key] = "required"
			}
			return
		}
		s := strings.TrimSpace(*p)
		if s == "" || len([]rune(s)) > max || (re != nil && !re.MatchString(s)) {
			f[key] = "invalid"
		}
		v[key] = s
	}
	str("code", in.Code, 41, codeRe)
	str("vendor", in.Vendor, 80, nil)
	str("model", in.Model, 120, nil)
	if in.Transport != nil || creating {
		if in.Transport == nil || !transports[*in.Transport] {
			f["transport"] = "invalid"
		} else {
			v["transport"] = *in.Transport
		}
	}
	dec, mets := curDecoder, curMetrics
	if in.Decoder != nil {
		dec = *in.Decoder
		v["decoder"] = dec
	}
	if in.Metrics != nil {
		mets = *in.Metrics
		b, _ := json.Marshal(mets)
		v["metrics"] = b
	}
	if in.Decoder != nil || in.Metrics != nil || creating {
		for k, x := range decode.Validate(dec, mets) {
			f[k] = x
		}
	}
	cmds := curCmds
	if in.Commands != nil {
		cmds = *in.Commands
		b, _ := json.Marshal(cmds)
		v["commands"] = b
	}
	if in.Commands != nil || in.Metrics != nil {
		for k, x := range decode.ValidateCommands(cmds, mets) {
			f[k] = x
		}
	}
	if in.BatteryLife != nil {
		if *in.BatteryLife <= 0 || *in.BatteryLife > 600 {
			f["battery_life_months"] = "invalid"
		}
		v["battery_life_months"] = *in.BatteryLife
	}
	if in.Notes != nil {
		if len([]rune(*in.Notes)) > 2000 {
			f["notes"] = "too_long"
		}
		v["notes"] = strings.TrimSpace(*in.Notes)
	}
	if in.Active != nil {
		v["active"] = *in.Active
	}
	return v, f
}

func (m *Module) adminCreate(c fiber.Ctx) error {
	var in modelIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	v, f := check(&in, true, "", nil, nil)
	if len(f) > 0 {
		return validation(f)
	}
	cols, args, phs := []string{}, []any{}, []string{}
	for k, x := range v {
		cols, args = append(cols, k), append(args, x)
		phs = append(phs, "$"+itoa(len(args)))
	}
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `INSERT INTO sensor_models(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`) RETURNING to_jsonb(sensor_models)`, args...).Scan(&j)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return &httpx.APIError{Status: 409, Code: "already_exists", Message: "A model with this code exists", Fields: map[string]string{"code": "taken"}}
	}
	if err != nil {
		return err
	}
	return sendJSON(c, 201, j)
}

// adminUpdate: code is fixed once created; a metric spec change applies to new devices' meters only (existing
// devices keep their meters; ingest decodes with the current spec, so keep key order for binary decoders).
func (m *Module) adminUpdate(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	var in modelIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	if in.Code != nil {
		return validation(map[string]string{"code": "read_only"})
	}
	cur, err := loadModel(c, m.d.DB, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	}
	if err != nil {
		return err
	}
	v, f := check(&in, false, cur.Decoder, cur.Metrics, cur.Commands)
	if len(f) > 0 {
		return validation(f)
	}
	sets, args := []string{}, []any{id, in.Version}
	for k, x := range v {
		args = append(args, x)
		sets = append(sets, k+"=$"+itoa(len(args)))
	}
	sets = append(sets, "version=version+1")
	var j json.RawMessage
	err = m.d.DB.QueryRow(c, `UPDATE sensor_models SET `+strings.Join(sets, ",")+` WHERE id=$1 AND version=$2 RETURNING to_jsonb(sensor_models)`, args...).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.Err(409, "version_conflict", "Someone else changed this. Reload and try again.")
	}
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}
