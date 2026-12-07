// Package weather: shared weather points (OpenWeatherMap) and daily weather per farm.
//
// A farm's optional place (village/city typed by the owner) + district + state is geocoded once
// to a point rounded to a 0.1° grid (≈11 km) that farms share; only the point id is stored on the
// farm, and the geocode cache keeps a hash of the query, never the text. No place or no match →
// the district centroid (regions.forecast_lat/lon). Points in use are fetched at most twice a
// day (One Call daily: today's row goes to weather_daily, the 8-day forecast is cached on the
// point). Farms may also enter daily weather by hand (rain gauge, min/max thermometer); manual
// rows win over API rows on the same date.
package weather

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/history"
	"app/internal/platform/httpx"
	"app/internal/platform/kit"
	"app/internal/platform/perm"
)

// FetchEvery is the minimum gap between two fetches of one point (2 fetches/day).
const FetchEvery = 11 * time.Hour

type Module struct{ d *kit.Deps }

// Register mounts /weather. group(prefix) must already run Auth + perm.Load + Idempotency.
func Register(group func(prefix string) fiber.Router, d *kit.Deps) {
	m := &Module{d}
	r := group("/weather")
	r.Get("/", perm.Require("weather.view"), m.get)
	r.Post("/", perm.Require("weather.create"), m.putManual)
	r.Delete("/:id", perm.Require("weather.delete"), m.deleteManual)
	group("/incident-suggestions").Get("/", perm.Require("risks.create"), m.suggestions)
}

// Job is the periodic task: resolve farm points, then fetch due points. client may be nil
// (no API key): district points still resolve, nothing is fetched.
func Job(pool db.Querier, client Client) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := Resolve(ctx, pool, client); err != nil {
			return err
		}
		_, err := FetchDue(ctx, pool, client)
		return err
	}
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

func upsertPoint(ctx context.Context, q db.Querier, lat, lon float64) (uuid.UUID, error) {
	var id uuid.UUID
	err := q.QueryRow(ctx, `INSERT INTO weather_points(lat, lon) VALUES ($1, $2)
		ON CONFLICT (lat, lon) DO UPDATE SET lat = EXCLUDED.lat RETURNING id`, round1(lat), round1(lon)).Scan(&id)
	return id, err
}

