package money

import "testing"

// Every ledger kind has a sign, and the signs match "what the worker owes the farm".
func TestKindSign(t *testing.T) {
	for _, k := range ledgerKinds {
		if _, ok := kindSign[k]; !ok {
			t.Fatalf("kind %s has no sign", k)
		}
	}
	owes := 5000*kindSign["advance"] + 2000*kindSign["repayment"]
	if owes != 3000 {
		t.Fatalf("advance 5000 → repay 2000 = %v, want 3000", owes)
	}
	if kindSign["wage_earned"] >= 0 || kindSign["wage_paid"] <= 0 {
		t.Fatal("earning lowers, paying raises what the worker owes")
	}
}
