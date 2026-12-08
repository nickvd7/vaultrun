-- Business steps an agent declared in a session, with the step policy's
-- decision. Allowed steps form the case history that the next decision sees;
-- denied steps are kept as evidence. Each decision is also written to the
-- hash-chained audit log (step.allowed / step.denied).
CREATE TABLE IF NOT EXISTS session_steps (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    session_id UUID NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    case_id    VARCHAR(200) NOT NULL,
    seq        INTEGER NOT NULL,
    activity   VARCHAR(200) NOT NULL,
    args       JSONB NOT NULL DEFAULT '{}',
    allowed    BOOLEAN NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    details    JSONB,
    actor      TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (session_id, case_id, seq)
);

CREATE INDEX idx_session_steps_session ON session_steps(session_id, created_at);
