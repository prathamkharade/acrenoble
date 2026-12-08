package insights

import (
	"math"
	"slices"
	"time"
)

// Livestock formulas and alert decisions (M12-B5, RULES §16). Pure: livestock.go and livestock_alerts.go gather the
// numbers. Unit-tested in livestock_formulas_test.go.

// THI is the temperature-humidity index of the air (NRC 1971, used for dairy heat stress): 0.8·T + RH/100·(T − 14.4)
// + 46.4, T in °C, RH in %. Cows are under mild stress from 72, moderate from 79, severe from 89.
func THI(tempC, rh float64) float64 {
	return round(0.8*tempC + rh/100*(tempC-14.4) + 46.4)
}

// THISeverity: "" under the limit, medium from the limit, high from 79 (moderate stress) or limit + 7.
func THISeverity(thi, limit float64) string {
	switch {
	case thi < limit:
		return ""
	case thi >= math.Max(79, limit+7):
		return "high"
	default:
		return "medium"
	}
}

// MilkDrop: an animal's milk on a day is ≥ pct below the average of the days before it (needs ≥ 3 earlier days with
// milk). Returns the change in % (negative = less milk) and whether it is an alert.
func MilkDrop(day float64, before []float64, pct float64) (float64, bool) {
	if len(before) < 3 {
		return 0, false
	}
	var sum float64
	for _, x := range before {
		sum += x
	}
	ch, ok := PctChange(day, sum/float64(len(before)))
	return ch, ok && ch <= -pct
}

// ActivityChange compares the mean of the recent readings with the baseline mean (needs ≥ minBase baseline readings
// and one recent one): "heat" when ≥ spikePct above, "illness" when ≥ dropPct below, else "".
func ActivityChange(recent, baseline []float64, minBase int, spikePct, dropPct float64) (string, float64) {
	if len(recent) == 0 || len(baseline) < minBase {
		return "", 0
	}
	ch, ok := PctChange(mean(recent), mean(baseline))
	switch {
	case !ok:
		return "", 0
	case ch >= spikePct:
		return "heat", ch
	case ch <= -dropPct:
		return "illness", ch
	}
	return "", ch
}

func mean(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var s float64
	for _, x := range xs {
		s += x
	}
	return s / float64(len(xs))
}

// MortalityPct = deaths ÷ heads at the start × 100 (heads at the start = heads now + those that died since); ok=false
// with no animals.
func MortalityPct(deaths, headsAtStart float64) (float64, bool) {
	if headsAtStart <= 0 {
		return 0, false
	}
	return round(deaths / headsAtStart * 100), true
}

// EggsPerHenDay (laying %) = eggs ÷ hen-days × 100.
func EggsPerHenDay(eggs, henDays float64) (float64, bool) {
	if henDays <= 0 {
		return 0, false
	}
	return round(eggs / henDays * 100), true
}

// FCR (feed conversion ratio) = kg of feed ÷ kg of live weight gained; ok=false without a gain.
func FCR(feedKg, gainKg float64) (float64, bool) {
	if gainKg <= 0 || feedKg <= 0 {
		return 0, false
	}
	return round(feedKg / gainKg), true
}

// ConceptionRate = services that led to a pregnancy ÷ services × 100.
func ConceptionRate(conceived, services int) (float64, bool) {
	if services <= 0 {
		return 0, false
	}
	return round(float64(conceived) / float64(services) * 100), true
}

// CalvingInterval is the mean number of days between consecutive births (needs ≥ 2 births).
func CalvingInterval(births []time.Time) (float64, bool) {
	if len(births) < 2 {
		return 0, false
	}
	s := slices.Clone(births)
	slices.SortFunc(s, func(a, b time.Time) int { return a.Compare(b) })
	return round(s[len(s)-1].Sub(s[0]).Hours() / 24 / float64(len(s)-1)), true
}

// DaysInMilk counts from the last birth to the dry-off after it, or to today while she is milking; ok=false without
// a birth.
func DaysInMilk(lastBirth, dryOff *time.Time, today time.Time) (int, bool) {
	if lastBirth == nil {
		return 0, false
	}
	end := today
	if dryOff != nil && !dryOff.Before(*lastBirth) {
		end = *dryOff
	}
	d := int(end.Sub(*lastBirth).Hours() / 24)
	if d < 0 {
		return 0, false
	}
	return d, true
}
