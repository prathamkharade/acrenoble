package insights

import (
	"math"
	"slices"
	"strings"
)

// Pure formulas and anomaly rules (RULES.md §5–§6). No database here: metrics.go and alerts.go gather
// the numbers, these functions decide. Unit-tested in formulas_test.go.

const m2PerAcre = 4046.8564224

// Missing is one reason a metric is null or partial (RULES §5).
type Missing struct {
	Code    string `json:"code"`
	Entity  string `json:"entity"`
	ID      string `json:"id,omitempty"`
	Label   string `json:"label"`
	FixPath string `json:"fix_path,omitempty"`
}

// Metric is the response shape of every metric: {value, unit, completeness, missing}.
type Metric struct {
	Key          string    `json:"key"`
	Value        *float64  `json:"value"`
	Unit         string    `json:"unit"`
	Completeness float64   `json:"completeness"`
	Missing      []Missing `json:"missing"`
	Money        bool      `json:"-"` // hidden without see_money
}

func val(x float64) *float64 { return &x }

// Ratio divides num by den: null when den ≤ 0, carrying both sides' missing reasons and the lower completeness.
func Ratio(key, unit string, num, den Metric, scale float64, denMissing Missing) Metric {
	m := Metric{Key: key, Unit: unit, Money: num.Money || den.Money,
		Completeness: math.Min(num.Completeness, den.Completeness), Missing: append(slices.Clone(num.Missing), den.Missing...)}
	if num.Value == nil || den.Value == nil || *den.Value <= 0 {
		if den.Value == nil || *den.Value <= 0 {
			if len(den.Missing) == 0 {
				m.Missing = append(m.Missing, denMissing)
			}
		}
		m.Value, m.Completeness = nil, 0
		return m
	}
	m.Value = val(round(*num.Value / *den.Value * scale))
	return m
}

// Acres converts m² to acres.
func Acres(m2 float64) float64 { return m2 / m2PerAcre }

func round(x float64) float64 { return math.Round(x*1000) / 1000 }

// PctChange is (cur − prev) / prev × 100; ok=false when prev ≤ 0.
func PctChange(cur, prev float64) (float64, bool) {
	if prev <= 0 {
		return 0, false
	}
	return round((cur - prev) / prev * 100), true
}

// Median of xs (0 for none).
func Median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// Percentile p (0–100) by linear interpolation.
func Percentile(xs []float64, p float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Clone(xs)
	slices.Sort(s)
	r := p / 100 * float64(len(s)-1)
	lo := int(math.Floor(r))
	hi := int(math.Ceil(r))
	return s[lo] + (s[hi]-s[lo])*(r-float64(lo))
}

// Thresholds are the per-org alert settings (orgs.alert_thresholds), defaults from RULES §6.
type Thresholds struct {
	PlantDropPct   float64 `json:"plant_drop_pct"`      // plant ≥ 40 % below its own average
	YieldDropPct   float64 `json:"yield_drop_pct"`      // field/batch ≥ 25 % below last year
	InputOverPct   float64 `json:"input_over_pct"`      // input/acre > 150 % of the median
	BudgetWarnPct  float64 `json:"budget_warn_pct"`     // 90
	ExpiryDays     int     `json:"expiry_days"`         // 30
	OverdueTaskDay int     `json:"overdue_task_days"`   // task overdue by ≥ N days (1)
	SilentHours    int     `json:"sensor_silent_hours"` // active device not heard from (6)
	BatteryLowPct  float64 `json:"battery_low_pct"`     // device battery below (20)
	WorkerOwedDays int     `json:"worker_owed_days"`    // farm owes a worker more than N days' wage (7)
	AttendanceHour int     `json:"attendance_hour"`     // no attendance recorded by this org-local hour (18)
	SolarLowPct    float64 `json:"solar_low_pct"`       // solar day below this % of the 7-day median (70)
	// livestock (M12-B5, RULES §16)
	MilkDropPct       float64 `json:"milk_drop_pct"`       // an animal's milk ≥ N % below her 7-day average (25)
	NoHeatDays        int     `json:"no_heat_days"`        // no heat or service seen N days after a birth (60)
	BirthDueDays      int     `json:"birth_due_days"`      // expected birth within N days (7)
	DoseDueDays       int     `json:"dose_due_days"`       // vaccination/deworming due within N days (3)
	FlockMortalityPct float64 `json:"flock_mortality_pct"` // deaths in a day above N % of the group (1)
	THIMax            float64 `json:"thi_max"`             // barn temperature-humidity index above (72)
	ActivitySpikePct  float64 `json:"activity_spike_pct"`  // collar activity ≥ N % above its baseline: heat (80)
	ActivityDropPct   float64 `json:"activity_drop_pct"`   // collar activity/rumination ≥ N % below: illness (40)
	// cold chain (M13-B4, RULES §17): a trip's cargo out of range for ≥ N minutes is an excursion (30)
	ColdExcursionMinutes int `json:"cold_excursion_minutes"`
	// visitors (M13-B7): still on site after this org-local hour = overstay (18; read by visit_overstay() in SQL)
	VisitorCloseHour int `json:"visitor_close_hour"`
}

