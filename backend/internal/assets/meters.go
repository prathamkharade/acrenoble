package assets

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/coldchain"
	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/listquery"
	"app/internal/platform/meterkind"
	"app/internal/platform/perm"
)

// Meters: one table for manual and (M10) sensor meters. The permission module comes from the
// kind: water (flow, level, soil), energy (electricity, fuel, solar, cold store), weather (rain,
// air temperature, humidity), assets (machine hours), sensors (see platform/meterkind). A machine_hours meter on an asset moves the
// asset's hour_meter forward, which drives maintenance by hours.

func meterModule(kind string) string { return meterkind.Module(kind) }

// kindsFor lists the kinds whose module the caller holds action on.
func kindsFor(c fiber.Ctx, action string) []string {
	a := perm.FromCtx(c)
	out := []string{}
	for k, x := range meterkind.Kinds {
		if a.Can(x.Module + "." + action) {
			out = append(out, k)
		}
	}
	return out
}

var targetTables = map[string]string{"feature": "features", "field": "fields", "plot": "plots", "asset": "assets",
	"animal": "animals", "animal_group": "animal_groups", "trip": "trips"} // animals since M12-B5 (collars), trips M13-B4 (cargo)

type meterIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	FarmID     opt[uuid.UUID] `json:"farm_id"`
	Kind       opt[string]    `json:"kind"`
	Name       opt[string]    `json:"name"`
	Unit       opt[string]    `json:"unit"`
	Cumulative opt[bool]      `json:"cumulative"`
	TargetType opt[string]    `json:"target_type"`
	TargetID   opt[uuid.UUID] `json:"target_id"`
	Notes      opt[string]    `json:"notes"`
	AlertMin   opt[float64]   `json:"alert_min"`
	AlertMax   opt[float64]   `json:"alert_max"`
	Version    int            `json:"version"`
}

