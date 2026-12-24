-- A step the policy answered with approval_required waits in this queue as
-- pending_approval. A person approves or denies it. The container is paused
-- while the session waits, and a short-lived token lets a manager decide
-- from a link without an API key.
ALTER TABLE sessions
    ADD COLUMN IF NOT EXISTS paused_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS pause_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS step_enforce BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS step_approvals (
    id UUID PRIMARY KEY,
    session_id UUID NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    step_id UUID NOT NULL,
    case_id TEXT NOT NULL,
    activity TEXT NOT NULL,
    args JSONB NOT NULL DEFAULT '{}'::jsonb,
    args_digest TEXT NOT NULL,
    status TEXT NOT NULL,
    requested_by TEXT NOT NULL,
    decided_by TEXT NOT NULL DEFAULT '',
    reason TEXT NOT NULL DEFAULT '',
    snapshot_id UUID,
    token_hash TEXT NOT NULL DEFAULT '',
    token_expires_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    decided_at TIMESTAMPTZ,
    consumed_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS step_approvals_session_idx
    ON step_approvals (session_id, created_at);

CREATE UNIQUE INDEX IF NOT EXISTS step_approvals_pending_idx
    ON step_approvals (session_id, case_id, activity, args_digest)
    WHERE status = 'pending_approval';
