package audit

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// ActingUserHeader carries a claim the operator signed. A name the agent puts
// in a request body is not this claim and is never recorded as the acting user.
const ActingUserHeader = "X-VaultRun-Acting-User"

const actingUserMaxAge = 24 * time.Hour

type actingUserKey struct{}

// WithActingUser stores a verified acting user on the request context.
func WithActingUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, actingUserKey{}, user)
}

// ActingUser returns the verified acting user, or "" when the request had none.
func ActingUser(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	user, _ := ctx.Value(actingUserKey{}).(string)
	return user
}

// SignActingUser returns a claim for user, valid until exp.
// Format: v1.<base64url user>.<unix expiry>.<hex HMAC-SHA256>.
func SignActingUser(secret, user string, exp time.Time) (string, error) {
	user = strings.TrimSpace(user)
	if secret == "" {
		return "", errors.New("acting user secret is empty")
	}
	if err := validActingUser(user); err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString([]byte(user))
	expUnix := exp.UTC().Unix()
	mac := actingMAC(secret, user, expUnix)
	return fmt.Sprintf("v1.%s.%d.%s", enc, expUnix, mac), nil
}

// VerifyActingUser checks a claim and returns the user it names.
func VerifyActingUser(secret, claim string, now time.Time) (string, error) {
	if secret == "" {
		return "", errors.New("acting user secret is not configured")
	}
	parts := strings.Split(claim, ".")
	if len(parts) != 4 || parts[0] != "v1" {
		return "", errors.New("acting user claim is malformed")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("acting user claim is malformed")
	}
	user := string(raw)
	if err := validActingUser(user); err != nil {
		return "", err
	}
	expUnix, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return "", errors.New("acting user claim is malformed")
	}
	want := actingMAC(secret, user, expUnix)
	if subtle.ConstantTimeCompare([]byte(want), []byte(parts[3])) != 1 {
		return "", errors.New("acting user claim signature does not match")
	}
	exp := time.Unix(expUnix, 0).UTC()
	now = now.UTC()
	if !exp.After(now) {
		return "", errors.New("acting user claim has expired")
	}
	if exp.After(now.Add(actingUserMaxAge)) {
		return "", errors.New("acting user claim lasts longer than 24 hours")
	}
	return user, nil
}

func actingMAC(secret, user string, expUnix int64) string {
	h := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(h, "v1\n%s\n%d", user, expUnix)
	return hex.EncodeToString(h.Sum(nil))
}

func validActingUser(user string) error {
	if user == "" || len(user) > 200 {
		return errors.New("acting user must be 1 to 200 characters")
	}
	for _, r := range user {
		if r < 32 || r == 127 || unicode.IsControl(r) {
			return errors.New("acting user contains a control character")
		}
	}
	return nil
}
