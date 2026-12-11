package insights

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"app/internal/platform/db"
	"app/internal/platform/httpx"
	"app/internal/platform/perm"
)

// Solar economics (M13-B6, RULES §17 Energy) for a solar asset: per month, self-used kWh = generated (solar meters
// on the asset) − exported (grid_export meters on the asset); savings = self-used × effective tariff (energy charge
// / units billed over the farm's electricity bills of the last 12 months) + exported × export rate (export credit /
// export kWh of those bills) − O&M (repair costs of the asset's breakdowns). Net cost = asset cost − subsidies
// (finance_records kind subsidy on the asset, not rejected/expired/applied); payback = net cost / average monthly
// savings; ROI % = (average monthly savings × 12 × useful life − net cost) / net cost. Missing inputs give reasons,
// never zeros.

type SolarMonth struct {
	Month     string   `json:"month"`
	Generated float64  `json:"generated_kwh"`
	Exported  float64  `json:"exported_kwh"`
	SelfUsed  float64  `json:"self_used_kwh"`
	OM        float64  `json:"om"`
	Savings   *float64 `json:"savings"`
}

type SolarIn struct {
	Cost, Subsidy, LifeYears *float64
	Tariff, ExportRate       *float64
	HasExportMeter           bool
	Months                   []SolarMonth // Generated, Exported, OM filled
}

type SolarOut struct {
	Months         []SolarMonth `json:"months"`
	LifetimeKWh    float64      `json:"lifetime_kwh"`
	ProjectedKWh   *float64     `json:"projected_lifetime_kwh"`
	Tariff         *float64     `json:"tariff"`
	ExportRate     *float64     `json:"export_rate"`
	Cost           *float64     `json:"cost"`
	Subsidy        float64      `json:"subsidy"`
	NetCost        *float64     `json:"net_cost"`
	SavingsToDate  *float64     `json:"savings_to_date"`
	MonthlySavings *float64     `json:"monthly_savings"`
	PaybackMonths  *float64     `json:"payback_months"`
	ROIPct         *float64     `json:"roi_pct"`
	Missing        []string     `json:"missing"`
}

func p2(x float64) *float64 { r := math.Round(x*100) / 100; return &r }

// SolarROI is the pure formula (unit-tested in formulas_test.go).
func SolarROI(in SolarIn) SolarOut {
	out := SolarOut{Tariff: in.Tariff, ExportRate: in.ExportRate, Cost: in.Cost, Missing: []string{}}
	if in.Subsidy != nil {
		out.Subsidy = *in.Subsidy
	}
	if len(in.Months) == 0 {
		out.Missing = append(out.Missing, "solar_readings")
	}
	if in.Tariff == nil {
		out.Missing = append(out.Missing, "tariff")
	}
	if !in.HasExportMeter {
		out.Missing = append(out.Missing, "export_meter") // counted as all self-used
	}
	exported := 0.0
	for _, m := range in.Months {
		exported += m.Exported
	}
	if exported > 0 && in.ExportRate == nil {
		out.Missing = append(out.Missing, "export_rate")
	}
	if in.Cost == nil {
		out.Missing = append(out.Missing, "asset_cost")
	}
	if in.LifeYears == nil {
		out.Missing = append(out.Missing, "useful_life")
	}
	total, gen := 0.0, 0.0
	for _, m := range in.Months {
		m.SelfUsed = math.Max(m.Generated-m.Exported, 0)
		gen += m.Generated
		if in.Tariff != nil && (m.Exported == 0 || in.ExportRate != nil) {
			s := m.SelfUsed * *in.Tariff - m.OM
			if in.ExportRate != nil {
				s += m.Exported * *in.ExportRate
			}
			m.Savings = p2(s)
			total += s
		}
		out.Months = append(out.Months, m)
	}
	out.LifetimeKWh = math.Round(gen*100) / 100
	n := float64(len(in.Months))
	if n > 0 && in.LifeYears != nil {
		out.ProjectedKWh = p2(gen / n * 12 * *in.LifeYears)
	}
	if in.Cost != nil {
		out.NetCost = p2(math.Max(*in.Cost-out.Subsidy, 0))
	}
	if n == 0 || in.Tariff == nil || (exported > 0 && in.ExportRate == nil) {
		return out
	}
	out.SavingsToDate = p2(total)
	avg := total / n
	out.MonthlySavings = p2(avg)
	if out.NetCost != nil && avg > 0 {
		out.PaybackMonths = p2(*out.NetCost / avg)
		if in.LifeYears != nil && *out.NetCost > 0 {
			out.ROIPct = p2((avg*12**in.LifeYears - *out.NetCost) / *out.NetCost * 100)
		}
	}
	return out
}

