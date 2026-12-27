// Package vaultrun provides a Go SDK for the VaultRun API.
package vaultrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// Client is the VaultRun API client.
type Client struct {
	baseURL         string
	apiKey          string
	actingUserClaim string
	httpClient      *http.Client
}

// SetActingUserClaim sends a signed claim on later requests.
// The API records the user only when the claim verifies.
func (c *Client) SetActingUserClaim(claim string) {
	c.actingUserClaim = claim
}

func (c *Client) setAuth(req *http.Request) {
	req.Header.Set("X-API-Key", c.apiKey)
	if c.actingUserClaim != "" {
		req.Header.Set("X-VaultRun-Acting-User", c.actingUserClaim)
	}
}

// New creates a new VaultRun client.
func New(baseURL, apiKey string) *Client {
	return &Client{
		baseURL: baseURL,
		apiKey:  apiKey,
		httpClient: &http.Client{
			Timeout: 120 * time.Second,
		},
	}
}

// Session represents a VaultRun sandbox session.
type Session struct {
	ID             string            `json:"id"`
	Name           *string           `json:"name,omitempty"`
	Image          string            `json:"image"`
	Status         string            `json:"status"`
	ContainerID    *string           `json:"container_id,omitempty"`
	NetworkEnabled bool              `json:"network_enabled"`
	CPULimit       float64           `json:"cpu_limit"`
	MemoryLimitMB  int               `json:"memory_limit_mb"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	Labels         map[string]string `json:"labels,omitempty"`
	CreatedAt      time.Time         `json:"created_at"`
	StoppedAt      *time.Time        `json:"stopped_at,omitempty"`
	AllowedHosts   []string          `json:"allowed_hosts,omitempty"`
}

// Run represents a command execution result.
type Run struct {
	ID              string     `json:"id"`
	SessionID       string     `json:"session_id"`
	Command         string     `json:"command"`
	Args            []string   `json:"args"`
	Status          string     `json:"status"`
	ExitCode        *int       `json:"exit_code,omitempty"`
	Stdout          *string    `json:"stdout,omitempty"`
	Stderr          *string    `json:"stderr,omitempty"`
	DurationMS      *int64     `json:"duration_ms,omitempty"`
	TimeoutSeconds  int        `json:"timeout_seconds"`
	OutputTruncated bool       `json:"output_truncated,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	StartedAt       *time.Time `json:"started_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
}

