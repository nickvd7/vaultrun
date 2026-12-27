package runner

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/nickvd7/vaultrun/internal/audit"
	dbpkg "github.com/nickvd7/vaultrun/internal/db"
	dockerpkg "github.com/nickvd7/vaultrun/internal/docker"
	"github.com/nickvd7/vaultrun/internal/evidence"
	"github.com/nickvd7/vaultrun/internal/metrics"
	"github.com/nickvd7/vaultrun/internal/models"
	"github.com/nickvd7/vaultrun/internal/policy"
	"github.com/nickvd7/vaultrun/internal/secrets"
)

const maxOutputBytes = 10 * 1024 * 1024 // 10 MB

// CheckpointHook is called after successful command execution to create a checkpoint
type CheckpointHook func(ctx context.Context, sessionID, runID uuid.UUID, exitCode int, durationMs int64, stdout, stderr string) error

// Runner coordinates command execution inside sandbox containers.
type Runner struct {
	db             *sqlx.DB
	docker         *dockerpkg.Client
	audit          *audit.Logger
	hook           policy.Hook
	checkpointHook CheckpointHook // optional — nil when replay disabled

	mu   sync.Mutex
	live map[uuid.UUID]map[uint64]context.CancelFunc
	seq  uint64
}

func New(db *sqlx.DB, docker *dockerpkg.Client, al *audit.Logger, hook policy.Hook) *Runner {
	if hook == nil {
		hook = policy.AllowAll{}
	}
	return &Runner{db: db, docker: docker, audit: al, hook: hook, live: map[uuid.UUID]map[uint64]context.CancelFunc{}}
}

// AbortSession cancels every command this process is running for the session.
// The caller still kills the container: Docker cannot stop an exec by itself.
func (r *Runner) AbortSession(sessionID uuid.UUID) {
	r.mu.Lock()
	cancels := r.live[sessionID]
	delete(r.live, sessionID)
	r.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (r *Runner) track(ctx context.Context, sessionID uuid.UUID) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	r.seq++
	id := r.seq
	if r.live[sessionID] == nil {
		r.live[sessionID] = map[uint64]context.CancelFunc{}
	}
	r.live[sessionID][id] = cancel
	r.mu.Unlock()
	return ctx, func() {
		cancel()
		r.mu.Lock()
		if m := r.live[sessionID]; m != nil {
			delete(m, id)
			if len(m) == 0 {
				delete(r.live, sessionID)
			}
		}
		r.mu.Unlock()
	}
}

// SetCheckpointHook sets a hook for automatic checkpoint creation after command execution
func (r *Runner) SetCheckpointHook(hook CheckpointHook) {
	r.checkpointHook = hook
}

type RunRequest struct {
	SessionID      uuid.UUID
	ContainerID    string
	Command        string
	Args           []string
	Env            map[string]string // persisted to DB; must NOT contain resolved secrets
	SecretEnv      map[string]string // injected into the container but never persisted
	WorkingDir     string
	TimeoutSeconds int
	Actor          string
	CallbackURL    string // empty = no async callback
	WorkspacePath  string // host path of the session workspace; used for artifact detection
}

// Execute runs a command inside the sandbox container, persists the run record,
// and emits audit events. Output is buffered and returned in the Run model.
func (r *Runner) Execute(ctx context.Context, req RunRequest) (*models.Run, error) {
	run, err := r.prepareRun(ctx, req)
	if err != nil {
		return nil, err
	}
	return r.executeImpl(ctx, req, run)
}

// PrepareAsync creates the pending run DB record and emits the start audit event,
// then returns immediately. The caller is responsible for submitting the job to a
// worker (which calls ExecutePrepared). This lets the async endpoint return a
// run_id to the client before execution begins.
func (r *Runner) PrepareAsync(ctx context.Context, req RunRequest) (*models.Run, error) {
	return r.prepareRun(ctx, req)
}

// ExecutePrepared executes a command for an already-prepared run (created by
// PrepareAsync). Safe to call from a background goroutine.
func (r *Runner) ExecutePrepared(ctx context.Context, req RunRequest, run *models.Run) (*models.Run, error) {
	return r.executeImpl(ctx, req, run)
}

