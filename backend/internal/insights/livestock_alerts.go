package insights

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/work"
)

// Livestock alerts (M12-B5, RULES §16). Nightly with every other rule; the sensor ones (barn THI, collar heat and
// illness) also run within seconds of a reading (ingest enqueues sensors.alerts for livestock meter kinds). Nothing
// runs while the org has the livestock module off. Each alert names the animal or group it is about (entity
// animals / animal_groups / lots / devices) so the app can open it.

// livestockSensorRuleNames are the rules livestockSensorRules returns (RunSensorAlerts resolves only these).
var livestockSensorRuleNames = []string{"barn_thi", "collar_heat", "collar_illness"}

const (
	collarRecent  = "2 hours" // readings this recent are compared with the earlier ones of the last 7 days
	collarMinBase = 12        // baseline readings needed (3 hours at 15-minute uplinks)
)

func livestockOn(ctx context.Context, q db.Querier, org uuid.UUID) (bool, error) {
	var on bool
	err := q.QueryRow(ctx, `SELECT 'livestock' = ANY(modules_on) FROM orgs WHERE id=$1`, org).Scan(&on)
	return on, err
}

// livestockRules: milk drop, no heat after a birth, birth due, dose due, flock mortality, withheld product for sale.
func livestockRules(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	if on, err := livestockOn(ctx, q, org); err != nil || !on {
		return nil, err
	}
	var out []found
	for _, r := range []rule{milkDropRule, noHeatRule, birthDueRule, doseDueRule, flockMortalityRule, withheldSaleRule} {
		fs, err := r(ctx, q, org, th)
		if err != nil {
			return nil, err
		}
		out = append(out, fs...)
	}
	return out, nil
}

// livestockSensorRules: barn THI over the limit; collar activity spike (heat) or activity/rumination drop (illness).
func livestockSensorRules(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	if on, err := livestockOn(ctx, q, org); err != nil || !on {
		return nil, err
	}
	out, err := thiRule(ctx, q, org, th)
	if err != nil {
		return nil, err
	}
	c, err := collarRule(ctx, q, org, th)
	return append(out, c...), err
}

func ptr(id uuid.UUID) *uuid.UUID { return &id }

// milkDropRule compares each cow's latest milk day (today or yesterday) with the 7 days before it, session by session:
// only the sessions recorded on the latest day count, so a morning-only day is compared with earlier mornings.
func milkDropRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	rows, err := q.Query(ctx, `SELECT p.animal_id, a.tag, p.date, p.session,
			sum(CASE WHEN p.unit='kg' THEN p.qty / $2 ELSE p.qty END)::float8, org_today($1)
		FROM production_records p JOIN animals a ON a.id=p.animal_id
		WHERE p.org_id=$1 AND p.deleted_at IS NULL AND p.product='milk' AND a.deleted_at IS NULL
		  AND a.status IN ('active','pregnant') AND p.date BETWEEN org_today($1) - 8 AND org_today($1)
		GROUP BY 1,2,3,4 ORDER BY 1,3 LIMIT 100000`, org, milkKgPerL)
	if err != nil {
		return nil, err
	}
	type cow struct {
		tag  string
		days map[time.Time]map[string]float64
	}
	cows := map[uuid.UUID]*cow{}
	var order []uuid.UUID
	var today time.Time
	for rows.Next() {
		var id uuid.UUID
		var tag, session string
		var day time.Time
		var qty float64
		if err := rows.Scan(&id, &tag, &day, &session, &qty, &today); err != nil {
			rows.Close()
			return nil, err
		}
		c := cows[id]
		if c == nil {
			c = &cow{tag: tag, days: map[time.Time]map[string]float64{}}
			cows[id] = c
			order = append(order, id)
		}
		if c.days[day] == nil {
			c.days[day] = map[string]float64{}
		}
		c.days[day][session] = qty
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []found
	for _, id := range order {
		c := cows[id]
		var latest time.Time
		for d := range c.days {
			if d.After(latest) {
				latest = d
			}
		}
		if latest.Before(today.AddDate(0, 0, -1)) {
			continue
		}
		var dayQty float64
		for _, v := range c.days[latest] {
			dayQty += v
		}
		var before []float64
		for d, ss := range c.days {
			if !d.Before(latest) || d.Before(latest.AddDate(0, 0, -7)) {
				continue
			}
			var sum float64
			all := true
			for s := range c.days[latest] {
				v, ok := ss[s]
				all = all && ok
				sum += v
			}
			if all {
				before = append(before, sum)
			}
		}
		pct, drop := MilkDrop(dayQty, before, th.MilkDropPct)
		if !drop {
			continue
		}
		out = append(out, found{Rule: "milk_drop", Key: id.String(), Severity: "medium", Entity: "animals", EntityID: ptr(id),
			Module: "livestock", Title: fmt.Sprintf("%s: milk %.0f%% below her 7-day average", c.tag, -pct),
			Params: map[string]any{"date": latest.Format("2006-01-02"), "qty": round(dayQty), "average": round(mean(before)), "pct_change": pct}})
	}
	return out, nil
}

