package audit

import (
	"testing"
	"time"
)

func TestActingUserClaimRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	claim, err := SignActingUser("secret", "ada@example.test", now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	user, err := VerifyActingUser("secret", claim, now)
	if err != nil || user != "ada@example.test" {
		t.Fatalf("got %q %v", user, err)
	}
	if _, err := VerifyActingUser("other", claim, now); err == nil {
		t.Fatal("accepted a claim signed with another secret")
	}
	if _, err := VerifyActingUser("secret", claim, now.Add(2*time.Hour)); err == nil {
		t.Fatal("accepted an expired claim")
	}
	if _, err := SignActingUser("secret", "ada\nexample", now.Add(time.Hour)); err == nil {
		t.Fatal("signed a user with a newline")
	}
}

func TestActingUserRejectsALongLivedClaim(t *testing.T) {
	now := time.Date(2026, 12, 24, 15, 0, 0, 0, time.UTC)
	claim, err := SignActingUser("secret", "ada", now.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyActingUser("secret", claim, now); err == nil {
		t.Fatal("accepted a claim that lasts longer than a day")
	}
}