// Stream runs a command and writes stdout/stderr chunks to the provided writers
// as they arrive. Useful for SSE streaming to the client.
func (r *Runner) Stream(ctx context.Context, req RunRequest, stdout, stderr io.Writer) (*models.Run, error) {
	run, err := r.prepareRun(ctx, req)
	if err != nil {
		return nil, err
	}
	return r.streamImpl(ctx, req, run, stdout, stderr)
}

// executeImpl is the shared synchronous execution path for Execute and ExecutePrepared.
func (r *Runner) executeImpl(ctx context.Context, req RunRequest, run *models.Run) (*models.Run, error) {
	ctx, done := r.track(ctx, req.SessionID)
	defer done()
	// Snapshot workspace before execution so we can detect new/modified files afterwards.
	preSnap := snapshotDir(req.WorkspacePath)
	inputHash, filesStart := contextHashes(req, run)

	// Merge non-secret env and secret env for Docker exec only.
	// SecretEnv values are never stored in the DB — only passed to the container at runtime.
	execEnv := req.Env
	if len(req.SecretEnv) > 0 {
		execEnv = make(map[string]string, len(req.Env)+len(req.SecretEnv))
		for k, v := range req.Env {
			execEnv[k] = v
		}
		for k, v := range req.SecretEnv {
			execEnv[k] = v
		}
	}

	startedAt := time.Now().UTC()
	result, execErr := r.docker.Exec(ctx, dockerpkg.ExecConfig{
		ContainerID:    req.ContainerID,
		Command:        req.Command,
		Args:           req.Args,
		Env:            execEnv,
		WorkingDir:     run.WorkingDir,
		TimeoutSeconds: run.TimeoutSeconds,
		MaxOutputBytes: maxOutputBytes,
	})
	finishedAt := time.Now().UTC()

	// Secrets that were injected must not end up in stored or returned output.
	if result != nil {
		redactor := secrets.NewRedactor(req.SecretEnv)
		result.Stdout = redactor.Redact(result.Stdout)
		result.Stderr = redactor.Redact(result.Stderr)
		if msg := result.OOMMessage(); msg != "" {
			if result.Stderr != "" && !strings.HasSuffix(result.Stderr, "\n") {
				result.Stderr += "\n"
			}
			result.Stderr += msg
		}
	}

	status := resolveStatus(execErr, result)
	var durationMS int64
	if result != nil {
		durationMS = result.DurationMS
	} else {
		durationMS = time.Since(startedAt).Milliseconds()
	}

	params := dbpkg.UpdateRunParams{
		ID:               run.ID,
		Status:           status,
		StartedAt:        &startedAt,
		FinishedAt:       &finishedAt,
		DurationMS:       &durationMS,
		InputSHA256:      inputHash,
		FilesSHA256Start: filesStart,
		FilesSHA256End:   filesDigest(req.WorkspacePath),
	}
	if execErr == nil && result != nil {
		params.ExitCode = &result.ExitCode
		params.Stdout = &result.Stdout
		params.Stderr = &result.Stderr
	}

	if err := dbpkg.UpdateRun(ctx, r.db, params); err != nil {
		slog.Error("update run record", "run_id", run.ID, "err", err)
	}

	r.emitFinish(ctx, req, run, status, durationMS, filesStart, params.FilesSHA256End)
	metrics.ObserveRun(status, durationMS)

	// Detect any files the run created or modified and record them in the DB.
	if req.WorkspacePath != "" {
		r.detectArtifacts(ctx, req.SessionID, req.WorkspacePath, preSnap)
	}

	// Create checkpoint after successful execution (if replay enabled)
	if r.checkpointHook != nil && execErr == nil && result != nil {
		stdout := ""
		stderr := ""
		if result.Stdout != "" {
			stdout = result.Stdout
		}
		if result.Stderr != "" {
			stderr = result.Stderr
		}

		// Best effort: log but don't fail the run if checkpoint creation fails
		if err := r.checkpointHook(ctx, req.SessionID, run.ID, result.ExitCode, durationMS, stdout, stderr); err != nil {
			slog.Warn("checkpoint creation failed", "session_id", req.SessionID, "run_id", run.ID, "err", err)
		}
	}

	updated, err := dbpkg.GetRun(ctx, r.db, run.ID)
	if err != nil {
		// Update succeeded but re-read failed (e.g. schema drift). Never return
		// the pre-exec pending stub — surface the post-exec fields instead.
		slog.Error("reload run after update", "run_id", run.ID, "err", err)
		run.Status = status
		run.DurationMS = &durationMS
		run.StartedAt = &startedAt
		run.FinishedAt = &finishedAt
		if execErr == nil && result != nil {
			run.ExitCode = &result.ExitCode
			run.Stdout = &result.Stdout
			run.Stderr = &result.Stderr
			if result.Truncated {
				run.OutputTruncated = true
			}
		}
		return run, nil
	}
	// Surface output truncation on the response (not persisted to DB).
	if execErr == nil && result != nil && result.Truncated {
		updated.OutputTruncated = true
	}
	return updated, nil
}