// noHeatRule: a female whose last birth was ≥ NoHeatDays ago (and within a year) with no heat, service or pregnancy
// check since, still open (status active).
func noHeatRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT a.id, a.tag, b.date, org_today($1) - b.date FROM animals a
		CROSS JOIN LATERAL (SELECT max(e.date) AS date FROM animal_events e
			WHERE e.org_id=a.org_id AND e.animal_id=a.id AND e.kind='birth' AND e.deleted_at IS NULL) b
		WHERE a.org_id=$1 AND a.deleted_at IS NULL AND a.sex='f' AND a.status='active' AND b.date IS NOT NULL
		  AND b.date <= org_today($1) - $2::int AND b.date > org_today($1) - 365
		  AND NOT EXISTS (SELECT 1 FROM animal_events e WHERE e.org_id=a.org_id AND e.animal_id=a.id AND e.deleted_at IS NULL
			AND e.kind IN ('heat','service','pregnancy_check') AND e.date > b.date)
		LIMIT 500`, []any{org, th.NoHeatDays}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var tag string
		var birth time.Time
		var days int
		if err := r.Scan(&id, &tag, &birth, &days); err != nil {
			return found{}, err
		}
		return found{Rule: "no_heat", Key: id.String(), Severity: "low", Entity: "animals", EntityID: &id, Module: "livestock",
			Title:  fmt.Sprintf("%s: no heat seen %d days after calving", tag, days),
			Params: map[string]any{"birth_on": birth.Format("2006-01-02"), "days": days}}, nil
	})
}

// birthDueRule: a pregnant or dry animal whose expected birth is within BirthDueDays (or up to 14 days late).
func birthDueRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT a.id, a.tag, a.expected_birth_on, a.expected_birth_on - org_today($1) FROM animals a
		WHERE a.org_id=$1 AND a.deleted_at IS NULL AND a.status IN ('pregnant','dry')
		  AND a.expected_birth_on BETWEEN org_today($1) - 14 AND org_today($1) + $2::int
		LIMIT 500`, []any{org, th.BirthDueDays}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var tag string
		var on time.Time
		var in int
		if err := r.Scan(&id, &tag, &on, &in); err != nil {
			return found{}, err
		}
		title := fmt.Sprintf("%s: birth expected in %d days", tag, in)
		switch {
		case in == 0:
			title = tag + ": birth expected today"
		case in == 1:
			title = tag + ": birth expected tomorrow"
		case in < 0:
			title = fmt.Sprintf("%s: birth %d days later than expected", tag, -in)
		}
		return found{Rule: "birth_due", Key: id.String(), Severity: "medium", Entity: "animals", EntityID: &id, Module: "livestock",
			Title: title, Params: map[string]any{"expected_on": on.Format("2006-01-02"), "days": in}}, nil
	})
}

