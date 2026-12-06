package work

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func day(s string) time.Time { d, _ := time.Parse("2006-01-02", s); return d }

func TestRuleNext(t *testing.T) {
	r, err := parseRule(map[string]any{"freq": "every_n_days", "interval": float64(3)})
	require.NoError(t, err)
	require.Equal(t, day("2026-12-09"), r.next(day("2026-12-06")))

	// weekly Mon+Thu; 2026-12-07 is a Monday
	r, err = parseRule(map[string]any{"freq": "weekly", "weekdays": []any{float64(1), float64(4)}})
	require.NoError(t, err)
	require.Equal(t, day("2026-12-07"), r.first(day("2026-12-06")))
	require.Equal(t, day("2026-12-10"), r.next(day("2026-12-07")))
	require.Equal(t, day("2026-12-14"), r.next(day("2026-12-10")))

	// every 2 weeks on Monday
	r, _ = parseRule(map[string]any{"freq": "weekly", "interval": float64(2), "weekdays": []any{float64(1)}})
	require.Equal(t, day("2026-12-21"), r.next(day("2026-12-07")))

	for _, bad := range []map[string]any{{"freq": "hourly"}, {"freq": "daily", "interval": float64(0)},
		{"freq": "weekly", "weekdays": []any{float64(8)}}, {"freq": "daily", "x": 1}} {
		_, err := parseRule(bad)
		require.Error(t, err, bad)
	}
}
