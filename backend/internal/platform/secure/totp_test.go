package secure

import (
	"encoding/base32"
	"testing"
	"time"
)

// RFC 6238 Appendix B (SHA1, secret "12345678901234567890"), truncated to 6 digits.
func TestTOTPRFCVectors(t *testing.T) {
	secret := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte("12345678901234567890"))
	cases := map[int64]string{59: "287082", 1111111109: "081804", 1234567890: "005924", 2000000000: "279037"}
	for ts, want := range cases {
		got, err := TOTPCode(secret, ts/30)
		if err != nil || got != want {
			t.Fatalf("t=%d: got %q err %v, want %q", ts, got, err, want)
		}
	}
}

func TestVerifyTOTPWindow(t *testing.T) {
	s := NewTOTPSecret()
	now := time.Unix(1_700_000_000, 0)
	prev, _ := TOTPCode(s, now.Unix()/30-1)
	if _, ok := VerifyTOTP(s, prev, now); !ok {
		t.Fatal("previous step must be accepted")
	}
	old, _ := TOTPCode(s, now.Unix()/30-3)
	if _, ok := VerifyTOTP(s, old, now); ok {
		t.Fatal("old code must be rejected")
	}
	if _, ok := VerifyTOTP(s, "12345", now); ok {
		t.Fatal("short code must be rejected")
	}
}