// streamImpl is the shared streaming execution path for Stream.
func (r *Runner) streamImpl(ctx context.Context, req RunRequest, run *models.Run, stdout, stderr io.Writer) (*models.Run, error) {
	ctx, done := r.track(ctx, req.SessionID)
	defer done()
	// Snapshot workspace before execution so we can detect new/modified files afterwards.
	preSnap := snapshotDir(req.WorkspacePath)
	inputHash, filesStart := contextHashes(req, run)

	// Merge non-secret env and secret env for Docker exec only (same logic as executeImpl).
	execEnv := req.Env
	if len(req.SecretEnv) > 0 {
		execEnv = make(map[string]string, len(req.Env)+len(req.SecretEnv))
		for k, v := range req.Env {
			execEnv[k] = v
		}
		for k, v := range req.SecretEnv {
			execEnv[k] = v
		}
	}

	redactor := secrets.NewRedactor(req.SecretEnv)
	redactedOut := redactor.Writer(stdout)
	redactedErr := redactor.Writer(stderr)

	startedAt := time.Now().UTC()
	result, execErr := r.docker.ExecStream(ctx, dockerpkg.ExecConfig{
		ContainerID:    req.ContainerID,
		Command:        req.Command,
		Args:           req.Args,
		Env:            execEnv,
		WorkingDir:     run.WorkingDir,
		TimeoutSeconds: run.TimeoutSeconds,
		MaxOutputBytes: maxOutputBytes,
	}, redactedOut, redactedErr)
	_ = redactedOut.Close()
	_ = redactedErr.Close()
	if msg := result.OOMMessage(); msg != "" {
		_, _ = io.WriteString(stderr, msg)
	}
	finishedAt := time.Now().UTC()

	status := resolveStatus(execErr, result)
	var durationMS int64
	if result != nil {
		durationMS = result.DurationMS
	} else {
		durationMS = time.Since(startedAt).Milliseconds()
	}

	params := dbpkg.UpdateRunParams{
		ID:               run.ID,
		Status:           status,
		StartedAt:        &startedAt,
		FinishedAt:       &finishedAt,
		DurationMS:       &durationMS,
		InputSHA256:      inputHash,
		FilesSHA256Start: filesStart,
		FilesSHA256End:   filesDigest(req.WorkspacePath),
	}
	if execErr == nil && result != nil {
		params.ExitCode = &result.ExitCode
	}

	if err := dbpkg.UpdateRun(ctx, r.db, params); err != nil {
		slog.Error("update run record", "run_id", run.ID, "err", err)
	}

	r.emitFinish(ctx, req, run, status, durationMS, filesStart, params.FilesSHA256End)
	metrics.ObserveRun(status, durationMS)

	// Detect any files the run created or modified and record them in the DB.
	if req.WorkspacePath != "" {
		r.detectArtifacts(ctx, req.SessionID, req.WorkspacePath, preSnap)
	}

	updated, err := dbpkg.GetRun(ctx, r.db, run.ID)
	if err != nil {
		slog.Error("reload run after update", "run_id", run.ID, "err", err)
		run.Status = status
		run.DurationMS = &durationMS
		run.StartedAt = &startedAt
		run.FinishedAt = &finishedAt
		if execErr == nil && result != nil {
			run.ExitCode = &result.ExitCode
			if result.Truncated {
				run.OutputTruncated = true
			}
		}
		return run, nil
	}
	if execErr == nil && result != nil && result.Truncated {
		updated.OutputTruncated = true
	}
	return updated, nil
}