// File represents a file in a session workspace.
type File struct {
	ID          string    `json:"id"`
	SessionID   string    `json:"session_id"`
	Path        string    `json:"path"`
	SizeBytes   int64     `json:"size_bytes"`
	ContentType string    `json:"content_type"`
	Symlink     bool      `json:"symlink,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// CreateSessionOptions configures a new session.
type CreateSessionOptions struct {
	Name           string
	Image          string
	NetworkEnabled bool
	CPULimit       float64
	MemoryLimitMB  int
	TimeoutSeconds int
	Labels         map[string]string
	// AllowedHosts limits outbound traffic to these hostnames or CIDRs. It needs
	// NetworkEnabled; the API rejects the combination otherwise.
	AllowedHosts []string
}

// CreateSession creates a new sandbox session.
func (c *Client) CreateSession(ctx context.Context, opts CreateSessionOptions) (*Session, error) {
	body := map[string]interface{}{
		"image":           opts.Image,
		"network_enabled": opts.NetworkEnabled,
		"cpu_limit":       opts.CPULimit,
		"memory_limit_mb": opts.MemoryLimitMB,
		"timeout_seconds": opts.TimeoutSeconds,
	}
	if opts.Name != "" {
		body["name"] = opts.Name
	}
	if opts.Image == "" {
		body["image"] = "python:3.12-slim"
	}
	if len(opts.Labels) > 0 {
		body["labels"] = opts.Labels
	}
	if len(opts.AllowedHosts) > 0 {
		body["allowed_hosts"] = opts.AllowedHosts
	}

	var s Session
	if err := c.do(ctx, "POST", "/api/v1/sessions", body, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// Whoami is what the current API key may do. Secrets lists names, never values.
type Whoami struct {
	Actor   string `json:"actor"`
	Master  bool   `json:"master"`
	Secrets struct {
		Unrestricted bool     `json:"unrestricted"`
		Allowed      []string `json:"allowed"`
	} `json:"secrets"`
}

// Whoami reports the caller's identity and secret allowlist.
func (c *Client) Whoami(ctx context.Context) (*Whoami, error) {
	var w Whoami
	if err := c.do(ctx, "GET", "/api/v1/whoami", nil, &w); err != nil {
		return nil, err
	}
	return &w, nil
}

// GetSession retrieves a session by ID.
func (c *Client) GetSession(ctx context.Context, sessionID string) (*Session, error) {
	var s Session
	if err := c.do(ctx, "GET", "/api/v1/sessions/"+sessionID, nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// ListSessionsOptions filters the session list.
type ListSessionsOptions struct {
	// LabelKey and LabelValue filter by a specific label (both must be set).
	LabelKey   string
	LabelValue string
}

// ListSessions returns active sessions visible to the authenticated caller.
func (c *Client) ListSessions(ctx context.Context, opts ...ListSessionsOptions) ([]*Session, error) {
	path := "/api/v1/sessions"
	if len(opts) > 0 && opts[0].LabelKey != "" {
		q := url.Values{}
		q.Set("label", opts[0].LabelKey+":"+opts[0].LabelValue)
		path += "?" + q.Encode()
	}
	var result struct {
		Sessions []*Session `json:"sessions"`
	}
	if err := c.do(ctx, "GET", path, nil, &result); err != nil {
		return nil, err
	}
	return result.Sessions, nil
}

// DeleteSession stops and removes a session.
func (c *Client) DeleteSession(ctx context.Context, sessionID string) error {
	return c.do(ctx, "DELETE", "/api/v1/sessions/"+sessionID, nil, nil)
}

// UpdateSessionLabels replaces the label set on a session.
// Pass an empty map to clear all labels.
func (c *Client) UpdateSessionLabels(ctx context.Context, sessionID string, labels map[string]string) error {
	if labels == nil {
		labels = map[string]string{}
	}
	return c.do(ctx, "PATCH", "/api/v1/sessions/"+sessionID+"/labels",
		map[string]interface{}{"labels": labels}, nil)
}

// StepTicket spends one unused allowed business step on a run, file write or fetch.
type StepTicket struct {
	StepID   string
	CaseID   string
	StepArgs map[string]any
}

type stepTicketKey struct{}

// WithStepTicket attaches a step ticket to ctx for UploadFile.
func WithStepTicket(ctx context.Context, t StepTicket) context.Context {
	return context.WithValue(ctx, stepTicketKey{}, t)
}

// StepTicketFromContext returns the ticket previously attached with WithStepTicket.
func StepTicketFromContext(ctx context.Context) StepTicket {
	return ticketFromContext(ctx)
}

func ticketFromContext(ctx context.Context) StepTicket {
	t, _ := ctx.Value(stepTicketKey{}).(StepTicket)
	return t
}

func (t StepTicket) apply(body map[string]interface{}) {
	if t.StepID != "" {
		body["step_id"] = t.StepID
	}
	if t.CaseID != "" {
		body["case_id"] = t.CaseID
	}
	if t.StepArgs != nil {
		body["step_args"] = t.StepArgs
	}
}

// RunOptions configures a command execution.
type RunOptions struct {
	Command        string
	Args           []string
	Env            map[string]string
	WorkingDir     string
	TimeoutSeconds int
	// Secrets names secrets to inject as environment variables; the API key
	// must be allowed to use them.
	Secrets []string
	StepTicket
}

// Run executes a command inside a session and waits for the result.
func (c *Client) Run(ctx context.Context, sessionID string, opts RunOptions) (*Run, error) {
	body := map[string]interface{}{
		"command":         opts.Command,
		"args":            opts.Args,
		"timeout_seconds": opts.TimeoutSeconds,
	}
	if opts.Env != nil {
		body["env"] = opts.Env
	}
	if opts.WorkingDir != "" {
		body["working_dir"] = opts.WorkingDir
	}
	if len(opts.Secrets) > 0 {
		body["secrets"] = opts.Secrets
	}
	opts.StepTicket.apply(body)

	var r Run
	if err := c.do(ctx, "POST", "/api/v1/sessions/"+sessionID+"/run", body, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// AsyncRunResult is returned by RunAsync — contains the pending run's ID.
type AsyncRunResult struct {
	RunID   string `json:"run_id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// AsyncRunOptions extends RunOptions with an optional webhook callback URL.
type AsyncRunOptions struct {
	RunOptions
	// CallbackURL receives an HTTP POST with the completed Run when the job finishes.
	CallbackURL string
}

// RunAsync submits a command for non-blocking execution. It returns immediately
// with the pending run's ID. Poll GetRun to check for completion, or supply a
// CallbackURL to receive a webhook when done.
func (c *Client) RunAsync(ctx context.Context, sessionID string, opts AsyncRunOptions) (*AsyncRunResult, error) {
	body := map[string]interface{}{
		"command":         opts.Command,
		"args":            opts.Args,
		"timeout_seconds": opts.TimeoutSeconds,
	}
	if opts.Env != nil {
		body["env"] = opts.Env
	}
	if opts.WorkingDir != "" {
		body["working_dir"] = opts.WorkingDir
	}
	if len(opts.Secrets) > 0 {
		body["secrets"] = opts.Secrets
	}
	opts.StepTicket.apply(body)
	if opts.CallbackURL != "" {
		body["callback_url"] = opts.CallbackURL
	}

	var result AsyncRunResult
	if err := c.do(ctx, "POST", "/api/v1/sessions/"+sessionID+"/run/async", body, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetRun retrieves a run by ID.
func (c *Client) GetRun(ctx context.Context, runID string) (*Run, error) {
	var r Run
	if err := c.do(ctx, "GET", "/api/v1/runs/"+runID, nil, &r); err != nil {
		return nil, err
	}
	return &r, nil
}

// ListRuns returns all runs for a session.
func (c *Client) ListRuns(ctx context.Context, sessionID string) ([]*Run, error) {
	var result struct {
		Runs []*Run `json:"runs"`
	}
	if err := c.do(ctx, "GET", "/api/v1/sessions/"+sessionID+"/runs", nil, &result); err != nil {
		return nil, err
	}
	return result.Runs, nil
}

// UploadFile uploads a file to a session workspace.
func (c *Client) UploadFile(ctx context.Context, sessionID, remotePath string, content io.Reader) (*File, error) {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)

	errCh := make(chan error, 1)
	go func() {
		defer pw.Close()
		defer mw.Close()

		if err := mw.WriteField("path", remotePath); err != nil {
			errCh <- err
			return
		}
		if t := ticketFromContext(ctx); t.StepID != "" || t.CaseID != "" || t.StepArgs != nil {
			if t.StepID != "" {
				_ = mw.WriteField("step_id", t.StepID)
			}
			if t.CaseID != "" {
				_ = mw.WriteField("case_id", t.CaseID)
			}
			if t.StepArgs != nil {
				if b, err := json.Marshal(t.StepArgs); err == nil {
					_ = mw.WriteField("step_args", string(b))
				}
			}
		}

		fw, err := mw.CreateFormFile("file", filepath.Base(remotePath))
		if err != nil {
			errCh <- err
			return
		}

		if _, err := io.Copy(fw, content); err != nil {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	req, err := http.NewRequestWithContext(ctx, "POST", c.baseURL+"/api/v1/sessions/"+sessionID+"/files", pr)
	if err != nil {
		return nil, err
	}
	c.setAuth(req)
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if err := <-errCh; err != nil {
		return nil, err
	}

	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("upload failed (%d): %s", resp.StatusCode, string(respBody))
	}

	var f File
	if err := json.Unmarshal(respBody, &f); err != nil {
		return nil, err
	}
	return &f, nil
}

// DownloadFile downloads a single file from a session workspace.
func (c *Client) DownloadFile(ctx context.Context, sessionID, remotePath string) (io.ReadCloser, error) {
	// Strip leading slash so the URL path doesn't double-slash
	clean := strings.TrimPrefix(remotePath, "/")
	req, err := http.NewRequestWithContext(ctx, "GET",
		c.baseURL+"/api/v1/sessions/"+sessionID+"/files/"+clean, nil)
	if err != nil {
		return nil, err
	}
	c.setAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("download failed (%d): %s", resp.StatusCode, string(body))
	}

	return resp.Body, nil
}

// ExportEvidence downloads the session's signed evidence pack, as written to
// a file for `vaultrun evidence verify`. The server needs EVIDENCE_SIGNING_KEY.
func (c *Client) ExportEvidence(ctx context.Context, sessionID string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET",
		c.baseURL+"/api/v1/sessions/"+sessionID+"/evidence", nil)
	if err != nil {
		return nil, err
	}
	c.setAuth(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("evidence export failed (%d): %s", resp.StatusCode, string(body))
	}
	return body, nil
}

// DownloadWorkspace downloads the entire workspace as a ZIP archive.
// The caller is responsible for closing the returned ReadCloser.
func (c *Client) DownloadWorkspace(ctx context.Context, sessionID string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET",
		c.baseURL+"/api/v1/sessions/"+sessionID+"/workspace.zip", nil)
	if err != nil {
		return nil, err
	}
	c.setAuth(req)

	// Use a client without timeout for potentially large archives.
	noTimeoutClient := *c.httpClient
	noTimeoutClient.Timeout = 0
	resp, err := noTimeoutClient.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, fmt.Errorf("workspace download failed (%d): %s", resp.StatusCode, string(body))
	}

	return resp.Body, nil
}

