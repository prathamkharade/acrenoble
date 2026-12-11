package coldchain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func series(t0 time.Time, every time.Duration, vals ...float64) []Reading {
	out := make([]Reading, len(vals))
	for i, v := range vals {
		out[i] = Reading{TS: t0.Add(time.Duration(i) * every), Value: v}
	}
	return out
}

func TestFind(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	lo, hi := 2.0, 8.0
	// 9 °C for 40 min on a 2–8 °C load (B4 check): one excursion, back in range → closed
	vals := []float64{5, 5}
	for i := 0; i <= 40; i++ {
		vals = append(vals, 9)
	}
	vals = append(vals, 6)
	ex := Find(series(t0, time.Minute, vals...), &lo, &hi, 30*time.Minute)
	require.Len(t, ex, 1)
	require.Equal(t, t0.Add(2*time.Minute), ex[0].Start)
	require.Equal(t, 41, ex[0].Minutes()) // until the first reading back in range
	require.False(t, ex[0].Ongoing)
	require.Equal(t, 9.0, ex[0].Peak)

	// 20 min out: under the threshold
	require.Empty(t, Find(series(t0, 10*time.Minute, 5, 9, 9, 5), &lo, &hi, 30*time.Minute))
	// still out at the last reading: ongoing; peak is the furthest from the range (cold side)
	ex = Find(series(t0, 15*time.Minute, 5, 1, -3, 0.5), &lo, &hi, 30*time.Minute)
	require.Len(t, ex, 1)
	require.True(t, ex[0].Ongoing)
	require.Equal(t, -3.0, ex[0].Peak)
	require.Equal(t, 30, ex[0].Minutes())
	// one-sided range
	require.Len(t, Find(series(t0, 20*time.Minute, -20, -10, -10, -20), nil, ptr(-15), 30*time.Minute), 1)
}

func TestGaps(t *testing.T) {
	t0 := time.Date(2026, 12, 11, 6, 0, 0, 0, time.UTC)
	rs := []Reading{{t0, 5}, {t0.Add(60 * time.Minute), 5}, {t0.Add(150 * time.Minute), 5}}
	g := Gaps(rs)
	require.Len(t, g, 1)
	require.Equal(t, t0.Add(60*time.Minute), g[0][0])
}

func ptr(f float64) *float64 { return &f }
