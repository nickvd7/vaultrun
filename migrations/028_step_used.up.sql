-- A allowed step may be carried out once. used_at is set when a run, file
-- write, outbound fetch or other effect consumes it. A second use is refused.
ALTER TABLE session_steps
    ADD COLUMN IF NOT EXISTS used_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS used_effect TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS used_by TEXT NOT NULL DEFAULT '';