// doseDueRule: the latest vaccination/deworming with a next dose within DoseDueDays (or up to 60 days overdue). Doses
// of animals kept one by one are summed per group (one alert for 25,000 hens, not 25,000).
func doseDueRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT coalesce(a.group_id, t.group_id), CASE WHEN coalesce(a.group_id, t.group_id) IS NULL THEN t.animal_id END,
			t.kind, t.item_id, min(t.next_due_on), min(t.next_due_on) - org_today($1), count(t.animal_id),
			coalesce(max(g.name), max(a.tag), ''), coalesce(max(i.name), '')
		FROM animal_events t LEFT JOIN animals a ON a.id=t.animal_id
		LEFT JOIN animal_groups g ON g.id=coalesce(a.group_id, t.group_id) LEFT JOIN items i ON i.id=t.item_id
		WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.kind IN ('vaccination','deworming') AND `+work.DueSQL+`
		  AND t.next_due_on BETWEEN org_today($1) - 60 AND org_today($1) + $2::int
		GROUP BY 1,2,3,4 LIMIT 500`, []any{org, th.DoseDueDays}, func(r pgx.Rows) (found, error) {
		var grp, ani, item *uuid.UUID
		var kind, name, itemName string
		var due time.Time
		var in, animals int
		if err := r.Scan(&grp, &ani, &kind, &item, &due, &in, &animals, &name, &itemName); err != nil {
			return found{}, err
		}
		f := found{Rule: "dose_due", Severity: "low", Module: "livestock",
			Params: map[string]any{"kind": kind, "due_on": due.Format("2006-01-02"), "days": in, "animals": animals}}
		subject := ""
		if grp != nil {
			f.Entity, f.EntityID, subject = "animal_groups", grp, grp.String()
		} else if ani != nil {
			f.Entity, f.EntityID, subject = "animals", ani, ani.String()
		}
		itemKey := ""
		if item != nil {
			itemKey = item.String()
		}
		f.Key = subject + ":" + kind + ":" + itemKey
		what := strings.ReplaceAll(kind, "_", " ")
		if itemName != "" {
			what = itemName
		}
		if animals > 1 {
			name = fmt.Sprintf("%s (%d animals)", name, animals)
		}
		switch {
		case in < 0:
			f.Severity, f.Title = "medium", fmt.Sprintf("%s: %s overdue by %d days", name, what, -in)
		case in == 0:
			f.Title = fmt.Sprintf("%s: %s due today", name, what)
		case in == 1:
			f.Title = fmt.Sprintf("%s: %s due tomorrow", name, what)
		default:
			f.Title = fmt.Sprintf("%s: %s due in %d days", name, what, in)
		}
		return f, nil
	})
}

// flockMortalityRule: deaths in one day (today or yesterday) above FlockMortalityPct of the flock at the start of that
// day (heads now + deaths since). Flocks and batches only; counts from group death events (measures.count) and deaths of
// birds kept one by one.
func flockMortalityRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `WITH d AS (
			SELECT coalesce(e.group_id, a.group_id) AS gid, e.date,
				sum(CASE WHEN e.animal_id IS NULL THEN coalesce((e.measures->>'count')::numeric, 1) ELSE 1 END)::float8 AS n
			FROM animal_events e LEFT JOIN animals a ON a.id=e.animal_id
			WHERE e.org_id=$1 AND e.deleted_at IS NULL AND e.kind='death' AND e.date >= org_today($1) - 1
			GROUP BY 1,2)
		SELECT g.id, g.name, d.date, d.n,
			(coalesce(g.head_count, 0) + (SELECT count(*) FROM animals x WHERE x.group_id=g.id AND x.deleted_at IS NULL
				AND x.status NOT IN ('sold','dead','culled','missing')))::float8
			+ (SELECT coalesce(sum(d2.n), 0) FROM d d2 WHERE d2.gid=g.id AND d2.date >= d.date)
		FROM d JOIN animal_groups g ON g.id=d.gid
		WHERE g.org_id=$1 AND g.deleted_at IS NULL AND g.kind IN ('flock','batch') AND g.closed_on IS NULL
		ORDER BY d.date DESC LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var name string
		var day time.Time
		var deaths, start float64
		if err := r.Scan(&id, &name, &day, &deaths, &start); err != nil {
			return found{}, err
		}
		pct, ok := MortalityPct(deaths, start)
		if !ok || pct <= th.FlockMortalityPct {
			return found{}, nil
		}
		return found{Rule: "flock_mortality", Key: id.String(), Severity: "high", Entity: "animal_groups", EntityID: &id, Module: "livestock",
			Title:  fmt.Sprintf("%s: %s died on %s (%s%%)", name, num(deaths), day.Format("2 Jan"), num(pct)),
			Params: map[string]any{"date": day.Format("2006-01-02"), "deaths": deaths, "heads": start, "pct": pct}}, nil
	})
}