func DefaultThresholds() Thresholds {
	return Thresholds{PlantDropPct: 40, YieldDropPct: 25, InputOverPct: 150, BudgetWarnPct: 90, ExpiryDays: 30, OverdueTaskDay: 1,
		SilentHours: 6, BatteryLowPct: 20, WorkerOwedDays: 7, AttendanceHour: 18, SolarLowPct: 70,
		MilkDropPct: 25, NoHeatDays: 60, BirthDueDays: 7, DoseDueDays: 3, FlockMortalityPct: 1, THIMax: 72,
		ActivitySpikePct: 80, ActivityDropPct: 40, ColdExcursionMinutes: 30, VisitorCloseHour: 18}
}

// WorkerOwed: the farm owes the worker (negative ledger balance) more than days × the day wage.
func WorkerOwed(balance, dayWage float64, days int) bool {
	return dayWage > 0 && -balance > dayWage*float64(days)
}

// DayWage of a wage type and rate (monthly ÷ 26 working days); 0 when unknown or piece-rate.
func DayWage(wageType string, rate *float64) float64 {
	if rate == nil {
		return 0
	}
	switch wageType {
	case "daily":
		return *rate
	case "monthly":
		return *rate / 26
	}
	return 0
}

// SolarLow: the day's generation is below pct % of the median of the earlier days (needs ≥ 4 earlier days).
func SolarLow(day float64, earlier []float64, pct float64) (float64, bool) {
	if len(earlier) < 4 {
		return 0, false
	}
	m := Median(earlier)
	if m <= 0 {
		return 0, false
	}
	return round(day / m * 100), day < m*pct/100
}

// PlantYieldLow: this season ≥ dropPct below the plant's own average of earlier seasons (needs ≥ 2), or below
// the plot's 10th percentile this season (needs ≥ 10 plants with yield).
func PlantYieldLow(cur float64, earlier []float64, plotThisSeason []float64, dropPct float64) bool {
	if len(earlier) >= 2 {
		var sum float64
		for _, x := range earlier {
			sum += x
		}
		avg := sum / float64(len(earlier))
		if avg > 0 && cur <= avg*(1-dropPct/100) {
			return true
		}
	}
	return len(plotThisSeason) >= 10 && cur < Percentile(plotThisSeason, 10)
}

// YieldDrop: cur is ≥ dropPct below prev (both per acre or per plant). Returns the % change.
func YieldDrop(cur, prev, dropPct float64) (float64, bool) {
	p, ok := PctChange(cur, prev)
	return p, ok && p <= -dropPct
}

// InputOveruse: use per acre above overPct of the peers' median, or above the label maximum (0 = unknown).
func InputOveruse(perAcre float64, peers []float64, labelMax, overPct float64) bool {
	if labelMax > 0 && perAcre > labelMax {
		return true
	}
	if len(peers) < 3 {
		return false
	}
	m := Median(peers)
	return m > 0 && perAcre > m*overPct/100
}

// PeerYieldLow: a batch's yield per acre is at least dropPct below the median of ≥ 3 peers (same crop and variety).
func PeerYieldLow(cur float64, peers []float64, dropPct float64) bool {
	if len(peers) < 3 {
		return false
	}
	m := Median(peers)
	return m > 0 && cur <= m*(1-dropPct/100)
}

// Unit is a units row: its kind (weight, volume, area…) and factor to the kind's base unit (kg, l, m²).
type Unit struct {
	Kind   string
	ToBase float64
}

// LabelMaxPerAcre turns a catalogue label's maximum dose (dose_max in dose_unit, written "<qty unit>/<area unit>",
// e.g. "kg/acre", "ml/ha") into the item's own unit per acre. 0 = not comparable: no per-area unit (a dose per
// litre of spray), an unknown unit, or a quantity of another kind than the item's.
func LabelMaxPerAcre(doseMax float64, doseUnit, itemUnit string, units map[string]Unit) float64 {
	q, a, ok := strings.Cut(strings.ToLower(strings.ReplaceAll(doseUnit, " ", "")), "/")
	if !ok || doseMax <= 0 {
		return 0
	}
	qu, okQ := units[q]
	au, okA := units[a]
	iu, okI := units[itemUnit]
	if !okQ || !okA || !okI || au.Kind != "area" || qu.Kind != iu.Kind || iu.ToBase <= 0 || au.ToBase <= 0 {
		return 0
	}
	const acreM2 = 4046.8564224
	return doseMax * qu.ToBase / iu.ToBase * acreM2 / au.ToBase
}

// OverheadShare spreads a farm's unallocated expenses over a batch by area: expenses × batch m² ÷ farm m².
// ok=false when either area is unknown (or zero) and there is something to share.
func OverheadShare(farmExpenses, batchM2 float64, farmM2 *float64) (float64, bool) {
	if farmExpenses == 0 {
		return 0, true
	}
	if farmM2 == nil || *farmM2 <= 0 || batchM2 <= 0 {
		return 0, false
	}
	return farmExpenses * math.Min(1, batchM2 / *farmM2), true
}

// BudgetLevel: "" under warnPct, "warn" from warnPct, "over" above 100 %.
func BudgetLevel(spent, amount, warnPct float64) string {
	if amount <= 0 {
		if spent > 0 {
			return "over"
		}
		return ""
	}
	pct := spent / amount * 100
	switch {
	case pct > 100:
		return "over"
	case pct >= warnPct:
		return "warn"
	}
	return ""
}
