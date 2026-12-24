-- A session saved as a regression case: the commands and declared steps it
-- recorded, so a later policy can be simulated against them.
CREATE TABLE IF NOT EXISTS regression_cases (
    id UUID PRIMARY KEY,
    session_id UUID NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    body JSONB NOT NULL,
    created_by TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS regression_cases_created_at_idx ON regression_cases (created_at DESC);
