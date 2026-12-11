package insights

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/meterkind"
	"app/internal/platform/push"
)

// Alert rules (RULES §6). Each rule returns the subjects that currently match; RunAlerts opens new alerts,
// refreshes live ones and resolves those whose condition cleared. Muted alerts stay muted while the
// condition holds. A newly opened medium/high alert is pushed once (push.Alert).

type found struct {
	Rule, Key, Severity, Entity, Title, Module string
	EntityID                                   *uuid.UUID
	Params                                     map[string]any
}

type rule func(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error)

var rules = []rule{stockRules, budgetRule, overdueRule, receivableRule, yieldDropRule, expiryRule, sensorRules,
	plantYieldRule, inputOveruseRule, chemRules, attendanceRule, workerBalanceRule, solarRule, repeatDiseaseRule, peerYieldRule,
	livestockRules, livestockSensorRules, ledgerRule, loanFinanceRule, visitorRule}

// sensorRuleNames are the rules sensorRules can return (RunSensorAlerts resolves only these).
var sensorRuleNames = append([]string{"reading_out_of_range", "sensor_silent", "sensor_battery"}, livestockSensorRuleNames...)

// thresholds merges the org's overrides onto the defaults.
func thresholds(ctx context.Context, q db.Querier, org uuid.UUID) (Thresholds, error) {
	th := DefaultThresholds()
	var raw []byte
	if err := q.QueryRow(ctx, `SELECT alert_thresholds FROM orgs WHERE id=$1`, org).Scan(&raw); err != nil {
		return th, err
	}
	_ = json.Unmarshal(raw, &th) // invalid overrides keep the defaults
	return th, nil
}

// RunAlerts evaluates every rule for one org.
func RunAlerts(ctx context.Context, q db.Querier, org uuid.UUID) error {
	return run(ctx, q, org, rules, nil)
}

// RunSensorAlerts evaluates only the sensor rules (ingest enqueues it when a value is outside a meter's
// bounds, a silent device speaks again or a livestock meter reports), so the alert opens or resolves within seconds, not overnight.
func RunSensorAlerts(ctx context.Context, q db.Querier, org uuid.UUID) error {
	return run(ctx, q, org, []rule{sensorRules, livestockSensorRules}, sensorRuleNames)
}

// run upserts what the rules find and resolves live alerts that no longer match; only (onlyRules) when given.
func run(ctx context.Context, q db.Querier, org uuid.UUID, rs []rule, onlyRules []string) error {
	th, err := thresholds(ctx, q, org)
	if err != nil {
		return err
	}
	live := []string{}
	for _, r := range rs {
		fs, err := r(ctx, q, org, th)
		if err != nil {
			return err
		}
		for _, f := range fs {
			p, err := json.Marshal(f.Params)
			if err != nil {
				return err
			}
			var id uuid.UUID
			var inserted bool
			err = q.QueryRow(ctx, `INSERT INTO alerts(org_id, rule, dedupe_key, severity, entity, entity_id, title, params, module)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT (org_id, rule, dedupe_key) WHERE status <> 'resolved' DO UPDATE
				SET severity=EXCLUDED.severity, title=EXCLUDED.title, params=EXCLUDED.params
				WHERE (alerts.severity, alerts.title, alerts.params) IS DISTINCT FROM (EXCLUDED.severity, EXCLUDED.title, EXCLUDED.params)
				RETURNING id, xmax = 0`,
				org, f.Rule, f.Key, f.Severity, f.Entity, f.EntityID, trim(f.Title, 200), p, f.Module).Scan(&id, &inserted)
			switch {
			case errors.Is(err, pgx.ErrNoRows): // unchanged
			case err != nil:
				return err
			case inserted:
				if err := push.Alert(ctx, q, org, id); err != nil {
					return err
				}
			}
			live = append(live, f.Rule+":"+f.Key)
		}
	}
	_, err = q.Exec(ctx, `UPDATE alerts SET status='resolved', resolved_at=now(), version=version+1
		WHERE org_id=$1 AND status <> 'resolved' AND NOT ((rule || ':' || dedupe_key) = ANY($2))
		  AND ($3::text[] IS NULL OR rule = ANY($3)) AND rule <> ALL($4)`, org, live, onlyRules, push.EventRules)
	return err
}

