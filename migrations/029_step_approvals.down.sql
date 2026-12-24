DROP TABLE IF EXISTS step_approvals;
ALTER TABLE sessions
    DROP COLUMN IF EXISTS paused_at,
    DROP COLUMN IF EXISTS pause_reason,
    DROP COLUMN IF EXISTS step_enforce;
