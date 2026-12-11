package money

import (
	"math"
	"time"
)

// Loan schedule maths (RULES §17 Loans). Pure functions: the schedule is generated from the loan's terms and
// every posted repayment is replayed over it, oldest first; loans.go stores the result.
//
//   - moratorium months: interest only (principal 0);
//   - emi: standard annuity on the reducing balance, each line rounded to the minor unit (2 decimals) and the
//     last installment absorbing the rounding;
//   - reducing: equal principal, interest on the balance;
//   - flat: equal principal, interest on the balance the schedule started from (every month the same);
//   - bullet: interest only, all principal in the last month.
//
// Installment n falls due n months after the start date (clamped to the month's last day).
// A repayment pays the interest of the installments already due (oldest first), then their principal, then
// — a normal payment — the next installments in order (interest, principal); a prepayment instead takes the
// rest off the outstanding principal and regenerates the future installments: by default keeping the
// installment amount (fewer months), or with reschedule "emi" keeping the months (smaller installments).

type loanTerms struct {
	Principal  float64
	RatePct    float64
	Method     string
	Tenure     int
	Moratorium int
	Start      time.Time
}

type installment struct {
	No            int
	M             int // months after the start date it falls due (0 for a prepayment line)
	Due           time.Time
	Principal     float64
	Interest      float64
	PaidPrincipal float64
	PaidInterest  float64
	PaidOn        *time.Time
	Prepayment    bool // a prepayment: paid when made, outside the monthly schedule
}

type repayment struct {
	Date       time.Time
	Amount     float64
	Prepay     bool
	Reschedule string // tenure (default) | emi
	// results
	Principal, Interest, Left float64
}

func r2(x float64) float64 { return math.Round(x*100) / 100 }

// addMonths moves d by n months, clamping to the last day of the target month.
func addMonths(d time.Time, n int) time.Time {
	y, m, day := d.Date()
	first := time.Date(y, m+time.Month(n), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1).Day()
	if day > last {
		day = last
	}
	return time.Date(first.Year(), first.Month(), day, 0, 0, 0, 0, time.UTC)
}

// annuity is the EMI for bal over n months at monthly rate r.
func annuity(bal, r float64, n int) float64 {
	if n <= 0 {
		return bal
	}
	if r == 0 {
		return bal / float64(n)
	}
	f := math.Pow(1+r, float64(n))
	return bal * r * f / (f - 1)
}

// repayLines generates the repayment installments for bal, numbered from no0. keep > 0 keeps that installment
// amount (emi) or monthly principal (reducing/flat) and runs until paid; otherwise exactly n months.
func repayLines(t loanTerms, bal float64, n, no0, m0 int, keep float64) []installment {
	r := t.RatePct / 1200
	var out []installment
	add := func(p, i float64) {
		k := len(out)
		out = append(out, installment{No: no0 + k, M: m0 + k, Due: addMonths(t.Start, m0+k), Principal: r2(p), Interest: r2(i)})
	}
	if bal <= 0.005 {
		return nil
	}
	switch t.Method {
	case "bullet":
		for k := 0; k < n; k++ {
			p := 0.0
			if k == n-1 {
				p = bal
			}
			add(p, bal*r)
		}
		return out
	case "emi":
		e := keep
		if e <= 0 {
			e = r2(annuity(bal, r, n))
		}
		for k := 0; bal > 0.005 && k < 600; k++ {
			i := r2(bal * r)
			p := r2(e - i)
			if (keep <= 0 && k == n-1) || p >= bal || p <= 0 {
				p = bal
			}
			add(p, i)
			bal = r2(bal - p)
		}
		return out
	default: // reducing, flat
		per := keep
		if per <= 0 {
			per = r2(bal / float64(n))
		}
		start := bal
		for k := 0; bal > 0.005 && k < 600; k++ {
			p := math.Min(per, bal)
			if keep <= 0 && k == n-1 {
				p = bal
			}
			i := bal * r
			if t.Method == "flat" {
				i = start * r
			}
			add(p, i)
			bal = r2(bal - r2(p))
		}
		return out
	}
}

// loanSchedule is the original schedule from the terms.
func loanSchedule(t loanTerms) []installment {
	r := t.RatePct / 1200
	var out []installment
	for k := 1; k <= t.Moratorium; k++ {
		out = append(out, installment{No: k, M: k, Due: addMonths(t.Start, k), Interest: r2(t.Principal * r)})
	}
	return append(out, repayLines(t, t.Principal, t.Tenure-t.Moratorium, t.Moratorium+1, t.Moratorium+1, 0)...)
}