func trim(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func collect(ctx context.Context, q db.Querier, sql string, args []any, fn func(pgx.Rows) (found, error)) ([]found, error) {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []found
	for rows.Next() {
		f, err := fn(rows)
		if err != nil {
			return nil, err
		}
		if f.Rule != "" {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

func stockRules(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT i.id, i.name, i.unit, coalesce(s.balance,0), i.min_stock, s.next_expiry,
			s.next_expiry IS NOT NULL AND s.next_expiry <= (now() AT TIME ZONE co.timezone)::date + $2::int
		FROM items i JOIN orgs o ON o.id=i.org_id JOIN countries co ON co.code=o.country_code
		LEFT JOIN item_stock s ON s.item_id=i.id
		WHERE i.org_id=$1 AND i.deleted_at IS NULL`, []any{org, th.ExpiryDays}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var name, unit string
		var bal float64
		var min *float64
		var exp *time.Time
		var expiring bool
		if err := r.Scan(&id, &name, &unit, &bal, &min, &exp, &expiring); err != nil {
			return found{}, err
		}
		_ = unit
		base := found{Entity: "items", EntityID: &id, Key: id.String(), Module: "stock"}
		switch {
		case bal < 0:
			base.Rule, base.Severity, base.Title = "stock_negative", "high", name+": stock below zero"
			base.Params = map[string]any{"balance": bal, "unit": unit}
		case min != nil && bal < *min:
			base.Rule, base.Severity, base.Title = "stock_low", "medium", name+": below minimum stock"
			base.Params = map[string]any{"balance": bal, "min_stock": *min, "unit": unit}
		case expiring && bal > 0:
			base.Rule, base.Severity, base.Title = "stock_expiry", "medium", name+": expires "+exp.Format("2006-01-02")
			base.Params = map[string]any{"expiry_on": exp.Format("2006-01-02"), "balance": bal, "unit": unit}
		}
		return base, nil
	})
}

func budgetRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT t.id, t.name, t.amount, (SELECT coalesce(sum(e.amount),0) FROM expenses e
			WHERE e.org_id=t.org_id AND e.deleted_at IS NULL AND e.status='posted' AND e.date BETWEEN t.period_from AND t.period_to
			  AND (t.category IS NULL OR e.category=t.category)
			  AND (t.target_type IS NULL OR (t.target_type='farm' AND e.farm_id=t.target_id)
			       OR (e.target_type=t.target_type AND e.target_id=t.target_id)))
		FROM budgets t JOIN orgs o ON o.id=t.org_id JOIN countries co ON co.code=o.country_code
		WHERE t.org_id=$1 AND t.deleted_at IS NULL AND (now() AT TIME ZONE co.timezone)::date BETWEEN t.period_from AND t.period_to`,
		[]any{org}, func(r pgx.Rows) (found, error) {
			var id uuid.UUID
			var name string
			var amount, spent float64
			if err := r.Scan(&id, &name, &amount, &spent); err != nil {
				return found{}, err
			}
			if name == "" {
				name = "Budget"
			}
			f := found{Rule: "budget", Key: id.String(), Entity: "budgets", EntityID: &id, Module: "budgets",
				Params: map[string]any{"amount": amount, "spent": spent}}
			switch BudgetLevel(spent, amount, th.BudgetWarnPct) {
			case "over":
				f.Severity, f.Title = "high", name+": over budget"
			case "warn":
				f.Severity, f.Title = "medium", fmt.Sprintf("%s: %.0f%% of budget used", name, spent/amount*100)
			default:
				return found{}, nil
			}
			return f, nil
		})
}

func overdueRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT id, title, due_at FROM activities
		WHERE org_id=$1 AND deleted_at IS NULL AND status IN ('todo','in_progress','blocked') AND due_at < now() - make_interval(days => $2)
		ORDER BY due_at LIMIT 500`, []any{org, th.OverdueTaskDay}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var title string
		var due time.Time
		if err := r.Scan(&id, &title, &due); err != nil {
			return found{}, err
		}
		if title == "" {
			title = "Task"
		}
		return found{Rule: "task_overdue", Key: id.String(), Severity: "low", Entity: "activities", EntityID: &id, Module: "activities",
			Title: title + ": overdue", Params: map[string]any{"due_at": due}}, nil
	})
}

func receivableRule(ctx context.Context, q db.Querier, org uuid.UUID, _ Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT s.id, p.name, s.total - s.paid, s.date + p.credit_days
		FROM sales s JOIN parties p ON p.id=s.party_id JOIN orgs o ON o.id=s.org_id JOIN countries co ON co.code=o.country_code
		WHERE s.org_id=$1 AND s.deleted_at IS NULL AND s.status='confirmed' AND s.total > s.paid AND p.credit_days IS NOT NULL
		  AND s.date + p.credit_days < (now() AT TIME ZONE co.timezone)::date`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var party string
		var due float64
		var dueOn time.Time
		if err := r.Scan(&id, &party, &due, &dueOn); err != nil {
			return found{}, err
		}
		return found{Rule: "receivable_overdue", Key: id.String(), Severity: "medium", Entity: "sales", EntityID: &id, Module: "sales",
			Title: party + ": payment overdue", Params: map[string]any{"outstanding": due, "due_on": dueOn.Format("2006-01-02")}}, nil
	})
}

