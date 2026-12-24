package approvals

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDigestChangesWithArgs(t *testing.T) {
	id := uuid.MustParse("6f1c2a1e-0000-4000-8000-000000000001")
	a := Digest(id, "claim-1", "pay out", json.RawMessage(`{"amount":100}`))
	b := Digest(id, "claim-1", "pay out", json.RawMessage(`{"amount":200}`))
	if a == b {
		t.Fatal("different args must not share a digest")
	}
	if a != Digest(id, "claim-1", "pay out", json.RawMessage(`{"amount":100}`)) {
		t.Fatal("same step must keep its digest")
	}
}

func TestCheckToken(t *testing.T) {
	token, hash, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().UTC().Add(time.Minute)
	a := &Approval{Status: StatusPending, TokenHash: hash, TokenExpiresAt: &exp}
	if err := CheckToken(a, token); err != nil {
		t.Fatalf("good token: %v", err)
	}
	if err := CheckToken(a, "nope"); err == nil {
		t.Fatal("wrong token accepted")
	}
	past := time.Now().UTC().Add(-time.Minute)
	a.TokenExpiresAt = &past
	if err := CheckToken(a, token); err == nil {
		t.Fatal("expired token accepted")
	}
}