// replayLoan applies the repayments (already in order) to the schedule; each repayment gets its principal /
// interest split and Left (> 0 when it pays more than the loan can take).
func replayLoan(t loanTerms, pays []repayment) []installment {
	insts := loanSchedule(t)
	for pi := range pays {
		p := &pays[pi]
		rem := r2(p.Amount)
		take := func(it *installment, interest bool) {
			if rem <= 0 {
				return
			}
			open := it.Principal - it.PaidPrincipal
			if interest {
				open = it.Interest - it.PaidInterest
			}
			x := r2(math.Min(rem, open))
			if x <= 0 {
				return
			}
			rem = r2(rem - x)
			if interest {
				it.PaidInterest = r2(it.PaidInterest + x)
				p.Interest = r2(p.Interest + x)
			} else {
				it.PaidPrincipal = r2(it.PaidPrincipal + x)
				p.Principal = r2(p.Principal + x)
			}
			if it.PaidPrincipal >= it.Principal-0.005 && it.PaidInterest >= it.Interest-0.005 && it.PaidOn == nil {
				d := p.Date
				it.PaidOn = &d
			}
		}
		due := func(it installment) bool { return !it.Due.After(p.Date) }
		for i := range insts {
			if due(insts[i]) {
				take(&insts[i], true)
			}
		}
		for i := range insts {
			if due(insts[i]) {
				take(&insts[i], false)
			}
		}
		if !p.Prepay {
			for i := range insts {
				if !due(insts[i]) {
					take(&insts[i], true)
					take(&insts[i], false)
				}
			}
		} else if rem > 0 {
			insts = prepay(t, insts, p, &rem)
		}
		p.Left = rem
	}
	return insts
}

// prepay takes rem off the principal of the installments not yet due and regenerates them.
func prepay(t loanTerms, insts []installment, p *repayment, rem *float64) []installment {
	first := -1 // first installment not yet due
	for i, it := range insts {
		if it.Due.After(p.Date) {
			first = i
			break
		}
	}
	if first < 0 {
		return insts
	}
	// installments already touched keep what was paid on them; the rest of their principal joins the balance
	bal := 0.0
	cut := first
	for i := first; i < len(insts); i++ {
		it := &insts[i]
		bal = r2(bal + it.Principal - it.PaidPrincipal)
		if it.PaidPrincipal > 0 || it.PaidInterest > 0 {
			it.Principal = it.PaidPrincipal
			cut = i + 1
		}
	}
	x := r2(math.Min(*rem, bal))
	if x <= 0 {
		return insts
	}
	*rem = r2(*rem - x)
	p.Principal = r2(p.Principal + x)
	bal = r2(bal - x)
	future := insts[cut:]
	kept := append([]installment{}, insts[:cut]...)
	n := 0
	keep := 0.0
	for _, it := range future {
		if it.Principal > 0 || t.Method == "bullet" {
			n++
		}
	}
	if n == 0 {
		n = 1
	}
	if p.Reschedule != "emi" && len(future) > 0 {
		next := future[0]
		for _, it := range future {
			if it.Principal > 0 {
				next = it
				break
			}
		}
		switch t.Method {
		case "emi":
			keep = next.Principal + next.Interest
		case "reducing", "flat":
			keep = next.Principal
		}
	}
	d := p.Date
	kept = append(kept, installment{No: len(kept) + 1, Due: d, Principal: x, PaidPrincipal: x, PaidOn: &d, Prepayment: true})
	// interest-only months still ahead (moratorium) stay interest-only on the new balance
	m := 0
	r := t.RatePct / 1200
	for _, it := range future {
		if m == 0 {
			m = it.M
		}
		if it.Principal == 0 && t.Method != "bullet" {
			kept = append(kept, installment{No: len(kept) + 1, M: it.M, Due: it.Due, Interest: r2(bal * r)})
			m = it.M + 1
		}
	}
	if m == 0 {
		m = insts[len(insts)-1].M + 1
	}
	// (flat interest restarts on the new balance)
	return append(kept, repayLines(t, bal, n, len(kept)+1, m, keep)...)
}
