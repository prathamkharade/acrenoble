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