// ListFiles returns all files in a session workspace.
func (c *Client) ListFiles(ctx context.Context, sessionID string) ([]*File, error) {
	var result struct {
		Files []*File `json:"files"`
	}
	if err := c.do(ctx, "GET", "/api/v1/sessions/"+sessionID+"/files", nil, &result); err != nil {
		return nil, err
	}
	return result.Files, nil
}

// DeleteFile removes a file from a session workspace.
func (c *Client) DeleteFile(ctx context.Context, sessionID, remotePath string) error {
	clean := strings.TrimPrefix(remotePath, "/")
	path := "/api/v1/sessions/" + sessionID + "/files/" + clean
	if t := ticketFromContext(ctx); t.StepID != "" {
		q := url.Values{}
		q.Set("step_id", t.StepID)
		if t.CaseID != "" {
			q.Set("case_id", t.CaseID)
		}
		if t.StepArgs != nil {
			if b, err := json.Marshal(t.StepArgs); err == nil {
				q.Set("step_args", string(b))
			}
		}
		path += "?" + q.Encode()
	}
	return c.do(ctx, "DELETE", path, nil, nil)
}

// FetchOptions is an outbound HTTP call made by the API. The credential named
// in Secret is attached by the API and never returned.
type FetchOptions struct {
	Method       string
	URL          string
	Headers      map[string]string
	Body         string
	Secret       string
	SecretHeader string
	SecretPrefix string
	StepTicket
}