// prepareRun validates the request, enforces policy, creates the DB record,
// and emits the start audit event. Shared between Execute, PrepareAsync and Stream.
func (r *Runner) prepareRun(ctx context.Context, req RunRequest) (*models.Run, error) {
	if req.Command == "" {
		return nil, fmt.Errorf("command is required")
	}

	// Validate env var keys: reject null bytes, newlines, and '=' which could
	// corrupt the env string passed to the Docker exec API (H-2).
	for k := range req.Env {
		if strings.ContainsAny(k, "=\x00\n\r") {
			return nil, fmt.Errorf("env key %q contains disallowed characters", k)
		}
	}
	// Validate env var values: reject null bytes.
	for k, v := range req.Env {
		if strings.ContainsRune(v, '\x00') {
			return nil, fmt.Errorf("env value for key %q contains disallowed characters", k)
		}
	}

	if d := r.hook.EvalCommand(ctx, req.SessionID, req.Command, req.Args); !d.Allowed {
		if r.audit != nil {
			sidCopy := req.SessionID
			r.audit.Log(ctx, audit.Event{
				Actor:     req.Actor,
				SessionID: &sidCopy,
				Action:    models.ActionCommandDenied,
				Metadata: models.JSONB{
					"command":     req.Command,
					"args_count":  len(req.Args),
					"args":        redactSensitiveArgs(req.Args),
					"reason":      d.Reason,
					"reason_code": d.ReasonCode,
				},
			})
		}
		return nil, fmt.Errorf("command denied by policy: %s", d.Reason)
	}

	timeout := req.TimeoutSeconds
	if timeout <= 0 || timeout > 3600 {
		timeout = 30
	}

	now := time.Now().UTC()
	envMap := models.JSONB{}
	for k, v := range req.Env {
		envMap[k] = v
	}

	workingDir := req.WorkingDir
	if workingDir == "" {
		workingDir = "/workspace"
	}

	var callbackURL *string
	if req.CallbackURL != "" {
		u := req.CallbackURL
		callbackURL = &u
	}

	run := &models.Run{
		ID:             uuid.New(),
		SessionID:      req.SessionID,
		Command:        req.Command,
		Args:           models.StringArray(req.Args),
		Env:            envMap,
		WorkingDir:     workingDir,
		Status:         models.RunStatusPending,
		TimeoutSeconds: timeout,
		CallbackURL:    callbackURL,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	if err := dbpkg.CreateRun(ctx, r.db, run); err != nil {
		// Log full error server-side; return a generic message so internal
		// DB details (table names, constraints) don't reach the caller.
		slog.Error("runner: persist run record", "err", err)
		return nil, fmt.Errorf("internal error: could not create run record")
	}

	sidCopy := req.SessionID
	r.audit.Log(ctx, audit.Event{
		Actor:     req.Actor,
		SessionID: &sidCopy,
		RunID:     &run.ID,
		Action:    models.ActionCommandStarted,
		Metadata:  models.JSONB{"command": req.Command, "args": redactSensitiveArgs(req.Args)},
	})

	return run, nil
}

func (r *Runner) emitFinish(ctx context.Context, req RunRequest, run *models.Run, status string, durationMS int64, filesStart, filesEnd *string) {
	sidCopy := req.SessionID
	action := models.ActionCommandFinished
	if status == models.RunStatusFailed || status == models.RunStatusTimeout {
		action = models.ActionCommandFailed
	}
	meta := models.JSONB{"status": status, "duration_ms": durationMS}
	// Also in the signed chain: the run's own row could be edited before export.
	if filesStart != nil && filesEnd != nil {
		meta["files_sha256_start"], meta["files_sha256_end"] = *filesStart, *filesEnd
	}
	r.audit.Log(ctx, audit.Event{
		Actor:     req.Actor,
		SessionID: &sidCopy,
		RunID:     &run.ID,
		Action:    action,
		Metadata:  meta,
	})
}

func resolveStatus(execErr error, result *dockerpkg.ExecResult) string {
	if execErr != nil {
		slog.Error("exec error", "err", execErr)
		return models.RunStatusFailed
	}
	if result == nil {
		// Defensive: should not happen when execErr == nil, but guard anyway.
		return models.RunStatusFailed
	}
	if result.TimedOut {
		return models.RunStatusTimeout
	}
	if result.ExitCode != 0 {
		return models.RunStatusFailed
	}
	return models.RunStatusCompleted
}

// ---------------------------------------------------------------------------
// Artifact detection helpers
// ---------------------------------------------------------------------------

// contextHashes records the run input and the workspace listing before the command.
func contextHashes(req RunRequest, run *models.Run) (input, filesStart *string) {
	in := evidence.InputSHA256(req.Command, req.Args, run.WorkingDir)
	input = &in
	filesStart = filesDigest(req.WorkspacePath)
	return input, filesStart
}

// filesDigest hashes the workspace listing. A missing workspace leaves the hash empty.
func filesDigest(dir string) *string {
	if dir == "" {
		return nil
	}
	sum, err := evidence.HashWorkspaceDigest(dir)
	if err != nil {
		return nil
	}
	return &sum
}

// snapshotDir returns a map of absolute file path → mtime for every regular
// file currently in dir. Returns an empty map if dir is empty or doesn't exist.
func snapshotDir(dir string) map[string]time.Time {
	snap := make(map[string]time.Time)
	if dir == "" {
		return snap
	}
	walkWorkspace(dir, func(p string, info fs.FileInfo) {
		snap[p] = info.ModTime()
	})
	return snap
}

// walkWorkspace calls fn with the absolute path and Lstat info of every
// non-directory entry in the workspace dir. It walks through an os.Root, so a
// directory the sandbox swaps for a symlink mid-walk does not lead the walk
// out of the workspace.
func walkWorkspace(dir string, fn func(p string, info fs.FileInfo)) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return
	}
	defer root.Close()
	_ = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		fn(filepath.Join(dir, rel), info)
		return nil
	})
}

