// Package costs holds the org's cost settings (orgs.cost_settings) and the pure formulas that price an
// activity's labour and machine lines (RULES §5 cost of production). Work freezes these costs when an activity
// is done; insights adds them up. No HTTP here.
package costs

import (
	"context"
	"encoding/json"
	"math"

	"github.com/google/uuid"

	"app/internal/platform/db"
)

// Settings are the org's cost rates. Zero rate = unknown (the cost is left out and reported missing).
type Settings struct {
	OverheadsShare      bool    `json:"overheads_share"`        // spread unallocated farm expenses over batches by area
	EnergyRate          float64 `json:"energy_rate"`            // money per kWh
	FuelRate            float64 `json:"fuel_rate"`              // money per litre
	WaterRate           float64 `json:"water_rate"`             // money per kl
	MachineHoursPerYear float64 `json:"machine_hours_per_year"` // depreciation per hour = cost / life / this
}

// Default: no rates, overheads off, 500 machine hours a year.
func Default() Settings { return Settings{MachineHoursPerYear: 500} }

// Valid: rates are finite and ≥ 0, machine hours a year in (0, 8760].
func (s Settings) Valid() map[string]string {
	f := map[string]string{}
	for k, v := range map[string]float64{"energy_rate": s.EnergyRate, "fuel_rate": s.FuelRate, "water_rate": s.WaterRate} {
		if v < 0 || v > 1e7 || math.IsNaN(v) || math.IsInf(v, 0) {
			f[k] = "invalid"
		}
	}
	if s.MachineHoursPerYear <= 0 || s.MachineHoursPerYear > 8760 || math.IsNaN(s.MachineHoursPerYear) {
		f["machine_hours_per_year"] = "invalid"
	}
	return f
}

// Load merges the org's stored settings onto the defaults.
func Load(ctx context.Context, q db.Querier, org uuid.UUID) (Settings, error) {
	s := Default()
	var raw []byte
	if err := q.QueryRow(ctx, `SELECT cost_settings FROM orgs WHERE id=$1`, org).Scan(&raw); err != nil {
		return s, err
	}
	_ = json.Unmarshal(raw, &s) // invalid stored values keep the defaults
	if s.MachineHoursPerYear <= 0 {
		s.MachineHoursPerYear = 500
	}
	return s, nil
}

// Hours in a working day and a working month (daily/monthly wage → hourly).
const (
	DayHours   = 8.0
	MonthHours = 208.0
)

// Labour prices one labour line. amount (agreed pay) wins; else piece = units × rate, daily = hours/8 × rate,
// monthly = hours/208 × rate. ledger: the pay is owed for this work (piece-rate, or agreed pay of a worker
// without a daily/monthly wage); daily and monthly workers are paid from attendance, so only cost is kept.
func Labour(wageType string, rate, hours, units, amount *float64) (cost *float64, ledger bool) {
	periodic := wageType == "daily" || wageType == "monthly"
	if amount != nil {
		return round2(*amount), !periodic
	}
	if rate == nil {
		return nil, false
	}
	switch wageType {
	case "piece":
		if units != nil {
			return round2(*units * *rate), true
		}
	case "daily":
		if hours != nil {
			return round2(*hours / DayHours * *rate), false
		}
	case "monthly":
		if hours != nil {
			return round2(*hours / MonthHours * *rate), false
		}
	}
	return nil, false
}

// MachineHours: the hours given, else the hour-meter difference.
func MachineHours(hours, start, end *float64) *float64 {
	if hours != nil {
		return hours
	}
	if start != nil && end != nil && *end >= *start {
		h := *end - *start
		return &h
	}
	return nil
}

// Machine prices one machine line: hours × (hourly rate, else purchase cost ÷ useful life ÷ hours a year)
// + fuel litres × fuel rate (when a fuel rate is set). nil when the hours or a rate are unknown.
func Machine(s Settings, hours *float64, hourlyRate, assetCost, lifeYears *float64, fuelL *float64) *float64 {
	if hours == nil {
		return nil
	}
	var rate *float64
	switch {
	case hourlyRate != nil:
		rate = hourlyRate
	case assetCost != nil && lifeYears != nil && *lifeYears > 0 && s.MachineHoursPerYear > 0:
		r := *assetCost / *lifeYears / s.MachineHoursPerYear
		rate = &r
	default:
		return nil
	}
	c := *hours * *rate
	if fuelL != nil && s.FuelRate > 0 {
		c += *fuelL * s.FuelRate
	}
	return round2(c)
}

// Resource prices an energy/fuel/water line in base units (kWh, l): its own cost, else qty × the org rate.
func Resource(s Settings, kind string, qtyBase float64, cost *float64) *float64 {
	if cost != nil {
		return cost
	}
	var c float64
	switch kind {
	case "energy":
		c = qtyBase * s.EnergyRate
	case "fuel":
		c = qtyBase * s.FuelRate
	case "water":
		c = qtyBase / 1000 * s.WaterRate
	}
	if c <= 0 {
		return nil
	}
	return round2(c)
}

func round2(x float64) *float64 {
	r := math.Round(x*100) / 100
	return &r
}
