-- A step the policy answered with "approval required": not carried out and not
-- refused, but waiting for a person to approve it. Audited as
-- step.approval_required. Once approved, the agent declares the step again and
-- the policy allows it as a new, ordinary step.
ALTER TABLE session_steps ADD COLUMN IF NOT EXISTS approval_required BOOLEAN NOT NULL DEFAULT false;
