package insights

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Herd and animal metrics (M12-B5, RULES §16), each with its missing-data reasons:
//   - group: milk per animal per day, eggs per hen-day (laying %), mortality %, feed conversion ratio, feed cost per
//     kg of live weight gained, conception rate (added to GET /v1/insights/animal-groups/:id next to the feed metrics);
//   - animal (GET /v1/insights/animals/:id): milk per day, lactation yield, days in milk, calving interval, conception rate.

// feedKgPer converts an item unit to kg (feed in other units cannot enter the FCR).
var feedKgPer = map[string]float64{"kg": 1, "g": 0.001, "quintal": 100, "t": 1000}

// breedingEvent is one service / pregnancy check / birth of an animal, oldest first.
type breedingEvent struct {
	Kind, Result string
	Date         time.Time
}

// Conception counts services and those that led to a pregnancy: a "pregnant" check or a birth after the service and
// before the next one.
func Conception(evs []breedingEvent) (conceived, services int) {
	for i, e := range evs {
		if e.Kind != "service" {
			continue
		}
		services++
		for _, n := range evs[i+1:] {
			if n.Kind == "service" {
				break
			}
			if n.Kind == "birth" || (n.Kind == "pregnancy_check" && n.Result == "pregnant") {
				conceived++
				break
			}
		}
	}
	return conceived, services
}

func missingMetric(key, unit string, m Missing) Metric {
	return Metric{Key: key, Unit: unit, Missing: []Missing{m}}
}

func valueMetric(key, unit string, v float64) Metric {
	return Metric{Key: key, Unit: unit, Value: val(round(v)), Completeness: 1, Missing: []Missing{}}
}

// breedingEvents of the given animals (nil: every animal of the group), oldest first, keyed by animal.
func breedingEvents(ctx context.Context, q db.Querier, org uuid.UUID, animal, group *uuid.UUID) (map[uuid.UUID][]breedingEvent, error) {
	rows, err := q.Query(ctx, `SELECT e.animal_id, e.kind, coalesce(e.result, ''), e.date FROM animal_events e
		JOIN animals a ON a.id=e.animal_id AND a.deleted_at IS NULL
		WHERE e.org_id=$1 AND e.deleted_at IS NULL AND e.kind IN ('service','pregnancy_check','birth')
		  AND ($2::uuid IS NULL OR e.animal_id=$2) AND ($3::uuid IS NULL OR a.group_id=$3)
		ORDER BY e.animal_id, e.date, e.created_at`, org, animal, group)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID][]breedingEvent{}
	for rows.Next() {
		var id uuid.UUID
		var e breedingEvent
		if err := rows.Scan(&id, &e.Kind, &e.Result, &e.Date); err != nil {
			return nil, err
		}
		out[id] = append(out[id], e)
	}
	return out, rows.Err()
}

