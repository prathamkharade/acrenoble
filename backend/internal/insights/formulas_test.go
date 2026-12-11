package insights

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func m(v float64) Metric { return Metric{Value: val(v), Completeness: 1} }

func TestRatioCostPerKg(t *testing.T) {
	cost, kg := m(5000), m(400)
	r := Ratio("cost_per_kg", "INR/kg", cost, kg, 1, Missing{Code: "no_harvest"})
	require.Equal(t, 12.5, *r.Value)
	require.Empty(t, r.Missing)

	r = Ratio("cost_per_kg", "INR/kg", cost, m(0), 1, Missing{Code: "no_harvest"})
	require.Nil(t, r.Value)
	require.Equal(t, "no_harvest", r.Missing[0].Code)
	require.Zero(t, r.Completeness)

	// partial area: value kept, completeness and reasons carried from the denominator
	area := Metric{Value: val(2), Completeness: 0.5, Missing: []Missing{{Code: "area_missing", Entity: "plot", ID: "p3"}}}
	r = Ratio("yield_per_acre", "kg/acre", kg, area, 1, Missing{Code: "area_missing"})
	require.Equal(t, 200.0, *r.Value)
	require.Equal(t, 0.5, r.Completeness)
	require.Len(t, r.Missing, 1)

	// null area: one reason, not two
	r = Ratio("yield_per_acre", "kg/acre", kg, Metric{Missing: []Missing{{Code: "area_missing"}}}, 1, Missing{Code: "area_missing"})
	require.Nil(t, r.Value)
	require.Len(t, r.Missing, 1)
}

func TestAcresAndStats(t *testing.T) {
	require.InDelta(t, 1, Acres(4046.8564224), 1e-9)
	require.Equal(t, 3.0, Median([]float64{5, 1, 3}))
	require.Equal(t, 2.5, Median([]float64{4, 1, 3, 2}))
	require.InDelta(t, 1.9, Percentile([]float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, 10), 1e-9)
	p, ok := PctChange(75, 100)
	require.True(t, ok)
	require.Equal(t, -25.0, p)
	_, ok = PctChange(5, 0)
	require.False(t, ok)
}

func TestAnomalyRules(t *testing.T) {
	// plant: needs ≥ 2 earlier seasons; 40 % below own average
	require.False(t, PlantYieldLow(5, []float64{10}, nil, 40))
	require.True(t, PlantYieldLow(6, []float64{10, 10}, nil, 40))
	require.False(t, PlantYieldLow(6.1, []float64{10, 10}, nil, 40))
	// or below the plot's 10th percentile (≥ 10 plants)
	plot := []float64{10, 10, 10, 10, 10, 10, 10, 10, 10, 2}
	require.True(t, PlantYieldLow(2, nil, plot, 40))
	require.False(t, PlantYieldLow(2, nil, plot[:9], 40))

	pct, drop := YieldDrop(74, 100, 25)
	require.True(t, drop)
	require.Equal(t, -26.0, pct)
	_, drop = YieldDrop(76, 100, 25)
	require.False(t, drop)
	_, drop = YieldDrop(10, 0, 25)
	require.False(t, drop)

	require.True(t, InputOveruse(3.1, []float64{2, 2, 2}, 0, 150))
	require.False(t, InputOveruse(3.0, []float64{2, 2, 2}, 0, 150))
	require.False(t, InputOveruse(9, []float64{2, 2}, 0, 150)) // too few peers
	require.True(t, InputOveruse(2.1, nil, 2, 150))            // label max

	require.True(t, PeerYieldLow(70, []float64{100, 110, 90}, 25))
	require.False(t, PeerYieldLow(80, []float64{100, 110, 90}, 25))
	require.False(t, PeerYieldLow(10, []float64{100, 110}, 25), "too few peers")

	units := map[string]Unit{"kg": {"weight", 1}, "g": {"weight", 0.001}, "l": {"volume", 1}, "ml": {"volume", 0.001},
		"acre": {"area", 4046.8564224}, "ha": {"area", 10000}}
	require.InDelta(t, 50, LabelMaxPerAcre(50, "kg/acre", "kg", units), 1e-9)
	require.InDelta(t, 0.2, LabelMaxPerAcre(200, "g / acre", "kg", units), 1e-9)
	require.InDelta(t, 404.68564224, LabelMaxPerAcre(1000, "ml/ha", "ml", units), 1e-6) // 1 l/ha = 0.405 l/acre
	require.Zero(t, LabelMaxPerAcre(2, "ml/l", "ml", units), "per litre of spray: not an area dose")
	require.Zero(t, LabelMaxPerAcre(2, "kg/acre", "l", units), "weight label, volume item")
	require.Zero(t, LabelMaxPerAcre(2, "bags/acre", "kg", units))

	require.Equal(t, "", BudgetLevel(89, 100, 90))
	require.Equal(t, "warn", BudgetLevel(90, 100, 90))
	require.Equal(t, "warn", BudgetLevel(100, 100, 90))
	require.Equal(t, "over", BudgetLevel(100.5, 100, 90))
	require.Equal(t, "over", BudgetLevel(1, 0, 90))
}