// withheldSaleRule: a milk, egg or animal lot flagged phi_ok=false (a treatment recorded after it was sold put it inside
// a withdrawal period) that is still in store, on a pending sale, or on a sale of the last 14 days: tell the buyer.
func withheldSaleRule(ctx context.Context, q db.Querier, org uuid.UUID, _ Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT l.id, l.code, l.product, l.qty_left::float8, l.unit,
			(SELECT p.name FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id JOIN parties p ON p.id=s.party_id
				WHERE sl.lot_id=l.id AND s.status NOT IN ('cancelled','rejected') ORDER BY s.date DESC LIMIT 1)
		FROM lots l WHERE l.org_id=$1 AND l.product IN ('milk','eggs','animals') AND NOT l.phi_ok
		  AND (l.qty_left > 0 OR EXISTS (SELECT 1 FROM sale_lines sl JOIN sales s ON s.id=sl.sale_id WHERE sl.lot_id=l.id
			AND (s.status='pending' OR (s.status NOT IN ('cancelled','rejected') AND s.date >= org_today($1) - 14))))
		LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var code, product, unit string
		var left float64
		var buyer *string
		if err := r.Scan(&id, &code, &product, &left, &unit, &buyer); err != nil {
			return found{}, err
		}
		f := found{Rule: "withheld_sale", Key: id.String(), Severity: "high", Entity: "lots", EntityID: &id, Module: "livestock",
			Title:  fmt.Sprintf("Lot %s: %s from a withdrawal period, do not sell", code, product),
			Params: map[string]any{"product": product, "qty_left": left, "unit": unit}}
		if buyer != nil {
			f.Title = fmt.Sprintf("Lot %s: %s sold to %s inside a withdrawal period, tell the buyer", code, product, *buyer)
			f.Params["buyer"] = *buyer
		}
		return f, nil
	})
}

// thiRule: a barn climate device whose latest temperature and humidity (both within 3 hours) give a THI over THIMax.
func thiRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT d.id, d.name, t.last_value::float8, h.last_value::float8, greatest(t.last_ts, h.last_ts)
		FROM devices d
		JOIN meters t ON t.device_id=d.id AND t.kind='barn_temp' AND t.deleted_at IS NULL AND t.last_ts > now() - interval '3 hours'
		JOIN meters h ON h.device_id=d.id AND h.kind='barn_humidity' AND h.deleted_at IS NULL AND h.last_ts > now() - interval '3 hours'
		WHERE d.org_id=$1 AND d.deleted_at IS NULL AND d.status='active' LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var name string
		var temp, rh float64
		var at time.Time
		if err := r.Scan(&id, &name, &temp, &rh, &at); err != nil {
			return found{}, err
		}
		thi := THI(temp, rh)
		sev := THISeverity(thi, th.THIMax)
		if sev == "" {
			return found{}, nil
		}
		return found{Rule: "barn_thi", Key: id.String(), Severity: sev, Entity: "devices", EntityID: &id, Module: "livestock",
			Title:  fmt.Sprintf("%s: heat stress, THI %.0f (%s °C, %s %%)", name, thi, num(temp), num(rh)),
			Params: map[string]any{"thi": thi, "temp": temp, "humidity": rh, "at": at, "limit": th.THIMax}}, nil
	})
}

