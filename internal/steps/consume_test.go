package steps_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/steps"
)

func TestConsumeRequiresMatchAndSpendsOnce(t *testing.T) {
	svc := steps.NewService(&memRepo{}, policy.AllowAllSteps{})
	ctx := context.Background()
	sid := uuid.New()
	res, err := svc.Declare(ctx, steps.Declaration{
		SessionID: sid, CaseID: "claim-42", Activity: "pay out",
		Args: map[string]any{"amount": 1200.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := res.Record.ID

	_, err = svc.Consume(ctx, steps.Use{SessionID: sid, Enforce: true})
	if !errors.Is(err, steps.ErrRequired) {
		t.Fatalf("missing step_id: %v", err)
	}

	_, err = svc.Consume(ctx, steps.Use{
		SessionID: sid, StepID: id, CaseID: "claim-42",
		Args: map[string]any{"amount": 5000.0}, Effect: "run", Enforce: true,
	})
	if !errors.Is(err, steps.ErrNotUsable) {
		t.Fatalf("wrong args: %v", err)
	}

	_, err = svc.Consume(ctx, steps.Use{
		SessionID: sid, StepID: id, CaseID: "other",
		Args: map[string]any{"amount": 1200.0}, Effect: "run", Enforce: true,
	})
	if !errors.Is(err, steps.ErrNotUsable) {
		t.Fatalf("wrong case: %v", err)
	}

	used, err := svc.Consume(ctx, steps.Use{
		SessionID: sid, StepID: id, CaseID: "claim-42",
		Args: map[string]any{"amount": 1200.0}, Effect: "run", Actor: "agent", Enforce: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if used.UsedAt == nil || used.UsedEffect != "run" {
		t.Fatalf("used: %+v", used)
	}

	_, err = svc.Consume(ctx, steps.Use{
		SessionID: sid, StepID: id, CaseID: "claim-42",
		Args: map[string]any{"amount": 1200.0}, Effect: "run", Enforce: true,
	})
	if !errors.Is(err, steps.ErrNotUsable) {
		t.Fatalf("second use: %v", err)
	}
}

func TestConsumeDeniedAndExpired(t *testing.T) {
	svc := steps.NewService(&memRepo{}, &orderHook{order: []string{"register claim"}})
	ctx := context.Background()
	sid := uuid.New()
	denied, err := svc.Declare(ctx, steps.Declaration{SessionID: sid, Activity: "pay out"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.Consume(ctx, steps.Use{SessionID: sid, StepID: denied.Record.ID, Enforce: true})
	if !errors.Is(err, steps.ErrNotUsable) {
		t.Fatalf("denied step: %v", err)
	}

	ok, err := svc.Declare(ctx, steps.Declaration{SessionID: sid, Activity: "register claim"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Millisecond)
	_, err = svc.Consume(ctx, steps.Use{
		SessionID: sid, StepID: ok.Record.ID, Enforce: true, TTL: time.Nanosecond,
	})
	if !errors.Is(err, steps.ErrNotUsable) {
		t.Fatalf("expired: %v", err)
	}
}

func TestConsumeOptionalWhenNotEnforced(t *testing.T) {
	svc := steps.NewService(&memRepo{}, policy.AllowAllSteps{})
	rec, err := svc.Consume(context.Background(), steps.Use{SessionID: uuid.New()})
	if err != nil || rec != nil {
		t.Fatalf("optional consume: rec=%v err=%v", rec, err)
	}
}
