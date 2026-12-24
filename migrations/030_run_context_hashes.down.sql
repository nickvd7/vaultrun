ALTER TABLE runs
    DROP COLUMN IF EXISTS input_sha256,
    DROP COLUMN IF EXISTS files_sha256_start,
    DROP COLUMN IF EXISTS files_sha256_end;
