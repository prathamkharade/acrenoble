// Package coldchain judges a trip's cargo temperature (M13-B4, RULES §17 Cold chain). A trip's readings come from
// meters placed on it (kind cargo_temp: a logger device or typed by hand). Readings outside the trip's range for at
// least N minutes (orgs.alert_thresholds.cold_excursion_minutes, default 30) are an excursion: a trip_excursions row,
// a high alert (cold_excursion, opened once per excursion, closed by people), the trip and every lot it carries
// flagged cold_excursion. Check is called in the same transaction as the reading that may change the answer (manual
// reading, sensor ingest, trip range or load change). It imports only platform packages so that the assets, sensors
// and money modules can all call it.
package coldchain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/push"
)

// Kind is the meter kind of cargo temperature.
const Kind = "cargo_temp"

// DefaultMinutes is the excursion threshold when the org has not set one.
const DefaultMinutes = 30

// GapMinutes: manual readings further apart than this leave a gap the trip page shows.
const GapMinutes = 60

type Reading struct {
	TS    time.Time
	Value float64
}

type Excursion struct {
	Start, End time.Time
	Peak       float64
	Ongoing    bool
}

// Minutes is the excursion's length.
func (e Excursion) Minutes() int { return int(e.End.Sub(e.Start).Round(time.Second) / time.Minute) }

// Find returns the excursions in readings (sorted by time). A run of out-of-range readings starts at its first
// reading and ends at the next in-range reading (or, when still out, at its last reading: ongoing). Runs shorter
// than min are not excursions. lo/hi nil = no bound on that side.
func Find(rs []Reading, lo, hi *float64, min time.Duration) []Excursion {
	out := func(v float64) bool { return (lo != nil && v < *lo) || (hi != nil && v > *hi) }
	dist := func(v float64) float64 {
		if lo != nil && v < *lo {
			return *lo - v
		}
		if hi != nil && v > *hi {
			return v - *hi
		}
		return 0
	}
	var res []Excursion
	var cur *Excursion
	for _, r := range rs {
		switch {
		case out(r.Value) && cur == nil:
			cur = &Excursion{Start: r.TS, End: r.TS, Peak: r.Value, Ongoing: true}
		case out(r.Value):
			cur.End = r.TS
			if dist(r.Value) > dist(cur.Peak) {
				cur.Peak = r.Value
			}
		case cur != nil:
			cur.End, cur.Ongoing = r.TS, false
			if cur.End.Sub(cur.Start) >= min {
				res = append(res, *cur)
			}
			cur = nil
		}
	}
	if cur != nil && cur.End.Sub(cur.Start) >= min {
		res = append(res, *cur)
	}
	return res
}

// Gaps returns the stretches between consecutive readings longer than GapMinutes.
func Gaps(rs []Reading) [][2]time.Time {
	var g [][2]time.Time
	for i := 1; i < len(rs); i++ {
		if rs[i].TS.Sub(rs[i-1].TS) > GapMinutes*time.Minute {
			g = append(g, [2]time.Time{rs[i-1].TS, rs[i].TS})
		}
	}
	return g
}

// Minutes returns the org's excursion threshold.
func Minutes(ctx context.Context, q db.Querier, org uuid.UUID) (int, error) {
	var n *int
	if err := q.QueryRow(ctx, `SELECT CASE WHEN jsonb_typeof(alert_thresholds->'cold_excursion_minutes')='number'
		THEN (alert_thresholds->>'cold_excursion_minutes')::numeric::int END FROM orgs WHERE id=$1`, org).Scan(&n); err != nil {
		return 0, err
	}
	if n == nil || *n < 1 {
		return DefaultMinutes, nil
	}
	return *n, nil
}

// TripReadings returns the cargo readings of a trip inside its window (departed or planned → arrived).
func TripReadings(ctx context.Context, q db.Querier, org, trip uuid.UUID) ([]Reading, error) {
	rows, err := q.Query(ctx, `SELECT r.ts, r.value::float8 FROM readings r JOIN meters mt ON mt.id=r.meter_id
		JOIN trips t ON t.id=mt.target_id AND t.org_id=$1
		WHERE r.org_id=$1 AND mt.org_id=$1 AND mt.target_type='trip' AND mt.target_id=$2 AND mt.kind=$3 AND mt.deleted_at IS NULL
		  AND r.deleted_at IS NULL AND r.ts >= coalesce(t.departed_at, t.planned_at) AND (t.arrived_at IS NULL OR r.ts <= t.arrived_at)
		ORDER BY r.ts, r.id`, org, trip, Kind)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Reading, error) {
		var x Reading
		return x, r.Scan(&x.TS, &x.Value)
	})
}

