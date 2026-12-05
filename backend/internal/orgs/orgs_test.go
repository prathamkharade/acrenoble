package orgs

import "testing"

func TestUsername(t *testing.T) {
	got, err := Username("GreenAcre", " Ravi_2 ")
	if err != nil || got != "greenacre.ravi_2" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, bad := range []string{"", "a", "2ravi", "ra.vi", "ravi kumar", "रवि"} {
		if _, err := Username("greenacre", bad); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	if len(tempPassword()) < 12 {
		t.Fatal("temporary password too short")
	}
}
