-- One row per enqueued background migration; CreateTable formats the table name in. Never edit this file: deployed
-- tables keep the shape they were created with, so a new column needs a new file and a migration in each service.
CREATE TABLE %[1]s (
    name text PRIMARY KEY,
    -- The cursor the last committed batch returned, as its Batch's JSON. NULL starts the current pass.
    cursor json,
    pass integer NOT NULL DEFAULT 1 CHECK (pass > 0),
    rows_done bigint NOT NULL DEFAULT 0 CHECK (rows_done >= 0),
    -- Rows the current pass has left for the next one.
    pass_skipped bigint NOT NULL DEFAULT 0 CHECK (pass_skipped >= 0),
    finished_at timestamptz,
    -- The latest failed batch's error; a committed batch clears it.
    last_error text,
    holder uuid,
    lease_until timestamptz,
    generation bigint NOT NULL DEFAULT 0
);
