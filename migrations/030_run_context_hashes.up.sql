-- Context hashes recorded at the start and end of a run: the input, and the
-- workspace files the command could read. Evidence packs copy them so a
-- verifier can see what changed without trusting a later listing alone.
ALTER TABLE runs
    ADD COLUMN IF NOT EXISTS input_sha256 TEXT,
    ADD COLUMN IF NOT EXISTS files_sha256_start TEXT,
    ADD COLUMN IF NOT EXISTS files_sha256_end TEXT;