// collarRule: per activity/rumination meter heard from in the last 2 hours, the mean of those readings against the
// mean of the earlier readings of the last 7 days. Activity up ≥ ActivitySpikePct → heat; activity or rumination down
// ≥ ActivityDropPct → illness. One alert per animal (or meter when the collar is not on an animal) and rule.
func collarRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	rows, err := q.Query(ctx, `SELECT mt.id, mt.kind, mt.name, mt.target_type, mt.target_id, coalesce(a.tag, g.name, mt.name),
			coalesce(array_agg(r.value::float8 ORDER BY r.ts) FILTER (WHERE r.ts >= now() - $2::interval), '{}'),
			coalesce(array_agg(r.value::float8 ORDER BY r.ts) FILTER (WHERE r.ts < now() - $2::interval), '{}')
		FROM meters mt
		JOIN readings r ON r.org_id=mt.org_id AND r.meter_id=mt.id AND r.deleted_at IS NULL AND r.ts > now() - interval '7 days'
		LEFT JOIN animals a ON mt.target_type='animal' AND a.id=mt.target_id
		LEFT JOIN animal_groups g ON mt.target_type='animal_group' AND g.id=mt.target_id
		WHERE mt.org_id=$1 AND mt.deleted_at IS NULL AND mt.kind IN ('activity','rumination') AND mt.last_ts >= now() - $2::interval
		  AND (mt.device_id IS NULL OR EXISTS (SELECT 1 FROM devices d WHERE d.id=mt.device_id AND d.deleted_at IS NULL AND d.status='active'))
		  AND (a.id IS NULL OR (a.deleted_at IS NULL AND a.status NOT IN ('sold','dead','culled')))
		GROUP BY mt.id, mt.kind, mt.name, mt.target_type, mt.target_id, a.tag, g.name LIMIT 2000`, org, collarRecent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]found{}
	for rows.Next() {
		var id uuid.UUID
		var kind, meter, subject string
		var ttype *string
		var tid *uuid.UUID
		var recent, base []float64
		if err := rows.Scan(&id, &kind, &meter, &ttype, &tid, &subject, &recent, &base); err != nil {
			return nil, err
		}
		state, pct := ActivityChange(recent, base, collarMinBase, th.ActivitySpikePct, th.ActivityDropPct)
		if state == "" || (state == "heat" && kind != "activity") {
			continue
		}
		f := found{Module: "livestock", Entity: "meters", EntityID: ptr(id), Key: id.String(),
			Params: map[string]any{"kind": kind, "pct_change": pct, "recent": round(mean(recent)), "baseline": round(mean(base)), "meter_id": id}}
		if ttype != nil && tid != nil && (*ttype == "animal" || *ttype == "animal_group") {
			f.Entity, f.EntityID, f.Key = map[string]string{"animal": "animals", "animal_group": "animal_groups"}[*ttype], tid, tid.String()
		}
		what := "activity"
		if kind == "rumination" {
			what = "rumination"
		}
		if state == "heat" {
			f.Rule, f.Severity, f.Title = "collar_heat", "medium", fmt.Sprintf("%s: activity up %.0f%%, check for heat", subject, pct)
		} else {
			f.Rule, f.Severity, f.Title = "collar_illness", "high", fmt.Sprintf("%s: %s down %.0f%%, check her health", subject, what, -pct)
		}
		k := f.Rule + ":" + f.Key
		if prev, ok := seen[k]; !ok || absPct(f) > absPct(prev) {
			seen[k] = f
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]found, 0, len(keys))
	for _, k := range keys {
		out = append(out, seen[k])
	}
	return out, nil
}

func absPct(f found) float64 {
	p, _ := f.Params["pct_change"].(float64)
	if p < 0 {
		return -p
	}
	return p
}