func TestSafeCell(t *testing.T) {
	require.Equal(t, "'=1+1", safeCell("=1+1"))
	require.Equal(t, "'@SUM(A1)", safeCell("@SUM(A1)"))
	require.Equal(t, "-12.5", safeCell("-12.5"))
	require.Equal(t, "Urea", safeCell("Urea"))
	require.Equal(t, "", safeCell(""))
}

func TestWorkerOwedAndDayWage(t *testing.T) {
	r := 400.0
	require.Equal(t, 400.0, DayWage("daily", &r))
	mo := 13000.0
	require.Equal(t, 500.0, DayWage("monthly", &mo))
	require.Equal(t, 0.0, DayWage("piece", &r))
	require.Equal(t, 0.0, DayWage("daily", nil))
	require.True(t, WorkerOwed(-3000, 400, 7))  // owed 7.5 days
	require.False(t, WorkerOwed(-2800, 400, 7)) // exactly 7 days
	require.False(t, WorkerOwed(5000, 400, 7))  // worker owes the farm
	require.False(t, WorkerOwed(-99999, 0, 7))  // no day wage known
}

func TestSolarLow(t *testing.T) {
	pct, low := SolarLow(20, []float64{30, 32, 31, 29, 30}, 70)
	require.True(t, low)
	require.Equal(t, 66.667, pct)
	_, low = SolarLow(25, []float64{30, 32, 31, 29, 30}, 70)
	require.False(t, low)
	_, low = SolarLow(1, []float64{30, 32, 31}, 70) // too few earlier days
	require.False(t, low)
}

func TestOverheadShare(t *testing.T) {
	farm := 40000.0
	v, ok := OverheadShare(10000, 10000, &farm)
	require.True(t, ok)
	require.Equal(t, 2500.0, v)
	v, ok = OverheadShare(0, 0, nil)
	require.True(t, ok)
	require.Equal(t, 0.0, v)
	_, ok = OverheadShare(10000, 10000, nil)
	require.False(t, ok)
	v, _ = OverheadShare(100, 50000, &farm) // never more than all of it
	require.Equal(t, 100.0, v)
}

func TestThresholdsValid(t *testing.T) {
	require.Empty(t, DefaultThresholds().Valid())
	th := DefaultThresholds()
	th.InputOverPct, th.AttendanceHour, th.SolarLowPct = 90, 25, 0
	f := th.Valid()
	require.Equal(t, "invalid", f["input_over_pct"])
	require.Equal(t, "invalid", f["attendance_hour"])
	require.Equal(t, "invalid", f["solar_low_pct"])
}

func TestSolarROI(t *testing.T) {
	f := func(x float64) *float64 { return &x }
	var months []SolarMonth
	for i := 0; i < 12; i++ {
		months = append(months, SolarMonth{Month: "2026-01", Generated: 500, Exported: 100})
	}
	out := SolarROI(SolarIn{Cost: f(300000), Subsidy: f(90000), LifeYears: f(25), Tariff: f(8), ExportRate: f(3), HasExportMeter: true, Months: months})
	// self-used 400 × 8 + 100 × 3 = 3500 a month; net cost 210000 → 60 months; ROI (3500×300 − 210000)/210000 = 400 %
	if *out.MonthlySavings != 3500 || *out.PaybackMonths != 60 || *out.ROIPct != 400 || out.LifetimeKWh != 6000 || *out.NetCost != 210000 {
		t.Fatalf("got %+v", out)
	}
	if len(out.Missing) != 0 {
		t.Fatalf("missing %v", out.Missing)
	}
	out = SolarROI(SolarIn{Months: months, HasExportMeter: true})
	if out.PaybackMonths != nil || out.SavingsToDate != nil || len(out.Missing) != 4 { // tariff, export_rate, asset_cost, useful_life
		t.Fatalf("got %+v", out)
	}
}