// LoadSolar reads the inputs for one asset of the org; ok=false when it has no solar meter.
func LoadSolar(ctx context.Context, q db.Querier, org, asset uuid.UUID) (SolarIn, bool, error) {
	var in SolarIn
	var farm uuid.UUID
	var nSolar int
	err := q.QueryRow(ctx, `SELECT a.farm_id, a.cost::float8, a.useful_life_y::float8,
			(SELECT sum(amount)::float8 FROM finance_records f WHERE f.org_id=$1 AND f.asset_id=a.id AND f.kind='subsidy'
			   AND f.deleted_at IS NULL AND f.status IN ('active','claimed','received','closed')),
			(SELECT count(*) FROM meters m WHERE m.org_id=$1 AND m.target_type='asset' AND m.target_id=a.id AND m.kind='solar' AND m.deleted_at IS NULL),
			EXISTS (SELECT 1 FROM meters m WHERE m.org_id=$1 AND m.target_type='asset' AND m.target_id=a.id AND m.kind='grid_export' AND m.deleted_at IS NULL)
		FROM assets a WHERE a.id=$2 AND a.org_id=$1 AND a.deleted_at IS NULL`, org, asset).
		Scan(&farm, &in.Cost, &in.LifeYears, &in.Subsidy, &nSolar, &in.HasExportMeter)
	if errors.Is(err, pgx.ErrNoRows) {
		return in, false, httpx.ErrNotFound
	}
	if err != nil || nSolar == 0 {
		return in, false, err
	}
	if err := q.QueryRow(ctx, `SELECT (sum(energy) FILTER (WHERE units_billed > 0 AND energy > 0) / nullif(sum(units_billed) FILTER (WHERE units_billed > 0 AND energy > 0), 0))::float8,
			(sum(export_credit) FILTER (WHERE export_kwh > 0) / nullif(sum(export_kwh) FILTER (WHERE export_kwh > 0 AND export_credit > 0), 0))::float8
		FROM utility_bills WHERE org_id=$1 AND farm_id=$2 AND deleted_at IS NULL AND period_to > org_today($1) - 365`, org, farm).
		Scan(&in.Tariff, &in.ExportRate); err != nil {
		return in, false, err
	}
	rows, err := q.Query(ctx, `WITH ms AS (SELECT id, kind FROM meters WHERE org_id=$1 AND target_type='asset' AND target_id=$2
			AND kind IN ('solar','grid_export') AND deleted_at IS NULL),
		first AS (SELECT date_trunc('month', min(r.ts AT TIME ZONE 'UTC'))::date AS d FROM readings r JOIN ms ON ms.id=r.meter_id AND ms.kind='solar'
			WHERE r.org_id=$1 AND r.deleted_at IS NULL),
		mon AS (SELECT g::date AS m FROM first, generate_series(first.d, date_trunc('month', org_today($1)), interval '1 month') g WHERE first.d IS NOT NULL)
		SELECT to_char(mon.m, 'YYYY-MM'),
			coalesce((SELECT sum(meter_use(ms.id, mon.m, (mon.m + interval '1 month - 1 day')::date)) FROM ms WHERE kind='solar'), 0)::float8,
			coalesce((SELECT sum(meter_use(ms.id, mon.m, (mon.m + interval '1 month - 1 day')::date)) FROM ms WHERE kind='grid_export'), 0)::float8,
			coalesce((SELECT sum(repair_cost) FROM breakdowns b WHERE b.org_id=$1 AND b.asset_id=$2 AND b.deleted_at IS NULL
				AND date_trunc('month', coalesce(b.fixed_on, b.date))::date = mon.m), 0)::float8
		FROM mon ORDER BY mon.m`, org, asset)
	if err != nil {
		return in, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var m SolarMonth
		if err := rows.Scan(&m.Month, &m.Generated, &m.Exported, &m.OM); err != nil {
			return in, false, err
		}
		if m.Generated > 0 || m.Exported > 0 {
			in.Months = append(in.Months, m)
		}
	}
	return in, true, rows.Err()
}

// solar: GET /insights/solar/:id → {applicable, ...SolarOut}; money hidden without see_money.
func (m *Module) solar(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("id"))
	if err != nil {
		return httpx.ErrNotFound
	}
	in, ok, err := LoadSolar(c, m.d.DB, httpx.OrgID(c), id)
	if err != nil {
		return err
	}
	if !ok {
		return c.JSON(fiber.Map{"applicable": false})
	}
	out := SolarROI(in)
	res := fiber.Map{"applicable": true, "months": out.Months, "lifetime_kwh": out.LifetimeKWh,
		"projected_lifetime_kwh": out.ProjectedKWh, "missing": out.Missing, "as_of": time.Now().UTC().Format(time.RFC3339)}
	if perm.FromCtx(c).SeeMoney {
		res["tariff"], res["export_rate"], res["cost"], res["subsidy"], res["net_cost"] = out.Tariff, out.ExportRate, out.Cost, out.Subsidy, out.NetCost
		res["savings_to_date"], res["monthly_savings"], res["payback_months"], res["roi_pct"] = out.SavingsToDate, out.MonthlySavings, out.PaybackMonths, out.ROIPct
	} else {
		for i := range out.Months {
			out.Months[i].Savings, out.Months[i].OM = nil, 0
		}
	}
	return c.JSON(res)
}