// yieldDropRule: a closed batch's yield per acre ≥ YieldDropPct below the latest earlier closed batch of the same
// crop on the same farm (needs both facts).
func yieldDropRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT b.id, b.name, cur.value, prev.value, prev.name FROM crop_batches b
		JOIN metric_facts cur ON cur.org_id=b.org_id AND cur.level='batch' AND cur.entity_id=b.id AND cur.key='yield_per_acre' AND cur.period_key=b.year::text
		CROSS JOIN LATERAL (SELECT f.value, pb.name FROM crop_batches pb
			JOIN metric_facts f ON f.org_id=pb.org_id AND f.level='batch' AND f.entity_id=pb.id AND f.key='yield_per_acre' AND f.period_key=pb.year::text
			WHERE pb.org_id=b.org_id AND pb.farm_id=b.farm_id AND pb.crop_id=b.crop_id AND pb.year < b.year AND pb.status='closed'
			  AND pb.deleted_at IS NULL AND f.value IS NOT NULL ORDER BY pb.year DESC LIMIT 1) prev
		WHERE b.org_id=$1 AND b.status='closed' AND b.deleted_at IS NULL AND cur.value IS NOT NULL
		  AND b.year >= extract(year FROM now())::int - 1`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var name, prevName string
		var cur, prev float64
		if err := r.Scan(&id, &name, &cur, &prev, &prevName); err != nil {
			return found{}, err
		}
		pct, drop := YieldDrop(cur, prev, th.YieldDropPct)
		if !drop {
			return found{}, nil
		}
		return found{Rule: "yield_drop", Key: id.String(), Severity: "medium", Entity: "crop_batches", EntityID: &id, Module: "crops",
			Title:  strings.TrimSpace(name + ": yield per acre down " + fmt.Sprintf("%.0f%%", -pct)),
			Params: map[string]any{"yield_per_acre": cur, "previous": prev, "previous_batch": prevName, "pct_change": pct}}, nil
	})
}

// expiryRule: a vault document, certification, asset warranty or insurance expires within ExpiryDays (or has
// expired), or a soil/water test is due again (the latest test of each place), in the org's days.
func expiryRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `WITH z AS (SELECT (now() AT TIME ZONE co.timezone)::date + $2::int AS lim FROM orgs o JOIN countries co ON co.code=o.country_code WHERE o.id=$1)
		SELECT 'documents', d.id, d.id::text, d.title, 'expires', d.expires_on FROM documents d, z
		  WHERE d.org_id=$1 AND d.deleted_at IS NULL AND d.expires_on <= z.lim
		UNION ALL
		SELECT 'certifications', c.id, c.id::text, coalesce(lv.labels->>'en', 'Certification') || CASE WHEN c.number <> '' THEN ' ' || c.number ELSE '' END,
		  'expires', c.valid_to FROM certifications c JOIN lookup_values lv ON lv.id=c.type, z
		  WHERE c.org_id=$1 AND c.deleted_at IS NULL AND c.valid_to <= z.lim
		UNION ALL
		SELECT 'assets', a.id, a.id::text || ':warranty', a.name, 'warranty ends', a.warranty_until FROM assets a, z
		  WHERE a.org_id=$1 AND a.deleted_at IS NULL AND a.status NOT IN ('sold','scrapped') AND a.warranty_until <= z.lim
		    AND a.warranty_until >= z.lim - 2 * $2::int
		UNION ALL
		SELECT 'assets', a.id, a.id::text || ':insurance', a.name, 'insurance ends', a.insurance_until FROM assets a, z
		  WHERE a.org_id=$1 AND a.deleted_at IS NULL AND a.status NOT IN ('sold','scrapped') AND a.insurance_until <= z.lim
		UNION ALL
		SELECT 'lab_tests', t.id, t.id::text, initcap(t.kind) || ' test', 'due again', t.next_due FROM lab_tests t, z
		  WHERE t.org_id=$1 AND t.deleted_at IS NULL AND t.next_due <= z.lim
		    AND NOT EXISTS (SELECT 1 FROM lab_tests n WHERE n.org_id=t.org_id AND n.kind=t.kind AND n.target_id=t.target_id
		      AND n.deleted_at IS NULL AND (n.date, n.id) > (t.date, t.id))
		LIMIT 500`, []any{org, th.ExpiryDays}, func(r pgx.Rows) (found, error) {
		var table, key, title, what string
		var id uuid.UUID
		var on time.Time
		if err := r.Scan(&table, &id, &key, &title, &what, &on); err != nil {
			return found{}, err
		}
		module := map[string]string{"documents": "documents", "certifications": "compliance", "assets": "assets", "lab_tests": "tests"}[table]
		rule := "expiring"
		if table == "lab_tests" {
			rule = "test_due"
		}
		return found{Rule: rule, Key: key, Severity: "medium", Entity: table, EntityID: &id, Module: module,
			Title: expiryTitle(title, what, on), Params: map[string]any{"expires_on": on.Format("2006-01-02"), "what": what}}, nil
	})
}

// sensorRules (RULES §6): a meter's latest reading outside its alert bounds (manual or sensor, last 7 days);
// an active device silent for SilentHours (never-seen devices too, once SilentHours after they were added);
// device battery below BatteryLowPct.
func sensorRules(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	out, err := collect(ctx, q, `SELECT mt.id, mt.name, mt.kind, mt.unit, mt.last_value, mt.alert_min, mt.alert_max, mt.last_ts
		FROM meters mt WHERE mt.org_id=$1 AND mt.deleted_at IS NULL AND mt.last_value IS NOT NULL AND mt.last_ts > now() - interval '7 days'
		  AND (mt.last_value < mt.alert_min OR mt.last_value > mt.alert_max)
		  AND (mt.device_id IS NULL OR EXISTS (SELECT 1 FROM devices d WHERE d.id=mt.device_id AND d.deleted_at IS NULL AND d.status='active'))
		LIMIT 500`, []any{org}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var name, kind, unit string
		var v float64
		var lo, hi *float64
		var ts time.Time
		if err := r.Scan(&id, &name, &kind, &unit, &v, &lo, &hi, &ts); err != nil {
			return found{}, err
		}
		f := found{Rule: "reading_out_of_range", Key: id.String(), Severity: "medium", Entity: "meters", EntityID: &id,
			Module: meterkind.Module(kind), Params: map[string]any{"value": v, "unit": unit, "at": ts, "alert_min": lo, "alert_max": hi}}
		if kind == "cold_store" || kind == "smoke" {
			f.Severity = "high"
		}
		if lo != nil && v < *lo {
			f.Title = fmt.Sprintf("%s: %s %s, below %s", name, num(v), unit, num(*lo))
		} else {
			f.Title = fmt.Sprintf("%s: %s %s, above %s", name, num(v), unit, num(*hi))
		}
		return f, nil
	})
	if err != nil {
		return nil, err
	}
	dev, err := collect(ctx, q, `SELECT d.id, d.name, d.last_seen, d.battery,
			coalesce(d.last_seen, d.created_at) < now() - make_interval(hours => $2), d.battery < $3
		FROM devices d WHERE d.org_id=$1 AND d.deleted_at IS NULL AND d.status='active'
		  AND (coalesce(d.last_seen, d.created_at) < now() - make_interval(hours => $2) OR d.battery < $3)
		LIMIT 500`, []any{org, th.SilentHours, th.BatteryLowPct}, func(r pgx.Rows) (found, error) {
		var id uuid.UUID
		var name string
		var seen *time.Time
		var bat *float64
		var silent, low bool
		if err := r.Scan(&id, &name, &seen, &bat, &silent, &low); err != nil {
			return found{}, err
		}
		f := found{Key: id.String(), Entity: "devices", EntityID: &id, Module: "sensors"}
		if silent { // a silent device's battery level is stale; silence is the alert
			f.Rule, f.Severity, f.Title = "sensor_silent", "medium", name+": no data"
			f.Params = map[string]any{"last_seen": seen, "hours": th.SilentHours}
		} else {
			f.Rule, f.Severity, f.Title = "sensor_battery", "low", fmt.Sprintf("%s: battery %s%%", name, num(*bat))
			f.Params = map[string]any{"battery": *bat}
		}
		_ = low
		return f, nil
	})
	return append(out, dev...), err
}

// num prints a reading without float noise (23.4, 8, 0.25).
func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