// FetchResult is the upstream response with secret values redacted.
type FetchResult struct {
	Status    int               `json:"status"`
	Headers   map[string]string `json:"headers"`
	Body      string            `json:"body"`
	Truncated bool              `json:"truncated"`
}

// Fetch asks the API to call URL. Requires the host in the session allowed_hosts.
func (c *Client) Fetch(ctx context.Context, sessionID string, opts FetchOptions) (*FetchResult, error) {
	body := map[string]interface{}{
		"url":    opts.URL,
		"method": opts.Method,
		"body":   opts.Body,
	}
	if opts.Headers != nil {
		body["headers"] = opts.Headers
	}
	if opts.Secret != "" {
		body["secret"] = opts.Secret
	}
	if opts.SecretHeader != "" {
		body["secret_header"] = opts.SecretHeader
	}
	if opts.SecretPrefix != "" {
		body["secret_prefix"] = opts.SecretPrefix
	}
	opts.StepTicket.apply(body)
	var out FetchResult
	if err := c.do(ctx, "POST", "/api/v1/sessions/"+sessionID+"/fetch", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UseStep spends an unused allowed step on a named effect.
func (c *Client) UseStep(ctx context.Context, sessionID string, ticket StepTicket, effect string) error {
	body := map[string]interface{}{"effect": effect}
	ticket.apply(body)
	return c.do(ctx, "POST", "/api/v1/sessions/"+sessionID+"/steps/use", body, nil)
}

// ErrStepsUnsupported means the server has no steps endpoint (older VaultRun).
var ErrStepsUnsupported = errors.New("steps endpoint not available")

// DeclareStepOptions names the business step an agent is about to take.
type DeclareStepOptions struct {
	Activity string
	CaseID   string
	Args     map[string]any
}

// Step is one declared business step and its policy decision.
type Step struct {
	ID               string          `json:"id"`
	SessionID        string          `json:"session_id"`
	CaseID           string          `json:"case_id"`
	Seq              int             `json:"seq"`
	Activity         string          `json:"activity"`
	Args             json.RawMessage `json:"args,omitempty"`
	Allowed          bool            `json:"allowed"`
	ApprovalRequired bool            `json:"approval_required,omitempty"`
	Reason           string          `json:"reason,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UsedAt           *time.Time      `json:"used_at,omitempty"`
	UsedEffect       string          `json:"used_effect,omitempty"`
	UsedBy           string          `json:"used_by,omitempty"`
}

// DeclareStepResult is the policy decision for a declared step.
type DeclareStepResult struct {
	Allowed           bool     `json:"allowed"`
	ApprovalRequired  bool     `json:"approval_required"`
	Status            string   `json:"status"`
	Step              *Step    `json:"step"`
	CaseID            string   `json:"case_id"`
	History           []string `json:"history"`
	Reason            string   `json:"reason,omitempty"`
	ReasonCode        string   `json:"reason_code,omitempty"`
	ApprovalID        string   `json:"approval_id,omitempty"`
}

// DeclareStep asks the step policy whether activity may happen now.
// A denied or approval-required decision returns a result with Allowed=false
// and a nil error (matching the API's 403 policy response). A missing steps
// endpoint returns ErrStepsUnsupported so callers can degrade gracefully.
func (c *Client) DeclareStep(ctx context.Context, sessionID string, opts DeclareStepOptions) (*DeclareStepResult, error) {
	body := map[string]interface{}{"activity": opts.Activity}
	if opts.CaseID != "" {
		body["case_id"] = opts.CaseID
	}
	if opts.Args != nil {
		body["args"] = opts.Args
	}

	raw, status, err := c.doRaw(ctx, "POST", "/api/v1/sessions/"+sessionID+"/steps", body)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, ErrStepsUnsupported
	}

	var out DeclareStepResult
	if err := json.Unmarshal(raw, &out); err != nil {
		if status >= 400 {
			return nil, fmt.Errorf("api error %d: %s", status, strings.TrimSpace(string(raw)))
		}
		return nil, fmt.Errorf("decode declare step: %w", err)
	}
	// 403 with an "allowed" field is a policy decision, not a transport error.
	if status >= 400 && status != http.StatusForbidden {
		if out.Reason != "" {
			return nil, fmt.Errorf("api error %d: %s", status, out.Reason)
		}
		return nil, fmt.Errorf("api error %d: %s", status, strings.TrimSpace(string(raw)))
	}
	if status == http.StatusForbidden && out.Step == nil && !out.ApprovalRequired {
		// Genuine error body without a step record (e.g. {"error":"..."}).
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errBody) == nil && errBody.Error != "" && out.Status == "" {
			return nil, fmt.Errorf("api error %d: %s", status, errBody.Error)
		}
	}
	return &out, nil
}

// Snapshot represents a compressed workspace archive.
type Snapshot struct {
	ID        string    `json:"id"`
	SessionID string    `json:"session_id"`
	Name      string    `json:"name"`
	CreatedBy string    `json:"created_by"`
	SizeBytes int64     `json:"size_bytes"`
	CreatedAt time.Time `json:"created_at"`
}

// SharedArtifact represents a file promoted to the shared artifact registry.
type SharedArtifact struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	SizeBytes   int64     `json:"size_bytes"`
	ContentType string    `json:"content_type"`
	CreatedBy   string    `json:"created_by"`
	SessionID   *string   `json:"session_id,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// CreateSnapshot creates a snapshot archive of a session's workspace.
func (c *Client) CreateSnapshot(ctx context.Context, sessionID, name string) (*Snapshot, error) {
	var s Snapshot
	if err := c.do(ctx, "POST", "/api/v1/sessions/"+sessionID+"/snapshots",
		map[string]string{"name": name}, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// ListSnapshots lists all snapshots for a session.
func (c *Client) ListSnapshots(ctx context.Context, sessionID string) ([]*Snapshot, error) {
	var result struct {
		Snapshots []*Snapshot `json:"snapshots"`
	}
	if err := c.do(ctx, "GET", "/api/v1/sessions/"+sessionID+"/snapshots", nil, &result); err != nil {
		return nil, err
	}
	return result.Snapshots, nil
}

// DownloadSnapshot streams a snapshot archive and returns the raw bytes.
func (c *Client) DownloadSnapshot(ctx context.Context, snapshotID string) ([]byte, error) {
	return c.download(ctx, "/api/v1/snapshots/"+snapshotID+"/download")
}

// DeleteSnapshot deletes a snapshot.
func (c *Client) DeleteSnapshot(ctx context.Context, snapshotID string) error {
	return c.do(ctx, "DELETE", "/api/v1/snapshots/"+snapshotID, nil, nil)
}

// PromoteArtifact promotes a session file to the shared artifact registry.
// path is the file path inside the session workspace.
func (c *Client) PromoteArtifact(ctx context.Context, sessionID, path string, name ...string) (*SharedArtifact, error) {
	body := map[string]interface{}{"path": path}
	if len(name) > 0 && name[0] != "" {
		body["name"] = name[0]
	}
	var a SharedArtifact
	if err := c.do(ctx, "POST", "/api/v1/sessions/"+sessionID+"/artifacts", body, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// ListArtifacts returns shared artifacts visible to the caller.
func (c *Client) ListArtifacts(ctx context.Context) ([]*SharedArtifact, error) {
	var result struct {
		Artifacts []*SharedArtifact `json:"artifacts"`
	}
	if err := c.do(ctx, "GET", "/api/v1/artifacts", nil, &result); err != nil {
		return nil, err
	}
	return result.Artifacts, nil
}

// DownloadArtifact streams an artifact file and returns the raw bytes.
func (c *Client) DownloadArtifact(ctx context.Context, artifactID string) ([]byte, error) {
	return c.download(ctx, "/api/v1/artifacts/"+artifactID+"/download")
}

// DeleteArtifact deletes a shared artifact.
func (c *Client) DeleteArtifact(ctx context.Context, artifactID string) error {
	return c.do(ctx, "DELETE", "/api/v1/artifacts/"+artifactID, nil, nil)
}

// APIKey represents a VaultRun API key (plaintext is never returned after creation).
type APIKey struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Active     bool       `json:"active"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

// CreatedKey is returned once on key creation — it includes the plaintext key.
type CreatedKey struct {
	APIKey
	Key string `json:"key"`
}

// ListKeys returns all API keys.
func (c *Client) ListKeys(ctx context.Context) ([]*APIKey, error) {
	var result struct {
		APIKeys []*APIKey `json:"api_keys"`
	}
	if err := c.do(ctx, "GET", "/api/v1/keys", nil, &result); err != nil {
		return nil, err
	}
	return result.APIKeys, nil
}

// CreateKeyOptions configures a new API key.
type CreateKeyOptions struct {
	Name      string
	ExpiresAt *time.Time // nil means no expiry
}

// CreateKey creates a new API key. The plaintext key is returned in
// CreatedKey.Key and will never be retrievable again.
func (c *Client) CreateKey(ctx context.Context, opts CreateKeyOptions) (*CreatedKey, error) {
	body := map[string]interface{}{"name": opts.Name}
	if opts.ExpiresAt != nil {
		body["expires_at"] = opts.ExpiresAt.UTC().Format(time.RFC3339)
	}
	var k CreatedKey
	if err := c.do(ctx, "POST", "/api/v1/keys", body, &k); err != nil {
		return nil, err
	}
	return &k, nil
}

// RevokeKey deactivates an API key by ID.
func (c *Client) RevokeKey(ctx context.Context, keyID string) error {
	return c.do(ctx, "DELETE", "/api/v1/keys/"+keyID, nil, nil)
}

// AuditLog is a single entry in the audit trail.
type AuditLog struct {
	ID        string    `json:"id"`
	Actor     string    `json:"actor"`
	SessionID *string   `json:"session_id,omitempty"`
	RunID     *string   `json:"run_id,omitempty"`
	Action    string    `json:"action"`
	Metadata  any       `json:"metadata,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// ListAuditLogsOptions filters the audit log query.
type ListAuditLogsOptions struct {
	// SessionID restricts entries to a single session.
	// Non-master callers may only query sessions they own.
	SessionID string
	Limit     int // 0 uses the server default (50)
	Offset    int
}

// ListAuditLogs returns audit log entries for the current actor.
// Master key holders receive all actors' entries; regular keys receive only
// their own. Use opts.SessionID to narrow results to a specific session.
func (c *Client) ListAuditLogs(ctx context.Context, opts ...ListAuditLogsOptions) ([]*AuditLog, error) {
	path := "/api/v1/audit"
	if len(opts) > 0 {
		o := opts[0]
		q := url.Values{}
		if o.SessionID != "" {
			q.Set("session_id", o.SessionID)
		}
		if o.Limit > 0 {
			q.Set("limit", fmt.Sprintf("%d", o.Limit))
		}
		if o.Offset > 0 {
			q.Set("offset", fmt.Sprintf("%d", o.Offset))
		}
		if len(q) > 0 {
			path += "?" + q.Encode()
		}
	}
	var result struct {
		AuditLogs []*AuditLog `json:"audit_logs"`
	}
	if err := c.do(ctx, "GET", path, nil, &result); err != nil {
		return nil, err
	}
	return result.AuditLogs, nil
}

// ─── Organizations ────────────────────────────────────────────────────────────

// Organization represents a VaultRun team/org.
type Organization struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// OrgMember represents a principal's membership in an org.
type OrgMember struct {
	OrgID     string    `json:"org_id"`
	Principal string    `json:"principal"`
	Role      string    `json:"role"` // "viewer" | "executor" | "admin" | "auditor"
	CreatedAt time.Time `json:"created_at"`
}

// CreateOrg creates a new organization. Slug is auto-generated from name if
// omitted. Requires master key.
func (c *Client) CreateOrg(ctx context.Context, name, slug string) (*Organization, error) {
	body := map[string]string{"name": name}
	if slug != "" {
		body["slug"] = slug
	}
	var org Organization
	if err := c.do(ctx, "POST", "/api/v1/orgs", body, &org); err != nil {
		return nil, err
	}
	return &org, nil
}

// ListOrgs returns all organizations. Requires master key.
func (c *Client) ListOrgs(ctx context.Context) ([]*Organization, error) {
	var result struct {
		Orgs []*Organization `json:"orgs"`
	}
	if err := c.do(ctx, "GET", "/api/v1/orgs", nil, &result); err != nil {
		return nil, err
	}
	return result.Orgs, nil
}

// GetOrg fetches a single org by ID. Accessible to org members.
func (c *Client) GetOrg(ctx context.Context, orgID string) (*Organization, error) {
	var org Organization
	if err := c.do(ctx, "GET", "/api/v1/orgs/"+orgID, nil, &org); err != nil {
		return nil, err
	}
	return &org, nil
}

// DeleteOrg deletes an org and all its members. Requires master key.
func (c *Client) DeleteOrg(ctx context.Context, orgID string) error {
	return c.do(ctx, "DELETE", "/api/v1/orgs/"+orgID, nil, nil)
}

// AddOrgMember adds (or updates) a member in an org. Role must be one of
// "viewer", "executor", "admin", or "auditor". Requires master key or org admin.
func (c *Client) AddOrgMember(ctx context.Context, orgID, principal, role string) (*OrgMember, error) {
	body := map[string]string{"principal": principal, "role": role}
	var m OrgMember
	if err := c.do(ctx, "POST", "/api/v1/orgs/"+orgID+"/members", body, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ListOrgMembers lists all members of an org. Accessible to org members.
func (c *Client) ListOrgMembers(ctx context.Context, orgID string) ([]*OrgMember, error) {
	var result struct {
		Members []*OrgMember `json:"members"`
	}
	if err := c.do(ctx, "GET", "/api/v1/orgs/"+orgID+"/members", nil, &result); err != nil {
		return nil, err
	}
	return result.Members, nil
}

// RemoveOrgMember removes a principal from an org. Requires master key or org admin.
func (c *Client) RemoveOrgMember(ctx context.Context, orgID, principal string) error {
	return c.do(ctx, "DELETE", "/api/v1/orgs/"+orgID+"/members/"+principal, nil, nil)
}

// ListOrgSessions returns active sessions belonging to the org.
// The caller must be an org member; results are filtered by the server.
func (c *Client) ListOrgSessions(ctx context.Context, orgID string) ([]*Session, error) {
	var result struct {
		Sessions []*Session `json:"sessions"`
	}
	if err := c.do(ctx, "GET", "/api/v1/orgs/"+orgID+"/sessions", nil, &result); err != nil {
		return nil, err
	}
	return result.Sessions, nil
}

// Image represents a Docker image available on the host.
type Image struct {
	ID        string   `json:"id"`
	Tags      []string `json:"tags"`
	SizeBytes int64    `json:"size_bytes"`
	CreatedAt string   `json:"created_at"`
}

// SessionStats holds live resource usage for a running session.
type SessionStats struct {
	SessionID     string  `json:"session_id"`
	CPUPercent    float64 `json:"cpu_percent"`
	MemoryUsageMB float64 `json:"memory_usage_mb"`
	MemoryLimitMB int     `json:"memory_limit_mb"`
	PIDs          int     `json:"pids"`
}

// PullStatus is returned after requesting an image pull.
type PullStatus struct {
	Image   string `json:"image"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// GetSessionStats returns live CPU/memory usage for the given session.
func (c *Client) GetSessionStats(ctx context.Context, sessionID string) (*SessionStats, error) {
	var stats SessionStats
	if err := c.do(ctx, "GET", "/api/v1/sessions/"+sessionID+"/stats", nil, &stats); err != nil {
		return nil, err
	}
	return &stats, nil
}

// GetSessionLogs returns the last n lines of container logs for the session.
// Pass 0 to use the server default.
func (c *Client) GetSessionLogs(ctx context.Context, sessionID string, tail int) (string, error) {
	path := "/api/v1/sessions/" + sessionID + "/logs"
	if tail > 0 {
		path += fmt.Sprintf("?tail=%d", tail)
	}
	data, err := c.download(ctx, path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ListImages returns Docker images available on the host.
func (c *Client) ListImages(ctx context.Context) ([]*Image, error) {
	var result struct {
		Images []*Image `json:"images"`
	}
	if err := c.do(ctx, "GET", "/api/v1/images", nil, &result); err != nil {
		return nil, err
	}
	return result.Images, nil
}

// PullImage requests the host to pull the named Docker image.
func (c *Client) PullImage(ctx context.Context, image string) (*PullStatus, error) {
	var status PullStatus
	if err := c.do(ctx, "POST", "/api/v1/images/pull", map[string]string{"image": image}, &status); err != nil {
		return nil, err
	}
	return &status, nil
}

// StreamEvent is a single SSE event from the run/stream endpoint.
type StreamEvent struct {
	Type       string `json:"type"`        // "stdout", "stderr", or "done"
	Data       string `json:"data"`        // populated for stdout/stderr
	RunID      string `json:"run_id"`      // populated in done
	Status     string `json:"status"`      // populated in done
	ExitCode   *int   `json:"exit_code"`   // populated in done
	DurationMS *int64 `json:"duration_ms"` // populated in done
	Error      string `json:"error"`       // populated on error
}

// Stream executes a command via SSE, writing stdout/stderr chunks to the
// provided writers as they arrive. Returns the final StreamEvent (type="done").
// Pass nil for stdout or stderr to discard that stream.
func (c *Client) Stream(ctx context.Context, sessionID string, opts RunOptions, stdout, stderr io.Writer) (*StreamEvent, error) {
	body := map[string]interface{}{
		"command":         opts.Command,
		"args":            opts.Args,
		"timeout_seconds": opts.TimeoutSeconds,
	}
	if opts.Env != nil {
		body["env"] = opts.Env
	}
	if opts.WorkingDir != "" {
		body["working_dir"] = opts.WorkingDir
	}
	if len(opts.Secrets) > 0 {
		body["secrets"] = opts.Secrets
	}

	b, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, "POST",
		c.baseURL+"/api/v1/sessions/"+sessionID+"/run/stream", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	c.setAuth(req)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")

	// Use a longer timeout for streaming — the caller controls cancellation via ctx.
	streamClient := *c.httpClient
	streamClient.Timeout = 0
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body2, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("stream error %d: %s", resp.StatusCode, string(body2))
	}

	// Read SSE lines: "data: <json>\n\n"
	buf := make([]byte, 0, 4096)
	chunk := make([]byte, 512)
	for {
		n, readErr := resp.Body.Read(chunk)
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			// Process all complete lines
			for {
				nl := bytes.IndexByte(buf, '\n')
				if nl < 0 {
					break
				}
				line := buf[:nl]
				buf = buf[nl+1:]
				if bytes.HasPrefix(line, []byte("data: ")) {
					payload := line[6:]
					var ev StreamEvent
					if err := json.Unmarshal(payload, &ev); err != nil {
						continue
					}
					switch ev.Type {
					case "stdout":
						if stdout != nil {
							_, _ = io.WriteString(stdout, ev.Data)
						}
					case "stderr":
						if stderr != nil {
							_, _ = io.WriteString(stderr, ev.Data)
						}
					case "done":
						return &ev, nil
					}
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	return nil, fmt.Errorf("stream ended without done event")
}

// --- internal helpers ---

func (c *Client) download(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.baseURL+path, nil)
	if err != nil {
		return nil, err
	}
	c.setAuth(req)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("API error %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return io.ReadAll(resp.Body)
}

func (c *Client) do(ctx context.Context, method, path string, body, out interface{}) error {
	respBody, status, err := c.doRaw(ctx, method, path, body)
	if err != nil {
		return err
	}
	if status >= 400 {
		return fmt.Errorf("api error %d: %s", status, string(respBody))
	}
	if out != nil {
		return json.Unmarshal(respBody, out)
	}
	return nil
}

func (c *Client) doRaw(ctx context.Context, method, path string, body interface{}) ([]byte, int, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return nil, 0, err
	}

	c.setAuth(req)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("request %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return respBody, resp.StatusCode, nil
}