func (m *Module) checkMeter(c fiber.Ctx, in *meterIn, creating bool) (map[string]any, error) {
	f, v := map[string]string{}, map[string]any{}
	q := m.d.DB
	if creating {
		k, ok := meterkind.Kinds[in.Kind.V]
		if !in.Kind.Set || !ok {
			f["kind"] = "invalid"
		} else {
			v["kind"] = in.Kind.V
			if !in.Cumulative.Set {
				v["cumulative"] = k.Cumulative
			}
		}
	}
	if in.Cumulative.Set && !in.Cumulative.Null {
		v["cumulative"] = in.Cumulative.V
	}
	for key, o := range map[string]opt[string]{"name": in.Name, "unit": in.Unit} {
		if o.Set || creating {
			max := 120
			if key == "unit" {
				max = 20
			}
			text(o, key, max, f, v)
			if v[key] == "" || v[key] == nil {
				f[key] = "required"
			}
		}
	}
	text(in.Notes, "notes", 2000, f, v)
	// alert bounds (reading_out_of_range alert, internal/insights); null clears. Both set → min < max; with only one
	// side sent the CHECK in the migration guards the pair (409/422 there is unlikely: the UI sends both).
	for key, o := range map[string]opt[float64]{"alert_min": in.AlertMin, "alert_max": in.AlertMax} {
		if !o.Set {
			continue
		}
		if o.Null {
			v[key] = nil
		} else if math.IsNaN(o.V) || math.IsInf(o.V, 0) || math.Abs(o.V) > 1e12 {
			f[key] = "invalid"
		} else {
			v[key] = o.V
		}
	}
	if in.AlertMin.Set && in.AlertMax.Set && !in.AlertMin.Null && !in.AlertMax.Null && in.AlertMin.V >= in.AlertMax.V {
		f["alert_max"] = "invalid"
	}
	if in.TargetType.Set || in.TargetID.Set {
		if in.TargetType.Null || in.TargetType.V == "" {
			v["target_type"], v["target_id"] = nil, nil
		} else if table, ok := targetTables[in.TargetType.V]; !ok || !in.TargetID.Set || in.TargetID.Null {
			f["target_type"] = "invalid"
		} else {
			farmCol := "farm_id"
			var farm uuid.UUID
			err := q.QueryRow(c, `SELECT `+farmCol+` FROM `+table+` WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.TargetID.V, httpx.OrgID(c)).Scan(&farm)
			if errors.Is(err, pgx.ErrNoRows) {
				f["target_id"] = "invalid"
			} else if err != nil {
				return nil, err
			} else {
				v["target_type"], v["target_id"] = in.TargetType.V, in.TargetID.V
				if creating && !in.FarmID.Set {
					in.FarmID = opt[uuid.UUID]{Set: true, V: farm}
				}
			}
		}
	}
	if creating && !in.FarmID.Set {
		var farm uuid.UUID
		if err := q.QueryRow(c, `SELECT id FROM farms WHERE org_id=$1 AND deleted_at IS NULL`, httpx.OrgID(c)).Scan(&farm); err == nil {
			in.FarmID = opt[uuid.UUID]{Set: true, V: farm}
		}
	}
	if creating {
		if err := ref(c, q, "farms", in.FarmID, true, "farm_id", f, v); err != nil {
			return nil, err
		}
	}
	if len(f) > 0 {
		return nil, validation(f)
	}
	return v, nil
}

const meterSel = `to_jsonb(t) - 'org_id'`
const meterFrom = ` FROM meters t`

// meterAccess loads a meter's kind and checks the caller's action on its module (404 otherwise,
// like any route the role cannot see).
func meterAccess(c fiber.Ctx, q db.Querier, id uuid.UUID, action string) (kind string, cumulative bool, err error) {
	sc, sargs := farmScope(c, "meters", 3)
	err = q.QueryRow(c, `SELECT kind, cumulative FROM meters t WHERE t.id=$1 AND t.org_id=$2 AND t.deleted_at IS NULL`+sc,
		append([]any{id, httpx.OrgID(c)}, sargs...)...).Scan(&kind, &cumulative)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, httpx.ErrNotFound
	}
	if err != nil {
		return "", false, err
	}
	if !perm.FromCtx(c).Can(meterModule(kind) + "." + action) {
		if action == "view" {
			return "", false, httpx.ErrNotFound
		}
		return "", false, perm.ErrDenied
	}
	return kind, cumulative, nil
}

var meterSpec = listquery.Spec{
	Filters: map[string]listquery.Field{"kind": {Column: "t.kind", Type: listquery.Text}, "farm_id": {Column: "t.farm_id", Type: listquery.UUID},
		"target_type": {Column: "t.target_type", Type: listquery.Text}, "target_id": {Column: "t.target_id", Type: listquery.UUID}},
	Sorts:       map[string]listquery.Field{"name": {Column: "t.name", Type: listquery.Text}, "updated_at": {Column: "t.updated_at", Type: listquery.Time}},
	DefaultSort: "name", IDColumn: "t.id",
}

func (m *Module) listMeters(c fiber.Ctx) error {
	kinds := kindsFor(c, "view")
	if len(kinds) == 0 {
		return httpx.ErrNotFound
	}
	return m.page(c, meterSpec, meterSel, meterFrom, "t.org_id = $1 AND t.deleted_at IS NULL AND t.kind = ANY($2)", nil, kinds)
}

func (m *Module) getMeter(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if _, _, err := meterAccess(c, m.d.DB, id, "view"); err != nil {
		return err
	}
	j, err := fetch(c, m.d.DB, meterSel, meterFrom, "t.deleted_at IS NULL", id, nil)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

func (m *Module) createMeter(c fiber.Ctx) error {
	var in meterIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if k, ok := meterkind.Kinds[in.Kind.V]; ok && !perm.FromCtx(c).Can(k.Module+".create") {
		return perm.ErrDenied
	} else if !ok && len(kindsFor(c, "create")) == 0 {
		return perm.ErrDenied
	}
	v, err := m.checkMeter(c, &in, true)
	if err != nil {
		return err
	}
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		id, err := insertRow(c, tx, "meters", in.ID, v)
		if err != nil {
			return nil, err
		}
		return fetch(c, tx, meterSel, meterFrom, "true", id, nil)
	})
}

func (m *Module) updateMeter(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if _, _, err := meterAccess(c, m.d.DB, id, "edit"); err != nil {
		return err
	}
	var in meterIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	if in.Version == 0 {
		return validation(map[string]string{"version": "required"})
	}
	v, err := m.checkMeter(c, &in, false)
	if err != nil {
		return err
	}
	return alertRange(send409(c, m.tx(c, 200, func(tx pgx.Tx) (json.RawMessage, error) {
		cur, err := lock(c, tx, "meters", id)
		if err != nil {
			return nil, err
		}
		get := func(q db.Querier, id uuid.UUID) (json.RawMessage, error) {
			return fetch(c, q, meterSel, meterFrom, "true", id, nil)
		}
		if err := updateRow(c, tx, "meters", id, in.Version, cur, v, get); err != nil {
			return nil, err
		}
		return get(tx, id)
	})))
}

// alertRange turns the meters_alert_range CHECK (one bound sent, crossing the stored other one) into a 422.
func alertRange(err error) error {
	if err != nil && strings.Contains(err.Error(), "meters_alert_range") {
		return validation(map[string]string{"alert_max": "invalid"})
	}
	return err
}

func (m *Module) deleteMeter(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if _, _, err := meterAccess(c, m.d.DB, id, "delete"); err != nil {
		return err
	}
	return m.softDelete(c, "meters", nil)
}

// ---------------------------------------------------------------- readings

type readingIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	MeterID    uuid.UUID      `json:"meter_id"`
	TS         opt[string]    `json:"ts"`
	Value      opt[float64]   `json:"value"`
	DeviceTime opt[string]    `json:"device_time"`
}

// createReading stores a manual reading (offline-capable: the client sends its own id).
// Readings more than a day in the future are refused; a machine_hours reading on an asset
// moves its hour meter forward and may open a service task.
func (m *Module) createReading(c fiber.Ctx) error {
	var in readingIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	kind, _, err := meterAccess(c, m.d.DB, in.MeterID, "create")
	if err != nil {
		if errors.Is(err, httpx.ErrNotFound) {
			return validation(map[string]string{"meter_id": "invalid"})
		}
		return err
	}
	f := map[string]string{}
	ts := time.Now()
	if in.TS.Set && !in.TS.Null {
		t, err := time.Parse(time.RFC3339, in.TS.V)
		if err != nil || t.After(time.Now().Add(24*time.Hour)) || t.Year() < 2000 {
			f["ts"] = "invalid"
		}
		ts = t
	}
	if !in.Value.Set || in.Value.Null || math.IsNaN(in.Value.V) || math.IsInf(in.Value.V, 0) || math.Abs(in.Value.V) > 1e12 {
		f["value"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
	}
	v := map[string]any{"meter_id": in.MeterID, "ts": ts, "value": in.Value.V, "source": "manual"}
	deviceTime(in.DeviceTime, v)
	org := httpx.OrgID(c)
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		if in.ID.Set && !in.ID.Null {
			if ok, err := exists(c, tx, `SELECT 1 FROM readings WHERE id=$1 AND org_id=$2`, in.ID.V, org); err != nil {
				return nil, err
			} else if ok {
				return nil, httpx.Err(409, "already_exists", "This record already exists")
			}
		}
		id, err := insertRow(c, tx, "readings", in.ID, v)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(c, `UPDATE meters SET last_value=$3, last_ts=$4 WHERE id=$1 AND org_id=$2 AND (last_ts IS NULL OR last_ts <= $4)`,
			in.MeterID, org, in.Value.V, ts); err != nil {
			return nil, err
		}
		if err := foldFrozenDay(c, tx, org, id, 1); err != nil {
			return nil, err
		}
		if err := coldchain.CheckMeters(c, tx, org, []uuid.UUID{in.MeterID}); err != nil { // cargo on a trip (M13-B4)
			return nil, err
		}
		if kind == "machine_hours" {
			var asset *uuid.UUID
			if err := tx.QueryRow(c, `UPDATE assets a SET hour_meter = $3, version = a.version + 1 FROM meters mt
				WHERE mt.id=$1 AND mt.org_id=$2 AND mt.target_type='asset' AND a.id=mt.target_id AND a.hour_meter < $3 RETURNING a.id`,
				in.MeterID, org, in.Value.V).Scan(&asset); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
			if asset != nil {
				if err := Generate(c, tx, org, asset); err != nil {
					return nil, err
				}
			}
		}
		var j json.RawMessage
		err = tx.QueryRow(c, `SELECT to_jsonb(t) - 'org_id' FROM readings t WHERE id=$1 AND org_id=$2`, id, org).Scan(&j)
		return j, err
	})
}

func (m *Module) deleteReading(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	var meter uuid.UUID
	if err := m.d.DB.QueryRow(c, `SELECT meter_id FROM readings WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org).Scan(&meter); errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	} else if err != nil {
		return err
	}
	if _, _, err := meterAccess(c, m.d.DB, meter, "delete"); err != nil {
		return err
	}
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	if _, err := tx.Exec(c, `UPDATE readings SET deleted_at=now() WHERE id=$1 AND org_id=$2`, id, org); err != nil {
		return err
	}
	if err := foldFrozenDay(c, tx, org, id, -1); err != nil {
		return err
	}
	if _, err := tx.Exec(c, `UPDATE meters mt SET (last_value, last_ts) = (SELECT r.value, r.ts FROM readings r
		WHERE r.meter_id=mt.id AND r.org_id=mt.org_id AND r.deleted_at IS NULL ORDER BY r.ts DESC LIMIT 1) WHERE mt.id=$1 AND mt.org_id=$2`, meter, org); err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "readings", EntityID: id, Op: "delete", By: httpx.UserID(c)}); err != nil {
		return err
	}
	if err := coldchain.CheckMeters(c, tx, org, []uuid.UUID{meter}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

var readingSpec = listquery.Spec{
	Filters:     map[string]listquery.Field{"ts": {Column: "t.ts", Type: listquery.Time}, "source": {Column: "t.source", Type: listquery.Text}},
	Sorts:       map[string]listquery.Field{"ts": {Column: "t.ts", Type: listquery.Time}},
	DefaultSort: "-ts", IDColumn: "t.id",
}

func (m *Module) listReadings(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	if _, _, err := meterAccess(c, m.d.DB, id, "view"); err != nil {
		return err
	}
	return m.page(c, readingSpec, `to_jsonb(t) - 'org_id'`, ` FROM readings t`, "t.org_id = $1 AND t.meter_id = $2 AND t.deleted_at IS NULL", nil, id)
}

// foldFrozenDay keeps reading_daily right for a manual reading on a day the sensors job no longer recomputes
// (older than rawDays−1 local days: raw sensor rows of that day may be gone, so the day cannot be rebuilt).
// sign +1 adds the reading (min/max widen, sum/count/avg move; a new day row is made when there is none),
// −1 takes it out (sum/count/avg move, the row goes when its count reaches 0; min/max/first/last stay, since
// the other values of that day are no longer known). Inside the window the nightly job recomputes the day.
func foldFrozenDay(c fiber.Ctx, tx pgx.Tx, org, reading uuid.UUID, sign int) error {
	const day = `WITH x AS (SELECT r.meter_id, r.value, (r.ts AT TIME ZONE co.timezone)::date AS day
			FROM readings r JOIN orgs o ON o.id=r.org_id JOIN countries co ON co.code=o.country_code
			WHERE r.id=$1 AND r.org_id=$2 AND (r.ts AT TIME ZONE co.timezone)::date < (now() AT TIME ZONE co.timezone)::date - $3::int)`
	if sign > 0 {
		_, err := tx.Exec(c, day+`
			INSERT INTO reading_daily(org_id, meter_id, day, min, max, avg, sum, count, first, last)
			SELECT $2, x.meter_id, x.day, x.value, x.value, x.value, x.value, 1, x.value, x.value FROM x
			ON CONFLICT (meter_id, day) DO UPDATE SET min=least(reading_daily.min, EXCLUDED.min), max=greatest(reading_daily.max, EXCLUDED.max),
				sum=reading_daily.sum + EXCLUDED.sum, count=reading_daily.count + 1,
				avg=round((reading_daily.sum + EXCLUDED.sum) / (reading_daily.count + 1), 4)`, reading, org, rawDays-1)
		return err
	}
	if _, err := tx.Exec(c, day+`
		UPDATE reading_daily d SET sum=d.sum - x.value, count=d.count - 1,
			avg=CASE WHEN d.count > 1 THEN round((d.sum - x.value) / (d.count - 1), 4) ELSE d.avg END
		FROM x WHERE d.meter_id=x.meter_id AND d.day=x.day`, reading, org, rawDays-1); err != nil {
		return err
	}
	_, err := tx.Exec(c, `DELETE FROM reading_daily WHERE org_id=$1 AND count <= 0`, org)
	return err
}

// rollup groups a meter's readings by day/week/month in the org's time zone. For cumulative
// meters `delta` is the use in the bucket (last − the previous bucket's last, or the last reading
// before `from`, or the bucket's first reading); `total` sums deltas (cumulative) or values.
// rawDays mirrors sensors.RawDays (modules do not import each other): raw sensor readings older than this are
// deleted after the sensors job rolled them into reading_daily.
const rawDays = 90

func (m *Module) rollup(c fiber.Ctx) error {
	id, err := idParam(c, "id")
	if err != nil {
		return err
	}
	_, cumulative, err := meterAccess(c, m.d.DB, id, "view")
	if err != nil {
		return err
	}
	bucket := c.Query("bucket", "day")
	if bucket != "day" && bucket != "week" && bucket != "month" {
		return validation(map[string]string{"bucket": "invalid"})
	}
	org := httpx.OrgID(c)
	today, err := orgToday(c, m.d.DB, org)
	if err != nil {
		return err
	}
	from, to := c.Query("from"), c.Query("to", today)
	if from == "" {
		t, _ := time.Parse("2006-01-02", to)
		from = t.AddDate(0, 0, -30).Format("2006-01-02")
	}
	if !validDate(from) || !validDate(to) || from > to {
		return validation(map[string]string{"from": "invalid"})
	}
	var j json.RawMessage
	// Days older than the raw-retention window come from reading_daily (sensors job); newer days, and older days
	// with no rollup row (e.g. old manual readings), from raw readings. Buckets combine day stats.
	err = m.d.DB.QueryRow(c, `WITH tz AS (SELECT co.timezone AS z, (now() AT TIME ZONE co.timezone)::date - $7::int AS cut
				FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$2),
			raw AS (SELECT (r.ts AT TIME ZONE tz.z)::date AS day, min(r.value) AS min, max(r.value) AS max, sum(r.value) AS sum, count(*) AS count,
				(array_agg(r.value ORDER BY r.ts))[1] AS first, (array_agg(r.value ORDER BY r.ts DESC))[1] AS last
				FROM readings r, tz WHERE r.org_id=$2 AND r.meter_id=$1 AND r.deleted_at IS NULL
				  AND (r.ts AT TIME ZONE tz.z)::date BETWEEN $4::date AND $5::date GROUP BY 1),
			days AS (SELECT d.day, d.min, d.max, d.sum, d.count, d.first, d.last FROM reading_daily d, tz
					WHERE d.meter_id=$1 AND d.org_id=$2 AND d.day BETWEEN $4::date AND $5::date AND d.day < tz.cut
				UNION ALL
				SELECT raw.* FROM raw, tz WHERE raw.day >= tz.cut
					OR NOT EXISTS (SELECT 1 FROM reading_daily d WHERE d.meter_id=$1 AND d.day=raw.day)),
			prev AS (SELECT v FROM (
				SELECT r.value AS v, r.ts AS at FROM readings r, tz WHERE r.org_id=$2 AND r.meter_id=$1 AND r.deleted_at IS NULL
					AND (r.ts AT TIME ZONE tz.z)::date < $4::date
				UNION ALL
				SELECT d.last, (d.day + 1) AT TIME ZONE tz.z - interval '1 microsecond' FROM reading_daily d, tz
					WHERE d.meter_id=$1 AND d.org_id=$2 AND d.day < $4::date) p ORDER BY at DESC LIMIT 1),
			g AS (SELECT date_trunc($3, day)::date AS b, min(min) AS min, max(max) AS max, round(sum(sum) / sum(count), 4) AS avg,
				sum(sum) AS sum, sum(count) AS count, (array_agg(last ORDER BY day DESC))[1] AS last, (array_agg(first ORDER BY day))[1] AS first
				FROM days GROUP BY 1),
			d AS (SELECT g.*, g.last - coalesce(lag(g.last) OVER (ORDER BY g.b), (SELECT v FROM prev), g.first) AS delta FROM g)
			SELECT jsonb_build_object('meter_id', $1::uuid, 'bucket', $3::text, 'from', $4::text, 'to', $5::text, 'cumulative', $6::bool,
				'items', coalesce(jsonb_agg(jsonb_build_object('bucket', to_char(b, 'YYYY-MM-DD'), 'min', min, 'max', max, 'avg', avg,
					'sum', sum, 'count', count, 'last', last, 'delta', CASE WHEN $6 THEN delta END) ORDER BY b), '[]'::jsonb),
				'total', CASE WHEN $6 THEN coalesce(sum(delta), 0) ELSE coalesce(sum(sum), 0) END) FROM d`,
		id, org, bucket, from, to, cumulative, rawDays-1).Scan(&j)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// ---------------------------------------------------------------- irrigation

// Irrigation = a done activity of type irrigation on one place + its water line
// (activity_resources kind=water), optionally with pump hours, source and meter.
type irrigationIn struct {
	ID         opt[uuid.UUID] `json:"id"`
	FarmID     opt[uuid.UUID] `json:"farm_id"`
	FieldID    opt[uuid.UUID] `json:"field_id"`
	PlotID     opt[uuid.UUID] `json:"plot_id"`
	DoneAt     opt[string]    `json:"done_at"`
	Qty        opt[float64]   `json:"qty"`
	Unit       opt[string]    `json:"unit"`
	Hours      opt[float64]   `json:"hours"`
	FeatureID  opt[uuid.UUID] `json:"feature_id"`
	MeterID    opt[uuid.UUID] `json:"meter_id"`
	Source     opt[string]    `json:"source"`
	DeviceTime opt[string]    `json:"device_time"`
	Notes      opt[string]    `json:"notes"`
}

func (m *Module) createIrrigation(c fiber.Ctx) error {
	var in irrigationIn
	if err := c.Bind().Body(&in); err != nil {
		return bad()
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	q := m.d.DB
	f := map[string]string{}
	// place: plot, field or farm (ancestors copied for scope and sync)
	var farm, block, field, plot *uuid.UUID
	var err error
	switch {
	case in.PlotID.Set && !in.PlotID.Null:
		err = q.QueryRow(c, `SELECT farm_id, block_id, field_id, id FROM plots WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.PlotID.V, org).Scan(&farm, &block, &field, &plot)
	case in.FieldID.Set && !in.FieldID.Null:
		err = q.QueryRow(c, `SELECT farm_id, block_id, id FROM fields WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.FieldID.V, org).Scan(&farm, &block, &field)
	case in.FarmID.Set && !in.FarmID.Null:
		err = q.QueryRow(c, `SELECT id FROM farms WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, in.FarmID.V, org).Scan(&farm)
	default:
		f["field_id"] = "required"
	}
	if errors.Is(err, pgx.ErrNoRows) {
		f["field_id"] = "invalid"
	} else if err != nil {
		return err
	}
	if farm != nil { // a scoped member irrigates only places in their write scope
		cols, id := perm.ScopeCols{Farm: "t.id"}, any(*farm)
		table := "farms"
		if field != nil {
			cols, id, table = perm.ScopeCols{Farm: "t.farm_id", Block: "t.block_id", Field: "t.id"}, *field, "fields"
		}
		if sc, sargs := perm.ScopeSQL(perm.FromCtx(c), cols, 2); sc != "" {
			if ok, err := exists(c, q, `SELECT 1 FROM `+table+` t WHERE t.id=$1 AND `+sc, append([]any{id}, sargs...)...); err != nil {
				return err
			} else if !ok {
				f["field_id"] = "out_of_scope"
			}
		}
	}
	if !in.Qty.Set || in.Qty.Null || in.Qty.V <= 0 || in.Qty.V > 1e10 {
		f["qty"] = "invalid"
	}
	unit := "l"
	if in.Unit.Set && in.Unit.V != "" {
		unit = in.Unit.V
	}
	if ok, err := exists(c, q, `SELECT 1 FROM units WHERE code=$1 AND kind='volume' AND active`, unit); err != nil {
		return err
	} else if !ok {
		f["unit"] = "invalid"
	}
	doneAt := time.Now()
	if in.DoneAt.Set && !in.DoneAt.Null {
		t, err := time.Parse(time.RFC3339, in.DoneAt.V)
		if err != nil || t.After(time.Now().Add(24*time.Hour)) {
			f["done_at"] = "invalid"
		}
		doneAt = t
	}
	res := map[string]any{"kind": "water", "unit": unit, "qty": in.Qty.V}
	nonNeg(in.Hours, "hours", 1000, f, res)
	if err := ref(c, q, "features", in.FeatureID, false, "feature_id", f, res); err != nil {
		return err
	}
	if err := ref(c, q, "meters", in.MeterID, false, "meter_id", f, res); err != nil {
		return err
	}
	if in.Source.Set {
		if in.Source.V != "measured" && in.Source.V != "estimated" {
			f["source"] = "invalid"
		}
		res["source"] = in.Source.V
	}
	notes := strings.TrimSpace(in.Notes.V)
	if len([]rune(notes)) > 2000 {
		f["notes"] = "too_long"
	}
	if len(f) > 0 {
		return validation(f)
	}
	act := map[string]any{"farm_id": *farm, "block_id": block, "field_id": field, "plot_id": plot, "status": "done", "done_at": doneAt,
		"title": "Irrigation", "notes": notes, "assignee_id": by}
	deviceTime(in.DeviceTime, act)
	return m.tx(c, 201, func(tx pgx.Tx) (json.RawMessage, error) {
		var typ uuid.UUID
		if err := tx.QueryRow(c, `SELECT id FROM lookup_values WHERE list_key='activity_type' AND code='irrigation'`).Scan(&typ); err != nil {
			return nil, err
		}
		act["type"] = typ
		id, err := insertRow(c, tx, "activities", in.ID, act)
		if err != nil {
			return nil, err
		}
		res["activity_id"], res["org_id"], res["created_by"] = id, org, by
		cols, args, phs := []string{}, []any{}, []string{}
		for k, x := range res {
			cols, args = append(cols, k), append(args, x)
			phs = append(phs, "$"+itoa(len(args)))
		}
		if _, err := tx.Exec(c, `INSERT INTO activity_resources(`+strings.Join(cols, ",")+`) VALUES (`+strings.Join(phs, ",")+`)`, args...); err != nil {
			return nil, err
		}
		return fetchIrrigation(c, tx, id)
	})
}

const irrigationSel = `jsonb_build_object('id', a.id, 'farm_id', a.farm_id, 'block_id', a.block_id, 'field_id', a.field_id, 'plot_id', a.plot_id,
	'done_at', a.done_at, 'notes', a.notes, 'created_by', a.created_by,
	'place', coalesce((SELECT name FROM plots WHERE id=a.plot_id), (SELECT name FROM fields WHERE id=a.field_id), (SELECT name FROM farms WHERE id=a.farm_id)),
	'water', (SELECT jsonb_agg(jsonb_build_object('qty', r.qty, 'unit', r.unit, 'litres', r.qty * u.to_base, 'hours', r.hours,
		'feature_id', r.feature_id, 'meter_id', r.meter_id, 'source', r.source))
		FROM activity_resources r JOIN units u ON u.code=r.unit WHERE r.activity_id=a.id AND r.kind='water' AND r.deleted_at IS NULL),
	'litres', (SELECT coalesce(sum(r.qty * u.to_base), 0) FROM activity_resources r JOIN units u ON u.code=r.unit
		WHERE r.activity_id=a.id AND r.kind='water' AND r.deleted_at IS NULL))`

func fetchIrrigation(c fiber.Ctx, q db.Querier, id uuid.UUID) (json.RawMessage, error) {
	var j json.RawMessage
	err := q.QueryRow(c, `SELECT `+irrigationSel+` FROM activities a WHERE a.id=$1 AND a.org_id=$2`, id, httpx.OrgID(c)).Scan(&j)
	return j, err
}

// listIrrigation: done irrigation activities with their water, newest first; filters
// farm_id/field_id/plot_id, from/to (dates). total_litres sums the page's filter, not the page.
func (m *Module) listIrrigation(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	cond, args := `a.org_id=$1 AND a.deleted_at IS NULL AND a.status='done'
		AND a.type=(SELECT id FROM lookup_values WHERE list_key='activity_type' AND code='irrigation')`, []any{org}
	for _, k := range []string{"farm_id", "field_id", "plot_id"} {
		if s := c.Query(k); s != "" {
			id, err := uuid.Parse(s)
			if err != nil {
				return httpx.Err(400, "invalid_query", k+" must be a uuid")
			}
			args = append(args, id)
			cond += " AND a." + k + " = $" + itoa(len(args))
		}
	}
	for k, op := range map[string]string{"from": ">=", "to": "<="} {
		if s := c.Query(k); s != "" {
			if !validDate(s) {
				return httpx.Err(400, "invalid_query", k+" must be a date")
			}
			args = append(args, s)
			cond += " AND a.done_at::date " + op + " $" + itoa(len(args)) + "::date"
		}
	}
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `SELECT jsonb_build_object('items', coalesce(jsonb_agg(x.j ORDER BY x.done_at DESC), '[]'::jsonb),
			'total_litres', coalesce(sum((x.j->>'litres')::numeric), 0))
		FROM (SELECT `+irrigationSel+` AS j, a.done_at FROM activities a WHERE `+cond+` ORDER BY a.done_at DESC LIMIT 500) x`, args...).Scan(&j)
	if err != nil {
		return err
	}
	return sendJSON(c, 200, j)
}

// waterSources: features of a water type with the fields they serve and their meters' last values.
func (m *Module) waterSources(c fiber.Ctx) error {
	var j json.RawMessage
	err := m.d.DB.QueryRow(c, `SELECT coalesce(jsonb_agg(jsonb_build_object('id', f.id, 'farm_id', f.farm_id, 'name', f.name,
			'type', f.type, 'type_code', lv.code, 'attrs', f.attrs,
			'fields', (SELECT coalesce(jsonb_agg(jsonb_build_object('id', fl.id, 'name', fl.name) ORDER BY fl.name), '[]'::jsonb)
				FROM fields fl WHERE fl.water_source_id=f.id AND fl.deleted_at IS NULL),
			'meters', (SELECT coalesce(jsonb_agg(jsonb_build_object('id', mt.id, 'name', mt.name, 'kind', mt.kind, 'unit', mt.unit,
				'last_value', mt.last_value, 'last_ts', mt.last_ts) ORDER BY mt.name), '[]'::jsonb)
				FROM meters mt WHERE mt.target_type='feature' AND mt.target_id=f.id AND mt.deleted_at IS NULL))
			ORDER BY f.name), '[]'::jsonb)
		FROM features f JOIN lookup_values lv ON lv.id=f.type
		WHERE f.org_id=$1 AND f.deleted_at IS NULL AND lv.code IN ('well','borewell','tank','pond','canal','river')
		  AND ($2 = '' OR f.farm_id::text = $2)`, httpx.OrgID(c), c.Query("farm_id")).Scan(&j)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": j})
}
