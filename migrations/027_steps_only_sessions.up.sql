-- A session without a container, only for declaring business steps. Idle
-- cleanup leaves it alone (a case may take weeks), and it has its own limit per
-- actor because it holds no sandbox resources.
ALTER TABLE sessions ADD COLUMN IF NOT EXISTS steps_only BOOLEAN NOT NULL DEFAULT false;