// Check re-judges one trip: rewrites its excursions, flags the trip and its lots, opens an alert per new excursion.
func Check(ctx context.Context, q db.Querier, org, trip uuid.UUID) error {
	var code, status string
	var lo, hi *float64
	err := q.QueryRow(ctx, `SELECT code, status, temp_min::float8, temp_max::float8 FROM trips
		WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL FOR UPDATE`, trip, org).Scan(&code, &status, &lo, &hi)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var found []Excursion
	if (lo != nil || hi != nil) && status != "cancelled" {
		mins, err := Minutes(ctx, q, org)
		if err != nil {
			return err
		}
		rs, err := TripReadings(ctx, q, org, trip)
		if err != nil {
			return err
		}
		found = Find(rs, lo, hi, time.Duration(mins)*time.Minute)
	}
	rows, err := q.Query(ctx, `SELECT started_at FROM trip_excursions WHERE trip_id=$1`, trip)
	if err != nil {
		return err
	}
	had, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	if err != nil {
		return err
	}
	if _, err := q.Exec(ctx, `DELETE FROM trip_excursions WHERE trip_id=$1`, trip); err != nil {
		return err
	}
	for _, e := range found {
		if _, err := q.Exec(ctx, `INSERT INTO trip_excursions(org_id, trip_id, started_at, ended_at, minutes, peak, temp_min, temp_max, ongoing)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`, org, trip, e.Start, e.End, e.Minutes(), e.Peak, lo, hi, e.Ongoing); err != nil {
			return err
		}
		old := false
		for _, h := range had {
			if h.Equal(e.Start) {
				old = true
			}
		}
		if old {
			continue
		}
		id := trip
		if err := push.EventAlert(ctx, q, org, push.Event{Rule: "cold_excursion", Key: trip.String() + ":" + e.Start.UTC().Format(time.RFC3339),
			Severity: "high", Entity: "trips", EntityID: &id, Module: "trips",
			Title:  fmt.Sprintf("Trip %s: cargo at %s °C for %d min (range %s)", code, num(e.Peak), e.Minutes(), rangeText(lo, hi)),
			Params: map[string]any{"trip_id": trip, "code": code, "peak": e.Peak, "minutes": e.Minutes(), "temp_min": lo, "temp_max": hi, "started_at": e.Start}}); err != nil {
			return err
		}
	}
	if len(found) == 0 {
		// the trip flag follows the readings; a lot keeps its flag (it did travel out of range once)
		_, err := q.Exec(ctx, `UPDATE trips SET cold_excursion=false WHERE id=$1 AND cold_excursion`, trip)
		return err
	}
	if _, err := q.Exec(ctx, `UPDATE trips SET cold_excursion=true WHERE id=$1 AND NOT cold_excursion`, trip); err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE lots SET cold_excursion=true, version=version+1 WHERE org_id=$1 AND NOT cold_excursion
		AND id IN (SELECT lot_id FROM trip_loads WHERE trip_id=$2 AND lot_id IS NOT NULL)`, org, trip)
	return err
}

// CheckMeters re-judges the trips that meters (just written) sit on.
func CheckMeters(ctx context.Context, q db.Querier, org uuid.UUID, meters []uuid.UUID) error {
	if len(meters) == 0 {
		return nil
	}
	rows, err := q.Query(ctx, `SELECT DISTINCT target_id FROM meters WHERE org_id=$1 AND id = ANY($2) AND kind=$3 AND target_type='trip'`,
		org, meters, Kind)
	if err != nil {
		return err
	}
	trips, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, t := range trips {
		if err := Check(ctx, q, org, t); err != nil {
			return err
		}
	}
	return nil
}

func num(f float64) string {
	b, _ := json.Marshal(float64(int64(f*10+sign(f)*0.5)) / 10)
	return string(b)
}

func sign(f float64) float64 {
	if f < 0 {
		return -1
	}
	return 1
}

func rangeText(lo, hi *float64) string {
	switch {
	case lo != nil && hi != nil:
		return num(*lo) + "–" + num(*hi) + " °C"
	case lo != nil:
		return "≥ " + num(*lo) + " °C"
	case hi != nil:
		return "≤ " + num(*hi) + " °C"
	}
	return ""
}
