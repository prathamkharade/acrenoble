package insights

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTHI(t *testing.T) {
	// 30 °C at 70 % RH: 0.8·30 + 0.7·15.6 + 46.4 = 81.32 (moderate stress)
	require.InDelta(t, 81.32, THI(30, 70), 1e-9)
	require.InDelta(t, 67.04, THI(22, 40), 1e-9) // 17.6 + 0.4·7.6 + 46.4
	require.Equal(t, "", THISeverity(71.9, 72))
	require.Equal(t, "medium", THISeverity(72, 72))
	require.Equal(t, "high", THISeverity(79, 72))
	require.Equal(t, "medium", THISeverity(80, 75), "a raised limit raises the high mark too (limit + 7)")
	require.Equal(t, "high", THISeverity(82, 75))
}

func TestMilkDrop(t *testing.T) {
	pct, drop := MilkDrop(9, []float64{12, 12, 12, 12}, 25)
	require.True(t, drop)
	require.Equal(t, -25.0, pct)
	_, drop = MilkDrop(9.5, []float64{12, 12, 12}, 25)
	require.False(t, drop, "21 % is not 25 %")
	_, drop = MilkDrop(1, []float64{12, 12}, 25)
	require.False(t, drop, "needs 3 earlier days")
	_, drop = MilkDrop(5, []float64{0, 0, 0}, 25)
	require.False(t, drop, "no average to compare with")
}

func TestActivityChange(t *testing.T) {
	base := make([]float64, 12)
	for i := range base {
		base[i] = 100
	}
	state, pct := ActivityChange([]float64{190, 170}, base, 12, 80, 40)
	require.Equal(t, "heat", state)
	require.Equal(t, 80.0, pct)
	state, _ = ActivityChange([]float64{150}, base, 12, 80, 40)
	require.Equal(t, "", state)
	state, pct = ActivityChange([]float64{55, 65}, base, 12, 80, 40)
	require.Equal(t, "illness", state)
	require.Equal(t, -40.0, pct)
	state, _ = ActivityChange([]float64{300}, base[:11], 12, 80, 40)
	require.Equal(t, "", state, "too little baseline")
	state, _ = ActivityChange(nil, base, 12, 80, 40)
	require.Equal(t, "", state)
}

func TestHerdRatios(t *testing.T) {
	v, ok := MortalityPct(3, 200)
	require.True(t, ok)
	require.Equal(t, 1.5, v)
	_, ok = MortalityPct(0, 0)
	require.False(t, ok)

	v, ok = EggsPerHenDay(1700, 2000)
	require.True(t, ok)
	require.Equal(t, 85.0, v)
	_, ok = EggsPerHenDay(10, 0)
	require.False(t, ok)

	v, ok = FCR(340, 200)
	require.True(t, ok)
	require.Equal(t, 1.7, v)
	_, ok = FCR(340, 0)
	require.False(t, ok)
	_, ok = FCR(0, 10)
	require.False(t, ok)

	v, ok = ConceptionRate(2, 3)
	require.True(t, ok)
	require.Equal(t, 66.667, v)
	_, ok = ConceptionRate(0, 0)
	require.False(t, ok)
}

func d(s string) time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return t
}

func TestCalvingIntervalAndDaysInMilk(t *testing.T) {
	v, ok := CalvingInterval([]time.Time{d("2026-01-01"), d("2024-01-01"), d("2025-01-01")})
	require.True(t, ok)
	require.Equal(t, 365.5, v, "731 days over two intervals, in any order")
	_, ok = CalvingInterval([]time.Time{d("2026-01-01")})
	require.False(t, ok)

	b, dry, today := d("2026-09-01"), d("2026-11-01"), d("2026-12-01")
	n, ok := DaysInMilk(&b, nil, today)
	require.True(t, ok)
	require.Equal(t, 91, n)
	n, _ = DaysInMilk(&b, &dry, today)
	require.Equal(t, 61, n, "stops at dry-off")
	old := d("2026-06-01")
	n, _ = DaysInMilk(&b, &old, today)
	require.Equal(t, 91, n, "a dry-off before the birth belongs to the last lactation")
	_, ok = DaysInMilk(nil, nil, today)
	require.False(t, ok)
}

func TestConception(t *testing.T) {
	evs := []breedingEvent{
		{Kind: "service", Date: d("2025-01-01")},
		{Kind: "pregnancy_check", Result: "open", Date: d("2025-02-15")},
		{Kind: "service", Date: d("2025-02-20")},
		{Kind: "pregnancy_check", Result: "pregnant", Date: d("2025-04-01")},
		{Kind: "birth", Date: d("2025-11-30")},
		{Kind: "service", Date: d("2026-03-01")},
		{Kind: "birth", Date: d("2026-12-05")},
		{Kind: "service", Date: d("2026-12-06")}, // too early to know: counts as a service, not (yet) conceived
	}
	c, s := Conception(evs)
	require.Equal(t, 4, s)
	require.Equal(t, 2, c)
	require.True(t, firstServiceConceived(evs[2:]))
	require.False(t, firstServiceConceived(evs[0:]))
}

func TestLivestockThresholds(t *testing.T) {
	th := DefaultThresholds()
	require.Empty(t, th.Valid())
	th.THIMax, th.ActivitySpikePct, th.MilkDropPct, th.NoHeatDays, th.DoseDueDays = 50, 5, 0, 10, 61
	require.Equal(t, map[string]string{"thi_max": "invalid", "activity_spike_pct": "invalid", "milk_drop_pct": "invalid",
		"no_heat_days": "invalid", "dose_due_days": "invalid"}, th.Valid())
}
