ALTER TABLE session_steps
    DROP COLUMN IF EXISTS used_by,
    DROP COLUMN IF EXISTS used_effect,
    DROP COLUMN IF EXISTS used_at;
