package localgateway

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	vaultrun "github.com/nickvd7/vaultrun/sdk/go"
)

type mockStep struct {
	id       string
	caseID   string
	activity string
	args     map[string]any
	allowed  bool
	used     bool
	effect   string
}

type mockVR struct {
	mu       sync.Mutex
	sessions map[string]*vaultrun.Session
	files    map[string]map[string][]byte // session → path → content
	steps    map[string]*mockStep         // step id → step
	runs     int
	failRun  error

	// requireStep simulates STEP_ENFORCE=true: Run/Upload without step_id fail.
	requireStep bool
	// stepsUnsupported simulates an older server without /steps (404).
	stepsUnsupported bool
	// declareDenied makes DeclareStep return allowed=false.
	declareDenied bool
	// declareApproval makes DeclareStep return approval_required.
	declareApproval bool

	lastRunTicket    vaultrun.StepTicket
	lastUploadTicket vaultrun.StepTicket
	declared         []vaultrun.DeclareStepOptions
}

func newMockVR() *mockVR {
	return &mockVR{
		sessions: make(map[string]*vaultrun.Session),
		files:    make(map[string]map[string][]byte),
		steps:    make(map[string]*mockStep),
	}
}

func (m *mockVR) CreateSession(_ context.Context, opts vaultrun.CreateSessionOptions) (*vaultrun.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := fmt.Sprintf("11111111-1111-1111-1111-%012d", len(m.sessions)+1)
	img := opts.Image
	if img == "" {
		img = "python:3.12-slim"
	}
	s := &vaultrun.Session{
		ID:             id,
		Image:          img,
		Status:         "running",
		NetworkEnabled: opts.NetworkEnabled,
	}
	m.sessions[id] = s
	m.files[id] = make(map[string][]byte)
	return s, nil
}

func (m *mockVR) GetSession(_ context.Context, sessionID string) (*vaultrun.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[sessionID]
	if !ok {
		return nil, fmt.Errorf("not found")
	}
	cp := *s
	return &cp, nil
}

func (m *mockVR) DeleteSession(_ context.Context, sessionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, sessionID)
	delete(m.files, sessionID)
	return nil
}

func (m *mockVR) Run(_ context.Context, sessionID string, opts vaultrun.RunOptions) (*vaultrun.Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failRun != nil {
		return nil, m.failRun
	}
	if _, ok := m.sessions[sessionID]; !ok {
		return nil, fmt.Errorf("session not found")
	}
	m.lastRunTicket = opts.StepTicket
	if err := m.consumeLocked(opts.StepTicket, "run"); err != nil {
		return nil, err
	}
	m.runs++
	stdout := fmt.Sprintf("ran %s %s", opts.Command, strings.Join(opts.Args, " "))
	code := 0
	id := fmt.Sprintf("run-%d", m.runs)
	return &vaultrun.Run{
		ID:        id,
		SessionID: sessionID,
		Command:   opts.Command,
		Args:      opts.Args,
		Status:    "completed",
		ExitCode:  &code,
		Stdout:    &stdout,
	}, nil
}

func (m *mockVR) UploadFile(ctx context.Context, sessionID, remotePath string, content io.Reader) (*vaultrun.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[sessionID]; !ok {
		return nil, fmt.Errorf("session not found")
	}
	ticket := vaultrun.StepTicketFromContext(ctx)
	m.lastUploadTicket = ticket
	if err := m.consumeLocked(ticket, "file.upload"); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(content)
	if err != nil {
		return nil, err
	}
	m.files[sessionID][remotePath] = b
	return &vaultrun.File{Path: remotePath, SizeBytes: int64(len(b)), SessionID: sessionID}, nil
}

