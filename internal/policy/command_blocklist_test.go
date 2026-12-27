package policy

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestProductionBlocksBasenameAndEnvWrappers(t *testing.T) {
	hook, err := NewOPAHookFromFile(context.Background(), bundledRego(t, "production.rego"))
	if err != nil {
		t.Fatal(err)
	}
	sid := uuid.New()
	ctx := context.Background()

	blocked := []struct {
		cmd  string
		args []string
	}{
		{"mount", nil},
		{"/bin/mount", nil},
		{"/usr/bin/mount", nil},
		{"env", []string{"mount"}},
		{"/usr/bin/env", []string{"mount"}},
		{"env", []string{"-i", "mount"}},
		{"env", []string{"FOO=bar", "mount"}},
		{"nsenter", nil},
		{"/usr/bin/nsenter", nil},
		{"unshare", nil},
		{"chroot", nil},
		{"umount", nil},
		{"pivot_root", nil},
		{"nohup", []string{"mount"}},
	}
	for _, tc := range blocked {
		d := hook.EvalCommand(ctx, sid, tc.cmd, tc.args)
		if d.Allowed {
			t.Errorf("production must deny %s %v", tc.cmd, tc.args)
		}
	}

	allowed := []struct {
		cmd  string
		args []string
	}{
		{"echo", []string{"hi"}},
		{"ls", nil},
		{"python3", []string{"x.py"}},
		{"cat", []string{"f"}},
		{"env", []string{"python3", "x.py"}},
		{"/usr/bin/env", []string{"python3"}},
		{"nohup", []string{"python3", "x.py"}},
	}
	for _, tc := range allowed {
		d := hook.EvalCommand(ctx, sid, tc.cmd, tc.args)
		if !d.Allowed {
			t.Errorf("production must allow %s %v: %s", tc.cmd, tc.args, d.Reason)
		}
	}
}

func TestRestrictiveBlocksShellsBasenameEnvAndEscapeTools(t *testing.T) {
	hook, err := NewOPAHookFromFile(context.Background(), bundledRego(t, "restrictive.rego"))
	if err != nil {
		t.Fatal(err)
	}
	sid := uuid.New()
	ctx := context.Background()

	blocked := []struct {
		cmd  string
		args []string
	}{
		{"sh", nil},
		{"/bin/sh", nil},
		{"bash", nil},
		{"/usr/bin/env", []string{"sh"}},
		{"env", []string{"sh"}},
		{"env", []string{"bash"}},
		{"curl", nil},
		{"/usr/bin/curl", nil},
		{"env", nil}, // bare env
		{"mount", nil},
		{"/bin/mount", nil},
		{"/usr/bin/mount", nil},
		{"env", []string{"mount"}},
		{"nsenter", nil},
		{"unshare", nil},
		{"chroot", nil},
		{"umount", nil},
		{"pivot_root", nil},
		{"sudo", nil},
		{"/usr/bin/sudo", nil},
	}
	for _, tc := range blocked {
		d := hook.EvalCommand(ctx, sid, tc.cmd, tc.args)
		if d.Allowed {
			t.Errorf("restrictive must deny %s %v", tc.cmd, tc.args)
		}
	}

	allowed := []struct {
		cmd  string
		args []string
	}{
		{"echo", []string{"hi"}},
		{"ls", nil},
		{"python3", nil},
		{"cat", []string{"f"}},
		{"env", []string{"python3", "script.py"}},
		{"/usr/bin/env", []string{"python3"}},
	}
	for _, tc := range allowed {
		d := hook.EvalCommand(ctx, sid, tc.cmd, tc.args)
		if !d.Allowed {
			t.Errorf("restrictive must allow %s %v: %s", tc.cmd, tc.args, d.Reason)
		}
	}
}
