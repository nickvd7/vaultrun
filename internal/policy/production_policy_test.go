package policy

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/google/uuid"
)

func bundledRego(t *testing.T, name string) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	return filepath.Join(filepath.Dir(file), "..", "..", "policy", name)
}

func TestProductionPolicyAllowsAgentsAndBlocksNamespaceTools(t *testing.T) {
	hook, err := NewOPAHookFromFile(context.Background(), bundledRego(t, "production.rego"))
	if err != nil {
		t.Fatalf("compile production policy: %v", err)
	}
	sid := uuid.New()
	if d := hook.EvalCommand(context.Background(), sid, "python", []string{"escape.py"}); !d.Allowed {
		t.Fatalf("python should be allowed, got %s", d.Reason)
	}
	if d := hook.EvalCommand(context.Background(), sid, "mount", nil); d.Allowed {
		t.Fatal("mount must be denied")
	}
	if d := hook.EvalFileAccess(context.Background(), sid, "/workspace/out.txt", true); !d.Allowed {
		t.Fatalf("write under /workspace should be allowed, got %s", d.Reason)
	}
	if d := hook.EvalFileAccess(context.Background(), sid, "/etc/passwd", true); d.Allowed {
		t.Fatal("write outside the workspace must be denied")
	}
	if d := hook.EvalFileAccess(context.Background(), sid, "/etc/passwd", false); !d.Allowed {
		t.Fatal("reads should stay allowed")
	}
	// API-relative paths must not be treated as in-workspace by the Rego alone.
	if d := hook.EvalFileAccess(context.Background(), sid, "/script.py", true); d.Allowed {
		t.Fatal("write to /script.py (API path without /workspace prefix) must be denied by production.rego")
	}
	if d := hook.EvalFileAccess(context.Background(), sid, "/tmp/x", true); !d.Allowed {
		t.Fatalf("production.rego should allow /tmp writes, got %s", d.Reason)
	}
}

func TestRestrictivePolicyFileWritesOnlyWorkspace(t *testing.T) {
	hook, err := NewOPAHookFromFile(context.Background(), bundledRego(t, "restrictive.rego"))
	if err != nil {
		t.Fatalf("compile restrictive policy: %v", err)
	}
	sid := uuid.New()
	ctx := context.Background()
	if d := hook.EvalFileAccess(ctx, sid, "/workspace/script.py", true); !d.Allowed {
		t.Fatalf("workspace write should be allowed: %s", d.Reason)
	}
	if d := hook.EvalFileAccess(ctx, sid, "/script.py", true); d.Allowed {
		t.Fatal("API-relative /script.py write must be denied")
	}
	if d := hook.EvalFileAccess(ctx, sid, "/tmp/x", true); d.Allowed {
		t.Fatal("restrictive.rego must deny /tmp writes")
	}
	if d := hook.EvalFileAccess(ctx, sid, "/etc/passwd", false); !d.Allowed {
		t.Fatal("reads should stay allowed")
	}
	if d := hook.EvalCommand(ctx, sid, "curl", nil); d.Allowed {
		t.Fatal("curl must be denied by restrictive.rego")
	}
}

func TestDefaultPolicyAllowsAllFiles(t *testing.T) {
	hook, err := NewOPAHookFromFile(context.Background(), bundledRego(t, "default.rego"))
	if err != nil {
		t.Fatalf("compile default policy: %v", err)
	}
	sid := uuid.New()
	for _, path := range []string{"/script.py", "/workspace/script.py", "/etc/passwd"} {
		if d := hook.EvalFileAccess(context.Background(), sid, path, true); !d.Allowed {
			t.Fatalf("default.rego should allow write to %q", path)
		}
	}
}