func (m *mockVR) DeclareStep(_ context.Context, sessionID string, opts vaultrun.DeclareStepOptions) (*vaultrun.DeclareStepResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stepsUnsupported {
		return nil, vaultrun.ErrStepsUnsupported
	}
	if _, ok := m.sessions[sessionID]; !ok {
		return nil, fmt.Errorf("session not found")
	}
	m.declared = append(m.declared, opts)
	caseID := strings.TrimSpace(opts.CaseID)
	if caseID == "" {
		caseID = sessionID
	}
	id := fmt.Sprintf("22222222-2222-2222-2222-%012d", len(m.steps)+1)
	st := &mockStep{
		id:       id,
		caseID:   caseID,
		activity: opts.Activity,
		args:     opts.Args,
		allowed:  !m.declareDenied && !m.declareApproval,
	}
	m.steps[id] = st
	res := &vaultrun.DeclareStepResult{
		Allowed:          st.allowed,
		ApprovalRequired: m.declareApproval,
		CaseID:           caseID,
		Step: &vaultrun.Step{
			ID:               id,
			SessionID:        sessionID,
			CaseID:           caseID,
			Activity:         opts.Activity,
			Allowed:          st.allowed,
			ApprovalRequired: m.declareApproval,
		},
	}
	if m.declareApproval {
		res.Status = "pending_approval"
		res.Reason = "waiting for approval"
		res.Allowed = false
		res.Step.Allowed = false
	} else if m.declareDenied {
		res.Status = "denied"
		res.Reason = "not allowed by policy"
	} else {
		res.Status = "allowed"
		res.History = []string{opts.Activity}
	}
	return res, nil
}

func (m *mockVR) consumeLocked(ticket vaultrun.StepTicket, effect string) error {
	if strings.TrimSpace(ticket.StepID) == "" {
		if m.requireStep {
			return fmt.Errorf("api error 403: {\"error\":\"step_id is required\"}")
		}
		return nil
	}
	st, ok := m.steps[ticket.StepID]
	if !ok {
		return fmt.Errorf("api error 403: {\"error\":\"step cannot be used: step not found\"}")
	}
	if !st.allowed || st.used {
		return fmt.Errorf("api error 403: {\"error\":\"step cannot be used\"}")
	}
	st.used = true
	st.effect = effect
	return nil
}

func (m *mockVR) DownloadFile(_ context.Context, sessionID, remotePath string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.files[sessionID][remotePath]
	if !ok {
		return nil, fmt.Errorf("file not found")
	}
	return io.NopCloser(bytes.NewReader(f)), nil
}

func (m *mockVR) ListFiles(_ context.Context, sessionID string) ([]*vaultrun.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*vaultrun.File, 0, len(m.files[sessionID]))
	for p, b := range m.files[sessionID] {
		out = append(out, &vaultrun.File{Path: p, SizeBytes: int64(len(b)), SessionID: sessionID})
	}
	return out, nil
}

type mockUpstream struct {
	mu        sync.Mutex
	responses []*ChatResponse
	calls     []ChatRequest
	err       error
	models    *ModelsResponse
}

func (u *mockUpstream) ChatCompletions(_ context.Context, req ChatRequest) (*ChatResponse, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.calls = append(u.calls, req)
	if u.err != nil {
		return nil, u.err
	}
	if len(u.responses) == 0 {
		return &ChatResponse{
			Choices: []ChatChoice{{
				Message:      ChatMessage{Role: "assistant", Content: "done"},
				FinishReason: "stop",
			}},
		}, nil
	}
	resp := u.responses[0]
	u.responses = u.responses[1:]
	return resp, nil
}

func (u *mockUpstream) ListModels(_ context.Context) (*ModelsResponse, error) {
	if u.models != nil {
		return u.models, nil
	}
	return &ModelsResponse{Object: "list", Data: []ModelObject{{ID: "llama", Object: "model"}}}, nil
}

func testConfig() Config {
	return Config{
		ListenAddr:           ":0",
		AuthToken:            "test-token-16chars",
		UpstreamURL:          "http://127.0.0.1:11434",
		UpstreamTimeout:      5 * time.Second,
		VaultRunBaseURL:      "http://127.0.0.1:8080",
		VaultRunAPIKey:       "vr_test",
		DefaultImage:         "python:3.12-slim",
		MaxToolLoops:         4,
		MaxBodyBytes:         1 << 20,
		MaxToolResultBytes:   4096,
		MaxFileBytes:         8192,
		RateLimitPerMin:      1000,
		DefaultModel:         "llama",
		RunTimeoutSeconds:    30,
		MaxRunTimeoutSeconds: 60,
		CaptureMissions:      true,
	}
}

type mockMissions struct {
	created []createMissionRequest
	runs    []string
	err     error
}

func (m *mockMissions) CreateMission(_ context.Context, req createMissionRequest) (string, error) {
	if m.err != nil {
		return "", m.err
	}
	m.created = append(m.created, req)
	return fmt.Sprintf("mission-%d", len(m.created)), nil
}

func (m *mockMissions) RecordMissionRun(_ context.Context, missionID, sessionID string) error {
	if m.err != nil {
		return m.err
	}
	m.runs = append(m.runs, missionID+"|"+sessionID)
	return nil
}
