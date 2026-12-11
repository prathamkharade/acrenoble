package money

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func day(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }

func sums(is []installment) (p, i float64) {
	for _, x := range is {
		p, i = r2(p+x.Principal), r2(i+x.Interest)
	}
	return
}

func TestLoanScheduleEMI(t *testing.T) {
	terms := loanTerms{Principal: 100000, RatePct: 12, Method: "emi", Tenure: 12, Start: day("2026-01-15")}
	s := loanSchedule(terms)
	require.Len(t, s, 12)
	p, i := sums(s)
	require.Equal(t, 100000.0, p)
	require.InDelta(t, 6618.55, i, 0.05)
	require.Equal(t, 1000.0, s[0].Interest)
	require.Equal(t, 7884.88, s[0].Principal)
	for _, x := range s[:11] {
		require.InDelta(t, 8884.88, x.Principal+x.Interest, 0.006)
	}
	require.Equal(t, day("2026-02-15"), s[0].Due)
	require.Equal(t, day("2027-01-15"), s[11].Due)
}

func TestLoanScheduleMethods(t *testing.T) {
	base := loanTerms{Principal: 120000, RatePct: 10, Tenure: 12, Start: day("2026-01-31")}
	for _, m := range []string{"flat", "reducing", "bullet", "emi"} {
		terms := base
		terms.Method = m
		p, _ := sums(loanSchedule(terms))
		require.Equal(t, 120000.0, p, m)
	}
	flat := base
	flat.Method = "flat"
	s := loanSchedule(flat)
	require.Equal(t, 1000.0, s[11].Interest) // on the original balance
	red := base
	red.Method = "reducing"
	s = loanSchedule(red)
	require.Equal(t, 10000.0, s[0].Principal)
	require.Equal(t, 1000.0, s[0].Interest)
	require.Equal(t, 83.33, s[11].Interest)
	require.Equal(t, day("2026-02-28"), s[0].Due) // clamped to month end
	mor := base
	mor.Method, mor.Moratorium = "emi", 3
	s = loanSchedule(mor)
	require.Len(t, s, 12)
	require.Zero(t, s[2].Principal)
	require.Equal(t, 1000.0, s[2].Interest)
}

func TestLoanReplayPartThenPrepay(t *testing.T) {
	terms := loanTerms{Principal: 100000, RatePct: 12, Method: "emi", Tenure: 12, Start: day("2026-01-15")}
	// part payment after the first due date: interest first, then principal
	pays := []repayment{{Date: day("2026-02-20"), Amount: 5000}}
	s := replayLoan(terms, pays)
	require.Equal(t, 1000.0, pays[0].Interest)
	require.Equal(t, 4000.0, pays[0].Principal)
	require.Equal(t, 4000.0, s[0].PaidPrincipal)
	require.Nil(t, s[0].PaidOn)

	// then pay the rest of installment 1 plus a 30,000 prepayment: fewer months, same EMI
	pays = append(pays, repayment{Date: day("2026-03-01"), Amount: 3884.88 + 30000, Prepay: true})
	s = replayLoan(terms, pays)
	require.Zero(t, pays[1].Left)
	require.Equal(t, 33884.88, pays[1].Principal)
	require.NotNil(t, s[0].PaidOn)
	p, _ := sums(s)
	require.Equal(t, 100000.0, p)
	require.True(t, s[1].Prepayment)
	require.Equal(t, 30000.0, s[1].PaidPrincipal)
	require.Less(t, len(s), 13)
	require.InDelta(t, 8884.88, s[2].Principal+s[2].Interest, 0.006)
	require.Equal(t, day("2026-03-15"), s[2].Due)

	// reduce the EMI instead: same 12 months, smaller installments
	pays[1].Reschedule, pays[1].Principal, pays[1].Interest = "emi", 0, 0
	pays[0].Principal, pays[0].Interest = 0, 0
	s = replayLoan(terms, pays)
	require.Len(t, s, 13)
	require.Less(t, s[2].Principal+s[2].Interest, 8884.88)
	p, _ = sums(s)
	require.Equal(t, 100000.0, p)

	// paying more than the loan can take leaves the excess
	over := []repayment{{Date: day("2026-02-20"), Amount: 200000}}
	replayLoan(terms, over)
	require.Greater(t, over[0].Left, 0.0)
}
