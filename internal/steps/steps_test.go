package steps_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/steps"
)

// memRepo is an in-memory Repo with the same contract as PGRepo:
// declarations per (session, case) are serialized.
type memRepo struct {
	mu   sync.Mutex
	recs []steps.Record
}

func (m *memRepo) Declare(_ context.Context, sessionID uuid.UUID, caseID string,
	decide func([]string) (*steps.Record, error)) (*steps.Record, []string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	history := []string{}
	maxSeq := 0
	for _, r := range m.recs {
		if r.SessionID == sessionID && r.CaseID == caseID {
			if r.Allowed {
				history = append(history, r.Activity)
			}
			if r.Seq > maxSeq {
				maxSeq = r.Seq
			}
		}
	}
	rec, err := decide(history)
	if err != nil {
		return nil, nil, err
	}
	rec.ID = uuid.New()
	rec.Seq = maxSeq + 1
	m.recs = append(m.recs, *rec)
	if rec.Allowed {
		history = append(history, rec.Activity)
	}
	return rec, history, nil
}

func (m *memRepo) List(_ context.Context, sessionID uuid.UUID, caseID string, limit int) ([]steps.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []steps.Record{}
	for _, r := range m.recs {
		if r.SessionID == sessionID && (caseID == "" || r.CaseID == caseID) && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memRepo) Get(_ context.Context, sessionID, stepID uuid.UUID) (*steps.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.recs {
		if m.recs[i].SessionID == sessionID && m.recs[i].ID == stepID {
			rec := m.recs[i]
			return &rec, nil
		}
	}
	return nil, sql.ErrNoRows
}

func (m *memRepo) Consume(_ context.Context, sessionID, stepID uuid.UUID, effect, actor string) (*steps.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.recs {
		r := &m.recs[i]
		if r.SessionID == sessionID && r.ID == stepID && r.Allowed && !r.ApprovalRequired && r.UsedAt == nil {
			now := time.Now().UTC()
			r.UsedAt = &now
			r.UsedEffect = effect
			r.UsedBy = actor
			rec := *r
			return &rec, nil
		}
	}
	return nil, sql.ErrNoRows
}

// orderHook allows activities only in a fixed order — a stand-in for a
// process model.
type orderHook struct {
	order []string
	seen  []policy.StepInput
	mu    sync.Mutex
}

func (o *orderHook) EvalStep(_ context.Context, in policy.StepInput) policy.StepDecision {
	o.mu.Lock()
	o.seen = append(o.seen, in)
	o.mu.Unlock()
	if len(in.History) < len(o.order) && o.order[len(in.History)] == in.Activity {
		return policy.StepDecision{Allowed: true}
	}
	return policy.StepDecision{Allowed: false, Reason: "out of order"}
}

func TestDeclareBuildsHistoryFromAllowedStepsOnly(t *testing.T) {
	hook := &orderHook{order: []string{"register", "assess", "pay out"}}
	svc := steps.NewService(&memRepo{}, hook)
	ctx := context.Background()
	sid := uuid.New()

	mustDeclare := func(activity string, wantAllowed bool) *steps.Result {
		t.Helper()
		res, err := svc.Declare(ctx, steps.Declaration{SessionID: sid, CaseID: "claim-1", Activity: activity})
		if err != nil {
			t.Fatal(err)
		}
		if res.Record.Allowed != wantAllowed {
			t.Fatalf("%s: allowed=%v, want %v (%s)", activity, res.Record.Allowed, wantAllowed, res.Record.Reason)
		}
		return res
	}

	mustDeclare("register", true)
	denied := mustDeclare("pay out", false) // skips assess
	if denied.Record.Reason != "out of order" || denied.Record.Seq != 2 {
		t.Fatalf("denied record: %+v", denied.Record)
	}
	if strings.Join(denied.History, ",") != "register" {
		t.Fatalf("denied step must not enter history: %v", denied.History)
	}
	mustDeclare("assess", true)
	last := mustDeclare("pay out", true)
	if strings.Join(last.History, ",") != "register,assess,pay out" || last.Record.Seq != 4 {
		t.Fatalf("history/seq wrong: %v seq=%d", last.History, last.Record.Seq)
	}

	// The hook saw the history before each step, not including the step itself.
	if got := hook.seen[3].History; strings.Join(got, ",") != "register,assess" {
		t.Fatalf("hook history: %v", got)
	}
}

func TestCasesAreIndependent(t *testing.T) {
	hook := &orderHook{order: []string{"register", "assess"}}
	svc := steps.NewService(&memRepo{}, hook)
	ctx := context.Background()
	sid := uuid.New()
	for _, c := range []string{"a", "b"} {
		res, err := svc.Declare(ctx, steps.Declaration{SessionID: sid, CaseID: c, Activity: "register"})
		if err != nil || !res.Record.Allowed || res.Record.Seq != 1 {
			t.Fatalf("case %s: %+v %v", c, res, err)
		}
	}
}

func TestCaseDefaultsToSession(t *testing.T) {
	svc := steps.NewService(&memRepo{}, nil) // nil hook = allow all
	sid := uuid.New()
	res, err := svc.Declare(context.Background(), steps.Declaration{SessionID: sid, Activity: "  register  "})
	if err != nil {
		t.Fatal(err)
	}
	if res.Record.CaseID != sid.String() || res.Record.Activity != "register" || !res.Record.Allowed {
		t.Fatalf("unexpected record %+v", res.Record)
	}
	if string(res.Record.Args) != "{}" {
		t.Fatalf("args default: %s", res.Record.Args)
	}
}

func TestValidation(t *testing.T) {
	svc := steps.NewService(&memRepo{}, nil)
	sid := uuid.New()
	bad := []steps.Declaration{
		{SessionID: sid, Activity: ""},
		{SessionID: sid, Activity: "   "},
		{SessionID: sid, Activity: strings.Repeat("a", steps.MaxActivityLen+1)},
		{SessionID: sid, Activity: "x", CaseID: strings.Repeat("c", steps.MaxCaseIDLen+1)},
		{SessionID: sid, Activity: "x", Args: map[string]any{"blob": strings.Repeat("z", steps.MaxArgsBytes)}},
		// Postgres cannot store U+0000; these must be refused, not fail the insert.
		{SessionID: sid, Activity: "pay\x00out"},
		{SessionID: sid, Activity: "x", CaseID: "C\x00"},
		{SessionID: sid, Activity: "x", Args: map[string]any{"a": "b\x00"}},
		{SessionID: sid, Activity: "x", Args: map[string]any{"a\x00": 1}},
		{SessionID: sid, Activity: "x", Args: map[string]any{"n": map[string]any{"deep": []any{"\x00"}}}},
	}
	for i, d := range bad {
		if _, err := svc.Declare(context.Background(), d); !errors.Is(err, steps.ErrInvalid) {
			t.Errorf("case %d: expected ErrInvalid, got %v", i, err)
		}
	}
}

func TestArgsReachHook(t *testing.T) {
	hook := &orderHook{order: []string{"pay out"}}
	svc := steps.NewService(&memRepo{}, hook)
	_, err := svc.Declare(context.Background(), steps.Declaration{
		SessionID: uuid.New(), Activity: "pay out", Args: map[string]any{"amount": 1200}, Actor: "agent-7",
	})
	if err != nil {
		t.Fatal(err)
	}
	in := hook.seen[0]
	if in.Args["amount"] != 1200 || in.Actor != "agent-7" {
		t.Fatalf("hook input: %+v", in)
	}
}

// Concurrent declarations for one case are serialized: every sequence number
// is used once and the order hook allows exactly one "register".
func TestConcurrentDeclarationsAreSerialized(t *testing.T) {
	repo := &memRepo{}
	svc := steps.NewService(repo, &orderHook{order: []string{"register", "assess"}})
	sid := uuid.New()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = svc.Declare(context.Background(), steps.Declaration{SessionID: sid, CaseID: "c", Activity: "register"})
		}()
	}
	wg.Wait()
	recs, _ := svc.List(context.Background(), sid, "c", 0)
	seqs := map[int]bool{}
	allowed := 0
	for _, r := range recs {
		if seqs[r.Seq] {
			t.Fatalf("duplicate seq %d", r.Seq)
		}
		seqs[r.Seq] = true
		if r.Allowed {
			allowed++
		}
	}
	if len(recs) != 20 || allowed != 1 {
		t.Fatalf("records=%d allowed=%d, want 20 and 1", len(recs), allowed)
	}
}

