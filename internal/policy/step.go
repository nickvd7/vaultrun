package policy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// StepInput describes one business step an agent declares before it acts.
//
// Commands and file paths say *how* an agent works; a step says *what* it is
// doing in the process ("assess claim", "pay out"). A step hook decides from
// the activity and the case history whether this step may happen now, which
// is what an external process model (for example a verified BPMN / Petri net)
// needs to stop out-of-order or prohibited work.
type StepInput struct {
	SessionID uuid.UUID      `json:"session_id"`
	CaseID    string         `json:"case_id"`
	Activity  string         `json:"activity"`
	History   []string       `json:"history"` // activities allowed earlier in this case, oldest first
	Args      map[string]any `json:"args,omitempty"`
	Actor     string         `json:"actor,omitempty"`
	// Nonce is set by WebhookStepHook on signed requests: a fresh random value
	// per request, so two requests never carry the same signature and a
	// receiver can refuse a signature it has seen before.
	Nonce string `json:"nonce,omitempty"`
}

// StepDecision is the outcome of a step evaluation. Details is passed back to
// the caller unchanged (e.g. the activities that would be allowed instead).
//
// ApprovalRequired marks a step that is not allowed *yet*: the policy wants a
// person to approve it first. It only ever accompanies Allowed == false, so a
// caller that ignores it still does not carry the step out. After approval the
// agent declares the same step again and the policy allows it.
type StepDecision struct {
	Allowed          bool            `json:"allowed"`
	ApprovalRequired bool            `json:"approval_required,omitempty"`
	Reason           string          `json:"reason,omitempty"`
	ReasonCode       string          `json:"reason_code,omitempty"`
	Details          json.RawMessage `json:"details,omitempty"`
}

// StepHook is the extension point for step-level (process) policy.
// It is separate from Hook so existing Hook implementations keep working.
type StepHook interface {
	EvalStep(ctx context.Context, in StepInput) StepDecision
}

// AllowAllSteps permits every step. Steps are still recorded and audited.
type AllowAllSteps struct{}

func (AllowAllSteps) EvalStep(_ context.Context, _ StepInput) StepDecision {
	return StepDecision{Allowed: true, ReasonCode: ReasonExplicitAllow}.Annotate()
}

// Webhook signature headers. The signature is
// hex(HMAC-SHA256(secret, timestamp + "." + body)), so a receiver can reject
// replays by checking the timestamp and refusing a signature it has already
// seen (the body carries a random nonce, so every request is unique).
//
// StepResponseSignatureHeader is the receiver's answer signature:
// hex(HMAC-SHA256(secret, "response." + request signature + "." + response
// body)). It binds the decision to this one request, so a recorded "allowed"
// cannot be passed off as the answer to another step.
const (
	StepSignatureHeader         = "X-VaultRun-Signature"
	StepTimestampHeader         = "X-VaultRun-Timestamp"
	StepResponseSignatureHeader = "X-VaultRun-Response-Signature"

	stepWebhookMaxResponse = 64 * 1024
	defaultStepTimeout     = 2 * time.Second
)

// WebhookStepHook asks an HTTP endpoint whether a step may happen.
//
// It is fail-closed: a timeout, a transport error, a non-2xx status or a body
// that is not a decision all deny the step. The endpoint receives StepInput as
// JSON and answers {"allowed": bool, "reason": string, "details": any}, plus
// optionally "approval_required": true with "allowed": false for a step that
// waits for a person's approval.
type WebhookStepHook struct {
	url            string
	secret         []byte
	token          string
	verifyResponse bool
	client         *http.Client
	now            func() time.Time
}

// WebhookOptions are the optional settings of a WebhookStepHook.
type WebhookOptions struct {
	// Secret HMAC-signs each request (X-VaultRun-Signature). Empty = unsigned.
	Secret string
	// Token is sent as "Authorization: Bearer <token>" so the endpoint can use
	// its own API-key authentication. Empty = no Authorization header.
	Token string
	// Timeout per request; zero means the default (2s).
	Timeout time.Duration
	// VerifyResponse denies every step whose answer does not carry a valid
	// StepResponseSignatureHeader. Needs Secret.
	VerifyResponse bool
}

// NewWebhookStepHook validates the URL and returns a hook.
func NewWebhookStepHook(rawURL string, opts WebhookOptions) (*WebhookStepHook, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("step policy url must be an absolute http(s) URL")
	}
	if strings.ContainsAny(opts.Token, "\r\n") {
		return nil, fmt.Errorf("step policy token must not contain line breaks")
	}
	if opts.VerifyResponse && opts.Secret == "" {
		return nil, fmt.Errorf("verifying step policy responses needs a secret")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultStepTimeout
	}
	return &WebhookStepHook{
		url:            u.String(),
		secret:         []byte(opts.Secret),
		token:          opts.Token,
		verifyResponse: opts.VerifyResponse,
		client: &http.Client{
			Timeout: timeout,
			// Never follow redirects: the decision must come from the configured endpoint.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		now: time.Now,
	}, nil
}