// GroupHerdMetrics for [from, to]; feedCost is the group's feed_cost metric (GroupFeedMetrics) for the same period.
func GroupHerdMetrics(ctx context.Context, q db.Querier, org, group uuid.UUID, from, to string, feedCost Metric) ([]Metric, error) {
	fix := "/livestock/group/" + group.String()
	miss := func(code, label string) Missing {
		return Missing{Code: code, Entity: "animal_group", ID: group.String(), Label: label, FixPath: fix}
	}
	var days int
	var heads, deaths, milkL, animalDays, eggs float64
	var milkRows, eggRows int
	if err := q.QueryRow(ctx, `SELECT $4::date - $3::date + 1,
			(coalesce(g.head_count, 0) + (SELECT count(*) FROM animals a WHERE a.group_id=g.id AND a.deleted_at IS NULL
				AND a.status NOT IN ('sold','dead','culled','missing')))::float8,
			(SELECT coalesce(sum(CASE WHEN e.animal_id IS NULL THEN coalesce((e.measures->>'count')::numeric, 1) ELSE 1 END), 0)::float8
				FROM animal_events e LEFT JOIN animals a ON a.id=e.animal_id
				WHERE e.org_id=g.org_id AND e.deleted_at IS NULL AND e.kind='death' AND e.date BETWEEN $3::date AND $4::date
				  AND (e.group_id=g.id OR a.group_id=g.id)),
			coalesce(sum(CASE WHEN p.unit='kg' THEN p.qty / $5 ELSE p.qty END) FILTER (WHERE p.product='milk'), 0)::float8,
			count(DISTINCT (p.animal_id, p.date)) FILTER (WHERE p.product='milk' AND p.animal_id IS NOT NULL)::float8,
			count(*) FILTER (WHERE p.product='milk'),
			coalesce(sum(p.qty) FILTER (WHERE p.product='eggs'), 0)::float8, count(*) FILTER (WHERE p.product='eggs')
		FROM animal_groups g LEFT JOIN production_records p ON p.org_id=g.org_id AND p.group_id=g.id AND p.deleted_at IS NULL
			AND p.date BETWEEN $3::date AND $4::date
		WHERE g.org_id=$1 AND g.id=$2 GROUP BY g.id`, org, group, from, to, milkKgPerL).
		Scan(&days, &heads, &deaths, &milkL, &animalDays, &milkRows, &eggs, &eggRows); err != nil {
		return nil, err
	}
	var out []Metric

	// milk per animal per day: litres ÷ cow-days with a milk record (a group-only row counts as one cow-day)
	if milkRows == 0 {
		out = append(out, missingMetric("milk_per_animal_day", "l", miss("no_milk", "No milk recorded for this group in this period")))
	} else {
		if animalDays == 0 {
			animalDays = float64(days)
		}
		out = append(out, valueMetric("milk_per_animal_day", "l", milkL/animalDays))
	}

	// laying %: eggs ÷ (birds now × days)
	switch {
	case eggRows == 0:
		out = append(out, missingMetric("eggs_per_hen_day", "%", miss("no_eggs", "No eggs recorded for this group in this period")))
	case heads <= 0:
		out = append(out, missingMetric("eggs_per_hen_day", "%", miss("no_animals", "The group has no birds now")))
	default:
		v, _ := EggsPerHenDay(eggs, heads*float64(days))
		out = append(out, valueMetric("eggs_per_hen_day", "%", v))
	}

	// mortality: deaths in the period ÷ (heads now + those deaths)
	if v, ok := MortalityPct(deaths, heads+deaths); ok {
		out = append(out, valueMetric("mortality_pct", "%", v))
	} else {
		out = append(out, missingMetric("mortality_pct", "%", miss("no_animals", "The group has no animals")))
	}

	// feed kg (done group activities) and live weight gained (weighings of animals, or group sample weighings × heads)
	var feedKg float64
	var notKg int
	rows, err := q.Query(ctx, `SELECT i.unit, sum(ai.qty)::float8 FROM activities a JOIN orgs o ON o.id=a.org_id
		JOIN countries co ON co.code=o.country_code
		JOIN activity_inputs ai ON ai.activity_id=a.id AND ai.deleted_at IS NULL JOIN items i ON i.id=ai.item_id
		WHERE a.org_id=$1 AND a.animal_group_id=$2 AND a.deleted_at IS NULL AND a.status='done'
		  AND (a.done_at AT TIME ZONE co.timezone)::date BETWEEN $3::date AND $4::date GROUP BY i.unit`, org, group, from, to)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var unit string
		var qty float64
		if err := rows.Scan(&unit, &qty); err != nil {
			rows.Close()
			return nil, err
		}
		if k, ok := feedKgPer[unit]; ok {
			feedKg += qty * k
		} else {
			notKg++
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var gain float64
	var weighed int
	if err := q.QueryRow(ctx, `WITH w AS (
			SELECT e.animal_id, e.group_id, e.date, e.created_at, (e.measures->>'weight_kg')::float8 AS kg
			FROM animal_events e LEFT JOIN animals a ON a.id=e.animal_id
			WHERE e.org_id=$1 AND e.deleted_at IS NULL AND e.kind='weight' AND e.measures ? 'weight_kg' AND e.date <= $4::date
			  AND ((e.animal_id IS NOT NULL AND a.group_id=$2 AND a.deleted_at IS NULL) OR (e.animal_id IS NULL AND e.group_id=$2))),
		s AS (SELECT coalesce(animal_id, group_id) AS sub, animal_id IS NULL AS grp,
			(array_agg(kg ORDER BY date DESC, created_at DESC) FILTER (WHERE date <= $3::date))[1] AS before,
			(array_agg(kg ORDER BY date, created_at) FILTER (WHERE date > $3::date))[1] AS first_in,
			(array_agg(kg ORDER BY date DESC, created_at DESC) FILTER (WHERE date > $3::date))[1] AS last_in,
			count(*) FILTER (WHERE date > $3::date) AS n_in
			FROM w GROUP BY 1, 2)
		SELECT coalesce(sum((last_in - coalesce(before, first_in)) * CASE WHEN grp THEN $5::float8 ELSE 1 END)
			FILTER (WHERE last_in IS NOT NULL AND (before IS NOT NULL OR n_in >= 2)), 0),
			count(*) FILTER (WHERE last_in IS NOT NULL AND (before IS NOT NULL OR n_in >= 2))
		FROM s`, org, group, from, to, heads).Scan(&gain, &weighed); err != nil {
		return nil, err
	}
	fcr := Metric{Key: "fcr", Unit: "kg/kg", Completeness: 1, Missing: []Missing{}}
	gainM := Metric{Key: "weight_gain", Unit: "kg", Completeness: 1, Missing: []Missing{}}
	noGain := miss("no_weights", "Weigh the animals (or a sample of the flock) at the start and end of the period")
	if weighed == 0 || gain <= 0 {
		gainM.Completeness, gainM.Missing = 0, []Missing{noGain}
	} else {
		gainM.Value = val(round(gain))
	}
	switch {
	case feedKg <= 0:
		fcr.Missing = append(fcr.Missing, miss("no_feed", "No feed in kg given to this group in this period"))
	case gainM.Value == nil:
		fcr.Missing = append(fcr.Missing, noGain)
	default:
		v, _ := FCR(feedKg, gain)
		fcr.Value = val(v)
	}
	if notKg > 0 {
		fcr.Missing = append(fcr.Missing, Missing{Code: "feed_not_kg", Entity: "item", Label: "Some feed is not counted in kg (bags, litres): it is left out", FixPath: "/stock"})
		if fcr.Value != nil {
			fcr.Completeness = 0.5
		}
	}
	if fcr.Value == nil {
		fcr.Completeness = 0
	}
	out = append(out, gainM, fcr, Ratio("feed_cost_per_kg_gain", "money/kg", feedCost, gainM, 1, noGain))

	// conception rate of the group's animals: services in the period
	evs, err := breedingEvents(ctx, q, org, nil, &group)
	if err != nil {
		return nil, err
	}
	ft, _ := time.Parse("2006-01-02", from)
	tt, _ := time.Parse("2006-01-02", to)
	var conceived, services int
	for _, list := range evs {
		for i, e := range list {
			if e.Kind == "service" && !e.Date.Before(ft) && !e.Date.After(tt) {
				services++
				if firstServiceConceived(list[i:]) {
					conceived++
				}
			}
		}
	}
	if v, ok := ConceptionRate(conceived, services); ok {
		out = append(out, valueMetric("conception_rate", "%", v))
	} else {
		out = append(out, missingMetric("conception_rate", "%", miss("no_services", "No services (AI or bull) recorded in this period")))
	}
	return out, nil
}

// firstServiceConceived: the service at evs[0] led to a pregnancy before the next service.
func firstServiceConceived(evs []breedingEvent) bool {
	c, _ := Conception(evs[:nextService(evs)])
	return c > 0
}

func nextService(evs []breedingEvent) int {
	for i := 1; i < len(evs); i++ {
		if evs[i].Kind == "service" {
			return i
		}
	}
	return len(evs)
}

// AnimalMetrics: milk per day in [from, to], lactation yield and days in milk of the current (or last) lactation,
// calving interval and conception rate over the animal's life.
func AnimalMetrics(ctx context.Context, q db.Querier, org, animal uuid.UUID, from, to string) ([]Metric, error) {
	fix := "/livestock/animal/" + animal.String()
	miss := func(code, label string) Missing {
		return Missing{Code: code, Entity: "animal", ID: animal.String(), Label: label, FixPath: fix}
	}
	var milkL float64
	var milkDays int
	var lastBirth, dryOff *time.Time
	var today time.Time
	var lactation float64
	if err := q.QueryRow(ctx, `WITH b AS (SELECT max(date) AS d FROM animal_events WHERE org_id=$1 AND animal_id=$2 AND kind='birth' AND deleted_at IS NULL)
		SELECT
			(SELECT coalesce(sum(CASE WHEN unit='kg' THEN qty / $5 ELSE qty END), 0)::float8 FROM production_records
				WHERE org_id=$1 AND animal_id=$2 AND product='milk' AND deleted_at IS NULL AND date BETWEEN $3::date AND $4::date),
			(SELECT count(DISTINCT date) FROM production_records
				WHERE org_id=$1 AND animal_id=$2 AND product='milk' AND deleted_at IS NULL AND date BETWEEN $3::date AND $4::date),
			b.d,
			(SELECT min(date) FROM animal_events WHERE org_id=$1 AND animal_id=$2 AND kind='dry_off' AND deleted_at IS NULL AND date >= b.d),
			org_today($1),
			(SELECT coalesce(sum(CASE WHEN unit='kg' THEN qty / $5 ELSE qty END), 0)::float8 FROM production_records
				WHERE org_id=$1 AND animal_id=$2 AND product='milk' AND deleted_at IS NULL AND date >= b.d)
		FROM b`, org, animal, from, to, milkKgPerL).Scan(&milkL, &milkDays, &lastBirth, &dryOff, &today, &lactation); err != nil {
		return nil, err
	}
	var out []Metric
	if milkDays == 0 {
		out = append(out, missingMetric("milk_per_day", "l", miss("no_milk", "No milk recorded for this animal in this period")))
	} else {
		out = append(out, valueMetric("milk_per_day", "l", milkL/float64(milkDays)))
	}
	noBirth := miss("no_birth", "No birth recorded: record her last calving to see her lactation")
	if dim, ok := DaysInMilk(lastBirth, dryOff, today); ok {
		out = append(out, valueMetric("lactation_yield", "l", lactation), valueMetric("days_in_milk", "days", float64(dim)))
	} else {
		out = append(out, missingMetric("lactation_yield", "l", noBirth), missingMetric("days_in_milk", "days", noBirth))
	}
	evs, err := breedingEvents(ctx, q, org, &animal, nil)
	if err != nil {
		return nil, err
	}
	var births []time.Time
	for _, e := range evs[animal] {
		if e.Kind == "birth" {
			births = append(births, e.Date)
		}
	}
	if v, ok := CalvingInterval(births); ok {
		out = append(out, valueMetric("calving_interval", "days", v))
	} else {
		out = append(out, missingMetric("calving_interval", "days", miss("one_birth", "Needs two births or more")))
	}
	if v, ok := ConceptionRate(Conception(evs[animal])); ok {
		out = append(out, valueMetric("conception_rate", "%", v))
	} else {
		out = append(out, missingMetric("conception_rate", "%", miss("no_services", "No services (AI or bull) recorded")))
	}
	return out, nil
}

// period reads ?from=&to= (default: the last 30 days up to today).
func period(c fiber.Ctx, today string) (string, string, error) {
	to, from := c.Query("to", today), c.Query("from")
	tt, err1 := time.Parse("2006-01-02", to)
	if from == "" {
		from = tt.AddDate(0, 0, -29).Format("2006-01-02")
	}
	ft, err2 := time.Parse("2006-01-02", from)
	if err1 != nil || err2 != nil || ft.After(tt) || tt.Sub(ft) > 3660*24*time.Hour {
		return "", "", &httpx.APIError{Status: 422, Code: "validation_failed", Message: "Choose a valid period", Fields: map[string]string{"from": "invalid"}}
	}
	return from, to, nil
}

// animalMetrics: GET /v1/insights/animals/:id?from=&to=.
func (m *Module) animalMetrics(c fiber.Ctx) error {
	id, err := idParam(c)
	if err != nil {
		return err
	}
	org := httpx.OrgID(c)
	cond, args := perm.ScopeSQL(perm.FromCtx(c), perm.ScopeCols{Farm: "farm_id"}, 3)
	sql := `SELECT org_today($2)::text FROM animals WHERE id=$1 AND org_id=$2 AND deleted_at IS NULL`
	if cond != "" {
		sql += " AND " + cond
	}
	var today string
	if err := m.d.DB.QueryRow(c, sql, append([]any{id, org}, args...)...).Scan(&today); errors.Is(err, pgx.ErrNoRows) {
		return notFound()
	} else if err != nil {
		return err
	}
	from, to, err := period(c, today)
	if err != nil {
		return err
	}
	ms, err := AnimalMetrics(c, m.d.DB, org, id, from, to)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"level": "animal", "id": id, "from": from, "to": to, "metrics": visible(c, ms)})
}