func TestDeniedAfterTooManySteps(t *testing.T) {
	repo := &memRepo{}
	sid := uuid.New()
	for i := 0; i < steps.MaxHistory; i++ {
		repo.recs = append(repo.recs, steps.Record{SessionID: sid, CaseID: "c", Seq: i + 1, Activity: "x", Allowed: true})
	}
	svc := steps.NewService(repo, nil)
	res, err := svc.Declare(context.Background(), steps.Declaration{SessionID: sid, CaseID: "c", Activity: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Record.Allowed {
		t.Fatal("expected deny when case history is full")
	}
}

func TestListRejectsNULCaseID(t *testing.T) {
	svc := steps.NewService(&memRepo{}, nil)
	if _, err := svc.List(context.Background(), uuid.New(), "C\x00", 10); !errors.Is(err, steps.ErrInvalid) {
		t.Fatalf("expected ErrInvalid, got %v", err)
	}
}

// approvalHook asks for approval on "pay out" until approved is set.
type approvalHook struct{ approved bool }

func (a *approvalHook) EvalStep(_ context.Context, in policy.StepInput) policy.StepDecision {
	if in.Activity == "pay out" && !a.approved {
		return policy.StepDecision{Allowed: false, ApprovalRequired: true, Reason: "needs approval"}
	}
	return policy.StepDecision{Allowed: true}
}

func TestApprovalRequiredIsStoredAndKeptOutOfHistory(t *testing.T) {
	hook := &approvalHook{}
	svc := steps.NewService(&memRepo{}, hook)
	ctx := context.Background()
	sid := uuid.New()
	declare := func(activity string) *steps.Result {
		t.Helper()
		res, err := svc.Declare(ctx, steps.Declaration{SessionID: sid, CaseID: "inv-1", Activity: activity})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	declare("approve")
	waiting := declare("pay out")
	if waiting.Record.Allowed || !waiting.Record.ApprovalRequired || waiting.Record.Reason != "needs approval" {
		t.Fatalf("waiting record: %+v", waiting.Record)
	}
	if strings.Join(waiting.History, ",") != "approve" {
		t.Fatalf("a step waiting for approval must not enter history: %v", waiting.History)
	}
	hook.approved = true
	done := declare("pay out")
	if !done.Record.Allowed || done.Record.ApprovalRequired || done.Record.Seq != 3 {
		t.Fatalf("approved record: %+v", done.Record)
	}
	if strings.Join(done.History, ",") != "approve,pay out" {
		t.Fatalf("history: %v", done.History)
	}
}

// A hook that says both allowed and approval-required is treated as allowed only.
type confusedHook struct{}

func (confusedHook) EvalStep(_ context.Context, _ policy.StepInput) policy.StepDecision {
	return policy.StepDecision{Allowed: true, ApprovalRequired: true}
}

func TestApprovalRequiredNeverAccompaniesAllowed(t *testing.T) {
	svc := steps.NewService(&memRepo{}, confusedHook{})
	res, err := svc.Declare(context.Background(), steps.Declaration{SessionID: uuid.New(), Activity: "x"})
	if err != nil || !res.Record.Allowed || res.Record.ApprovalRequired {
		t.Fatalf("record %+v err %v", res.Record, err)
	}
}