// SignStepBody returns the signature a receiver should expect for body at ts.
func SignStepBody(secret []byte, ts string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

// SignStepResponse returns the answer signature a receiver sends for the
// request signed with requestSig.
func SignStepResponse(secret []byte, requestSig string, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("response."))
	mac.Write([]byte(requestSig))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func newNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (w *WebhookStepHook) EvalStep(ctx context.Context, in StepInput) StepDecision {
	if in.History == nil {
		in.History = []string{}
	}
	in.Nonce = ""
	if len(w.secret) > 0 {
		nonce, err := newNonce()
		if err != nil {
			return deny("step policy: no randomness for the request nonce")
		}
		in.Nonce = nonce
	}
	body, err := json.Marshal(in)
	if err != nil {
		return deny("step policy: encode request failed")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.url, bytes.NewReader(body))
	if err != nil {
		return deny("step policy: build request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	if w.token != "" {
		req.Header.Set("Authorization", "Bearer "+w.token)
	}
	var reqSig string
	if len(w.secret) > 0 {
		ts := strconv.FormatInt(w.now().Unix(), 10)
		reqSig = SignStepBody(w.secret, ts, body)
		req.Header.Set(StepTimestampHeader, ts)
		req.Header.Set(StepSignatureHeader, reqSig)
	}

	resp, err := w.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
			return deny("step policy unavailable: timeout")
		}
		return deny("step policy unavailable")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, stepWebhookMaxResponse+1))
	if err != nil {
		return deny("step policy unavailable: read failed")
	}
	if len(raw) > stepWebhookMaxResponse {
		return deny("step policy: response too large")
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return deny(fmt.Sprintf("step policy unavailable: status %d", resp.StatusCode))
	}
	if w.verifyResponse {
		want := SignStepResponse(w.secret, reqSig, raw)
		if !hmac.Equal([]byte(resp.Header.Get(StepResponseSignatureHeader)), []byte(want)) {
			return deny("step policy: answer not signed for this request")
		}
	}

	var out struct {
		Allowed          *bool           `json:"allowed"`
		ApprovalRequired bool            `json:"approval_required"`
		Reason           string          `json:"reason"`
		Details          json.RawMessage `json:"details"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Allowed == nil {
		return deny("step policy: invalid decision")
	}
	d := StepDecision{Allowed: *out.Allowed, Reason: cleanReason(out.Reason)}
	// "Approval required" never turns a step into an allowed one.
	d.ApprovalRequired = out.ApprovalRequired && !d.Allowed
	// Details are stored as jsonb, which cannot hold U+0000: drop them rather
	// than fail the insert. The decision itself still stands.
	if len(out.Details) > 0 && string(out.Details) != "null" && !bytes.Contains(out.Details, []byte(`\u0000`)) {
		d.Details = out.Details
	}
	if !d.Allowed && d.Reason == "" {
		d.Reason = "denied by step policy"
		if d.ApprovalRequired {
			d.Reason = "waiting for approval by a person"
		}
	}
	return d.Annotate()
}

const maxReasonBytes = 500

// cleanReason drops NUL characters (Postgres text cannot store them) and cuts
// the reason to maxReasonBytes on a rune boundary, so it stays valid UTF-8.
func cleanReason(r string) string {
	r = strings.ReplaceAll(r, "\x00", "")
	if len(r) <= maxReasonBytes {
		return r
	}
	cut := maxReasonBytes
	for cut > 0 && !utf8.RuneStart(r[cut]) {
		cut--
	}
	return r[:cut]
}

func deny(reason string) StepDecision {
	return StepDecision{Allowed: false, Reason: reason}.Annotate()
}

func isTimeout(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}

// Approval is a person's decision on a step, as the policy reports it in
// Details["approval"]: which approval, its status, who decided, when and why.
type Approval struct {
	ID        int64  `json:"id"`
	Status    string `json:"status"`
	By        string `json:"by,omitempty"`
	At        string `json:"at,omitempty"`
	Note      string `json:"note,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// approvalStatuses are the statuses ApprovalFromDetails accepts.
var approvalStatuses = map[string]bool{"pending": true, "approved": true, "rejected": true}

// ApprovalFromDetails reads the approval a policy reported in a decision's
// Details, so it can go into the signed audit chain (and so the evidence
// pack): an approved step then carries who approved it, when and with what
// note. Anything else in Details is left out. It returns nil when there is no
// approval or it is malformed; strings are cut to sane lengths.
func ApprovalFromDetails(details json.RawMessage) *Approval {
	if len(details) == 0 {
		return nil
	}
	var d struct {
		Approval *struct {
			ID           json.Number `json:"id"`
			Status       string      `json:"status"`
			By           any         `json:"by"`
			At           any         `json:"at"`
			Note         any         `json:"note"`
			ExpiresAt    any         `json:"expiresAt"`
			ExpiresAtAlt any         `json:"expires_at"`
		} `json:"approval"`
	}
	dec := json.NewDecoder(bytes.NewReader(details))
	dec.UseNumber()
	if dec.Decode(&d) != nil || d.Approval == nil {
		return nil
	}
	id, err := d.Approval.ID.Int64()
	if err != nil || id <= 0 || !approvalStatuses[d.Approval.Status] {
		return nil
	}
	str := func(v any, max int) string {
		s, _ := v.(string)
		return clip(s, max)
	}
	a := &Approval{
		ID:     id,
		Status: d.Approval.Status,
		By:     str(d.Approval.By, 200),
		At:     str(d.Approval.At, 64),
		Note:   str(d.Approval.Note, 500),
	}
	a.ExpiresAt = str(d.Approval.ExpiresAt, 64)
	if a.ExpiresAt == "" {
		a.ExpiresAt = str(d.Approval.ExpiresAtAlt, 64)
	}
	return a
}

// Meta is the approval as audit metadata.
func (a *Approval) Meta() map[string]any {
	m := map[string]any{"id": a.ID, "status": a.Status}
	for k, v := range map[string]string{"by": a.By, "at": a.At, "note": a.Note, "expires_at": a.ExpiresAt} {
		if v != "" {
			m[k] = v
		}
	}
	return m
}

// clip cuts s to at most max bytes without splitting a UTF-8 character.
func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	s = s[:max]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