// detectArtifacts walks the workspace directory and upserts any file that is
// new or has a modification time later than its pre-run snapshot entry. This
// makes files written by container processes visible through the Files API
// without requiring an explicit upload.
func (r *Runner) detectArtifacts(ctx context.Context, sessionID uuid.UUID, dir string, preSnap map[string]time.Time) {
	walkWorkspace(dir, func(p string, info fs.FileInfo) {
		// Skip if the file existed before the run and hasn't changed.
		if prev, existed := preSnap[p]; existed && !info.ModTime().After(prev) {
			return
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return
		}
		// Normalise to /path form so artifact paths are consistent with
		// paths stored by the upload handler (filepath.Clean("/" + userPath)).
		// Without this, the download endpoint can't serve artifact files and
		// ON CONFLICT deduplication fails for modified pre-existing files.
		normalizedPath := "/" + rel
		contentType := mime.TypeByExtension(filepath.Ext(p))
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		// A symlink is recorded so it shows up in the file list, but not as a
		// regular file: the list marks it, and reads still refuse escapes.
		if info.Mode()&os.ModeSymlink != 0 {
			contentType = "inode/symlink"
		}
		now := time.Now().UTC()
		f := &models.File{
			ID:          uuid.New(),
			SessionID:   sessionID,
			Path:        normalizedPath,
			SizeBytes:   info.Size(),
			ContentType: contentType,
			CreatedAt:   now,
			UpdatedAt:   now,
		}
		if err := dbpkg.UpsertFile(ctx, r.db, f); err != nil {
			slog.Warn("artifact detection: failed to upsert file",
				"session_id", sessionID,
				"path", rel,
				"err", err,
			)
		}
	})
}

// sensitiveArgPrefixes lists CLI flag prefixes whose values must not appear in
// audit logs (DB-persisted, visible to all org members with viewer role).
var sensitiveArgPrefixes = []string{
	"--password", "--passwd", "--token", "--secret",
	"--api-key", "--apikey", "--auth", "--credential", "--private-key",
}

// redactSensitiveArgs returns a copy of args with flag values that look like
// credentials replaced by "***". Handles both "--flag=value" and "--flag value" forms.
func redactSensitiveArgs(args []string) []string {
	if len(args) == 0 {
		return args
	}
	out := make([]string, len(args))
	copy(out, args)
	for i, a := range out {
		lower := strings.ToLower(a)
		for _, prefix := range sensitiveArgPrefixes {
			if strings.HasPrefix(lower, prefix+"=") {
				out[i] = a[:len(prefix)] + "=***"
				break
			}
			if lower == prefix && i+1 < len(out) {
				out[i+1] = "***"
				break
			}
		}
	}
	return out
}

// snapshotDirForTest exposes snapshotDir for unit tests (same package).
func snapshotDirForTest(dir string) map[string]time.Time { return snapshotDir(dir) }

// deleteFileForTest exposes os.Remove for cleanup in tests.
func deleteFileForTest(path string) error { return os.Remove(path) }
