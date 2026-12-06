package insights

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
)

// Alert rules (RULES §6). Each rule returns the subjects that currently match; RunAlerts opens new alerts,
// refreshes live ones and resolves those whose condition cleared. Muted alerts stay muted while the
// condition holds. In-app only for now (FCM push: open TODO).

type found struct {
	Rule, Key, Severity, Entity, Title, Module string
	EntityID                                   *uuid.UUID
	Params                                     map[string]any
}

type rule func(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error)

var rules = []rule{stockRules, budgetRule, overdueRule, receivableRule, yieldDropRule, expiryRule}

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
	th, err := thresholds(ctx, q, org)
	if err != nil {
		return err
	}
	var live []string
	for _, r := range rules {
		fs, err := r(ctx, q, org, th)
		if err != nil {
			return err
		}
		for _, f := range fs {
			p, err := json.Marshal(f.Params)
			if err != nil {
				return err
			}
			if _, err := q.Exec(ctx, `INSERT INTO alerts(org_id, rule, dedupe_key, severity, entity, entity_id, title, params, module)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
				ON CONFLICT (org_id, rule, dedupe_key) WHERE status <> 'resolved' DO UPDATE
				SET severity=EXCLUDED.severity, title=EXCLUDED.title, params=EXCLUDED.params
				WHERE (alerts.severity, alerts.title, alerts.params) IS DISTINCT FROM (EXCLUDED.severity, EXCLUDED.title, EXCLUDED.params)`,
				org, f.Rule, f.Key, f.Severity, f.Entity, f.EntityID, trim(f.Title, 200), p, f.Module); err != nil {
				return err
			}
			live = append(live, f.Rule+":"+f.Key)
		}
	}
	_, err = q.Exec(ctx, `UPDATE alerts SET status='resolved', resolved_at=now(), version=version+1
		WHERE org_id=$1 AND status <> 'resolved' AND NOT ((rule || ':' || dedupe_key) = ANY($2))`, org, live)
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

// expiryRule: a vault document or a certification expires within ExpiryDays (or has expired) in the org's days.
func expiryRule(ctx context.Context, q db.Querier, org uuid.UUID, th Thresholds) ([]found, error) {
	return collect(ctx, q, `SELECT 'documents', d.id, d.title, d.expires_on FROM documents d
		  JOIN orgs o ON o.id=d.org_id JOIN countries co ON co.code=o.country_code
		  WHERE d.org_id=$1 AND d.deleted_at IS NULL AND d.expires_on <= (now() AT TIME ZONE co.timezone)::date + $2::int
		UNION ALL
		SELECT 'certifications', c.id, coalesce(lv.labels->>'en', 'Certification') || CASE WHEN c.number <> '' THEN ' ' || c.number ELSE '' END,
		  c.valid_to FROM certifications c JOIN lookup_values lv ON lv.id=c.type
		  JOIN orgs o ON o.id=c.org_id JOIN countries co ON co.code=o.country_code
		  WHERE c.org_id=$1 AND c.deleted_at IS NULL AND c.valid_to <= (now() AT TIME ZONE co.timezone)::date + $2::int
		LIMIT 500`, []any{org, th.ExpiryDays}, func(r pgx.Rows) (found, error) {
		var table, title string
		var id uuid.UUID
		var on time.Time
		if err := r.Scan(&table, &id, &title, &on); err != nil {
			return found{}, err
		}
		module := map[string]string{"documents": "documents", "certifications": "compliance"}[table]
		return found{Rule: "expiring", Key: id.String(), Severity: "medium", Entity: table, EntityID: &id, Module: module,
			Title: trim(title, 160) + ": expires " + on.Format("2006-01-02"), Params: map[string]any{"expires_on": on.Format("2006-01-02")}}, nil
	})
}