// Resolve sets weather_point_id on every live farm whose place/district changed since it was
// last resolved (farms.weather_query_hash).
func Resolve(ctx context.Context, pool db.Querier, client Client) error {
	rows, err := pool.Query(ctx, `SELECT f.id, f.place_text, coalesce(d.name, ''), coalesce(s.name, ''), o.country_code, f.weather_query_hash,
			coalesce(d.forecast_lat, s.forecast_lat), coalesce(d.forecast_lon, s.forecast_lon)
		FROM farms f JOIN orgs o ON o.id = f.org_id
		LEFT JOIN regions d ON d.id = f.district_id
		LEFT JOIN regions s ON s.id = coalesce(d.parent_id, o.region_id)
		WHERE f.deleted_at IS NULL`)
	if err != nil {
		return err
	}
	type farm struct {
		id                           uuid.UUID
		place, district, state, ctry string
		hash                         []byte
		lat, lon                     *float64
	}
	var farms []farm
	for rows.Next() {
		var f farm
		if err := rows.Scan(&f.id, &f.place, &f.district, &f.state, &f.ctry, &f.hash, &f.lat, &f.lon); err != nil {
			rows.Close()
			return err
		}
		farms = append(farms, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, f := range farms {
		parts := []string{}
		for _, p := range []string{strings.TrimSpace(f.place), f.district, f.state, f.ctry} {
			if p != "" {
				parts = append(parts, p)
			}
		}
		query := strings.Join(parts, ", ")
		sum := sha256.Sum256([]byte(strings.ToLower(query)))
		hash := sum[:]
		if string(hash) == string(f.hash) {
			continue
		}
		var point *uuid.UUID
		if strings.TrimSpace(f.place) != "" {
			var cached *uuid.UUID
			var at time.Time
			err := pool.QueryRow(ctx, `SELECT point_id, resolved_at FROM weather_geocodes WHERE query_hash=$1`, hash).Scan(&cached, &at)
			switch {
			case err == nil && (cached != nil || time.Since(at) < 30*24*time.Hour):
				point = cached
			case err != nil && !errors.Is(err, pgx.ErrNoRows):
				return err
			case client != nil:
				lat, lon, found, gerr := client.Geocode(ctx, query)
				if gerr != nil {
					continue // try again next run
				}
				if found {
					id, err := upsertPoint(ctx, pool, lat, lon)
					if err != nil {
						return err
					}
					point = &id
				}
				if _, err := pool.Exec(ctx, `INSERT INTO weather_geocodes(query_hash, point_id) VALUES ($1, $2)
					ON CONFLICT (query_hash) DO UPDATE SET point_id = EXCLUDED.point_id, resolved_at = now()`, hash, point); err != nil {
					return err
				}
			default:
				hash = nil // no API: use the district now, geocode once a key is configured
			}
		}
		if point == nil && f.lat != nil && f.lon != nil {
			id, err := upsertPoint(ctx, pool, *f.lat, *f.lon)
			if err != nil {
				return err
			}
			point = &id
		}
		if _, err := pool.Exec(ctx, `UPDATE farms SET weather_point_id=$2, weather_query_hash=$3 WHERE id=$1`, f.id, point, hash); err != nil {
			return err
		}
	}
	return nil
}

// FetchDue fetches every point used by a live farm and not fetched in FetchEvery; returns how
// many points were fetched.
func FetchDue(ctx context.Context, pool db.Querier, client Client) (int, error) {
	if client == nil {
		return 0, nil
	}
	rows, err := pool.Query(ctx, `SELECT p.id, p.lat::float8, p.lon::float8 FROM weather_points p
		WHERE EXISTS(SELECT 1 FROM farms f WHERE f.weather_point_id = p.id AND f.deleted_at IS NULL)
		  AND (p.fetched_at IS NULL OR p.fetched_at < now() - $1::interval) ORDER BY p.fetched_at NULLS FIRST LIMIT 500`,
		FetchEvery.String())
	if err != nil {
		return 0, err
	}
	type pt struct {
		id       uuid.UUID
		lat, lon float64
	}
	var pts []pt
	for rows.Next() {
		var p pt
		if err := rows.Scan(&p.id, &p.lat, &p.lon); err != nil {
			rows.Close()
			return 0, err
		}
		pts = append(pts, p)
	}
	rows.Close()
	n := 0
	for _, p := range pts {
		days, err := client.Daily(ctx, p.lat, p.lon)
		if err != nil {
			continue // next run retries
		}
		fc, _ := json.Marshal(days)
		if _, err := pool.Exec(ctx, `UPDATE weather_points SET fetched_at=now(), forecast=$2 WHERE id=$1`, p.id, fc); err != nil {
			return n, err
		}
		if len(days) > 0 {
			d := days[0]
			if _, err := pool.Exec(ctx, `INSERT INTO weather_daily(weather_point_id, date, tmin, tmax, rain_mm, rh, wind, clouds, pressure, dew_point, uvi, source)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,'api')
				ON CONFLICT (weather_point_id, date) WHERE weather_point_id IS NOT NULL DO UPDATE SET tmin=EXCLUDED.tmin, tmax=EXCLUDED.tmax,
					rain_mm=EXCLUDED.rain_mm, rh=EXCLUDED.rh, wind=EXCLUDED.wind, clouds=EXCLUDED.clouds, pressure=EXCLUDED.pressure,
					dew_point=EXCLUDED.dew_point, uvi=EXCLUDED.uvi, version=weather_daily.version+1`,
				p.id, d.Date, d.TMin, d.TMax, d.RainMM, d.RH, d.Wind, d.Clouds, d.Pressure, d.DewPoint, d.UVI); err != nil {
				return n, err
			}
		}
		n++
	}
	return n, nil
}

func validDate(s string) bool { _, err := time.Parse("2006-01-02", s); return err == nil }

func validation(f map[string]string) error {
	return &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Check the highlighted fields", Fields: f}
}

// get: GET /v1/weather?farm_id=…&from=&to= (default the last 7 days) → days (manual wins over
// api per date) + the point's forecast when fetched in the last 2 days.
func (m *Module) get(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	farm, err := uuid.Parse(c.Query("farm_id"))
	if err != nil {
		if err := m.d.DB.QueryRow(c, `SELECT id FROM farms WHERE org_id=$1 AND deleted_at IS NULL`, org).Scan(&farm); err != nil {
			return validation(map[string]string{"farm_id": "required"})
		}
	}
	var today string
	if err := m.d.DB.QueryRow(c, `SELECT to_char((now() AT TIME ZONE co.timezone)::date, 'YYYY-MM-DD')
		FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1`, org).Scan(&today); err != nil {
		return err
	}
	to := c.Query("to", today)
	from := c.Query("from")
	if from == "" && validDate(to) {
		t, _ := time.Parse("2006-01-02", to)
		from = t.AddDate(0, 0, -6).Format("2006-01-02")
	}
	if !validDate(from) || !validDate(to) || from > to {
		return validation(map[string]string{"from": "invalid"})
	}
	var j json.RawMessage
	err = m.d.DB.QueryRow(c, `SELECT jsonb_build_object('farm_id', f.id, 'has_point', f.weather_point_id IS NOT NULL,
			'fetched_at', p.fetched_at,
			'days', coalesce((SELECT jsonb_agg(x.j ORDER BY x.date DESC) FROM (
				SELECT DISTINCT ON (w.date) w.date, to_jsonb(w) - 'org_id' - 'weather_point_id' - 'created_by' - 'updated_by' AS j
				FROM weather_daily w
				WHERE w.deleted_at IS NULL AND w.date BETWEEN $3::date AND $4::date
				  AND (w.farm_id = f.id OR (w.weather_point_id IS NOT NULL AND w.weather_point_id = f.weather_point_id))
				ORDER BY w.date, (w.source = 'api')) x), '[]'::jsonb),
			'forecast', CASE WHEN p.fetched_at > now() - interval '2 days' THEN p.forecast ELSE '[]'::jsonb END)
		FROM farms f LEFT JOIN weather_points p ON p.id = f.weather_point_id
		WHERE f.id=$1 AND f.org_id=$2 AND f.deleted_at IS NULL`, farm, org, from, to).Scan(&j)
	if errors.Is(err, pgx.ErrNoRows) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

type manualIn struct {
	ID         *uuid.UUID `json:"id"`
	FarmID     uuid.UUID  `json:"farm_id"`
	Date       string     `json:"date"`
	TMin       *float64   `json:"tmin"`
	TMax       *float64   `json:"tmax"`
	RainMM     *float64   `json:"rain_mm"`
	RH         *float64   `json:"rh"`
	Wind       *float64   `json:"wind"`
	Notes      string     `json:"notes"`
	DeviceTime *time.Time `json:"device_time"`
}

// putManual records (or replaces) the farm's manual weather for a date.
func (m *Module) putManual(c fiber.Ctx) error {
	var in manualIn
	if err := c.Bind().Body(&in); err != nil {
		return httpx.Err(400, "bad_request", "Malformed request body")
	}
	org, by := httpx.OrgID(c), httpx.UserID(c)
	f := map[string]string{}
	if in.Date == "" {
		in.Date = time.Now().Format("2006-01-02")
	}
	if !validDate(in.Date) || in.Date > time.Now().AddDate(0, 0, 1).Format("2006-01-02") {
		f["date"] = "invalid"
	}
	rng := func(key string, v *float64, lo, hi float64) {
		if v != nil && (*v < lo || *v > hi || math.IsNaN(*v)) {
			f[key] = "invalid"
		}
	}
	rng("tmin", in.TMin, -60, 60)
	rng("tmax", in.TMax, -60, 60)
	rng("rain_mm", in.RainMM, 0, 2000)
	rng("rh", in.RH, 0, 100)
	rng("wind", in.Wind, 0, 100)
	if in.TMin != nil && in.TMax != nil && *in.TMin > *in.TMax {
		f["tmin"] = "invalid"
	}
	if in.TMin == nil && in.TMax == nil && in.RainMM == nil && in.RH == nil && in.Wind == nil {
		f["rain_mm"] = "required"
	}
	if len([]rune(in.Notes)) > 1000 {
		f["notes"] = "too_long"
	}
	var ok bool
	if err := m.d.DB.QueryRow(c, `SELECT EXISTS(SELECT 1 FROM farms WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL)`, in.FarmID, org).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		f["farm_id"] = "invalid"
	}
	if len(f) > 0 {
		return validation(f)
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
	var j json.RawMessage
	var rid uuid.UUID
	err = tx.QueryRow(c, `INSERT INTO weather_daily(id, org_id, farm_id, date, tmin, tmax, rain_mm, rh, wind, notes, source, created_by, updated_by, device_time)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,'manual',$11,$11,$12)
		ON CONFLICT (farm_id, date, source) WHERE farm_id IS NOT NULL AND deleted_at IS NULL DO UPDATE SET tmin=EXCLUDED.tmin, tmax=EXCLUDED.tmax,
			rain_mm=EXCLUDED.rain_mm, rh=EXCLUDED.rh, wind=EXCLUDED.wind, notes=EXCLUDED.notes, updated_by=EXCLUDED.updated_by,
			device_time=EXCLUDED.device_time, version=weather_daily.version+1
		RETURNING id, to_jsonb(weather_daily) - 'org_id' - 'weather_point_id'`,
		id, org, in.FarmID, in.Date, in.TMin, in.TMax, in.RainMM, in.RH, in.Wind, strings.TrimSpace(in.Notes), by, in.DeviceTime).Scan(&rid, &j)
	if err != nil {
		return err
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "weather_daily", EntityID: rid, Op: "update", By: by,
		Diff: map[string]any{"date": in.Date, "tmin": in.TMin, "tmax": in.TMax, "rain_mm": in.RainMM, "rh": in.RH, "wind": in.Wind}}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	c.Status(201).Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
	return c.Send(j)
}

func (m *Module) deleteManual(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	org := httpx.OrgID(c)
	tx, err := m.d.DB.Begin(c)
	if err != nil {
		return err
	}
	defer tx.Rollback(c)
	tag, err := tx.Exec(c, `UPDATE weather_daily SET deleted_at=now(), updated_by=$3 WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`, id, org, httpx.UserID(c))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return httpx.ErrNotFound
	}
	if err := history.Record(c, tx, history.Entry{OrgID: org, Entity: "weather_daily", EntityID: id, Op: "delete", By: httpx.UserID(c)}); err != nil {
		return err
	}
	if err := tx.Commit(c); err != nil {
		return err
	}
	return c.SendStatus(204)
}

// Weather events worth an incident (TODO 29). Thresholds follow IMD's daily categories: heavy rain ≥ 64.5 mm,
// gale ≥ 17 m/s, heat ≥ 42 °C, frost ≤ 2 °C. A farm-day already holding a weather/flood incident is not suggested.
const (
	heavyRainMM = 64.5
	galeMS      = 17.0
	heatC       = 42.0
	frostC      = 2.0
)

// suggestions: GET /v1/incident-suggestions?days=14 — farm-days of the last N days (max 60) with extreme
// weather and no weather/flood incident yet, newest first. Farm-scoped members see their farms only.
func (m *Module) suggestions(c fiber.Ctx) error {
	org := httpx.OrgID(c)
	days := fiber.Query[int](c, "days", 14)
	if days < 1 || days > 60 {
		return validation(map[string]string{"days": "invalid"})
	}
	args := []any{org, days, heavyRainMM, galeMS, heatC, frostC}
	scope := ""
	if a := perm.FromCtx(c); !a.IsOwner && a.Scope != nil {
		sc, sargs := perm.ScopeSQL(a, perm.ScopeCols{Farm: "f.id"}, len(args)+1)
		if sc != "" {
			scope = " AND " + sc
			args = append(args, sargs...)
		}
	}
	rows, err := m.d.DB.Query(c, `SELECT f.id, f.name, x.date::text, x.rain_mm, x.wind, x.tmax, x.tmin
		FROM farms f CROSS JOIN LATERAL (
			SELECT DISTINCT ON (w.date) w.date, w.rain_mm, w.wind, w.tmax, w.tmin FROM weather_daily w
			WHERE w.deleted_at IS NULL AND w.date > org_today($1) - $2::int AND w.date <= org_today($1)
			  AND (w.farm_id = f.id OR (w.weather_point_id IS NOT NULL AND w.weather_point_id = f.weather_point_id))
			ORDER BY w.date, (w.source = 'api')) x
		WHERE f.org_id=$1 AND f.deleted_at IS NULL`+scope+`
		  AND (x.rain_mm >= $3 OR x.wind >= $4 OR x.tmax >= $5 OR x.tmin <= $6)
		  AND NOT EXISTS (SELECT 1 FROM incidents i WHERE i.org_id=$1 AND i.farm_id=f.id AND i.date=x.date
		    AND i.kind IN ('weather','flood') AND i.deleted_at IS NULL)
		ORDER BY x.date DESC, f.name LIMIT 100`, args...)
	if err != nil {
		return err
	}
	type sug struct {
		FarmID   uuid.UUID `json:"farm_id"`
		FarmName string    `json:"farm_name"`
		Date     string    `json:"date"`
		Kind     string    `json:"kind"`
		Severity string    `json:"severity"`
		Reasons  []string  `json:"reasons"`
		RainMM   *float64  `json:"rain_mm"`
		Wind     *float64  `json:"wind"`
		TMax     *float64  `json:"tmax"`
		TMin     *float64  `json:"tmin"`
	}
	items := []sug{}
	for rows.Next() {
		var x sug
		if err := rows.Scan(&x.FarmID, &x.FarmName, &x.Date, &x.RainMM, &x.Wind, &x.TMax, &x.TMin); err != nil {
			rows.Close()
			return err
		}
		x.Kind, x.Severity = "weather", "medium"
		if x.RainMM != nil && *x.RainMM >= heavyRainMM {
			x.Reasons = append(x.Reasons, "heavy_rain")
			x.Kind = "flood"
			if *x.RainMM >= 204.5 { // IMD "extremely heavy"
				x.Severity = "high"
			}
		}
		if x.Wind != nil && *x.Wind >= galeMS {
			x.Reasons = append(x.Reasons, "gale")
		}
		if x.TMax != nil && *x.TMax >= heatC {
			x.Reasons = append(x.Reasons, "heat")
		}
		if x.TMin != nil && *x.TMin <= frostC {
			x.Reasons = append(x.Reasons, "frost")
		}
		items = append(items, x)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return c.JSON(fiber.Map{"items": items})
}
