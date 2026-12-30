-- +goose Up
-- Some NOT NULL constraints still carry the names of the sandbox_* tables they were created on.
-- +goose StatementBegin
DO $$
DECLARE
    item record;
BEGIN
    FOR item IN
        SELECT t.relname, c.conname, a.attname FROM pg_constraint c
        JOIN pg_class t ON t.oid = c.conrelid
        JOIN pg_attribute a ON a.attrelid = t.oid AND a.attnum = c.conkey[1]
        WHERE c.contype = 'n' AND t.relnamespace = current_schema()::regnamespace AND starts_with(c.conname, 'sandbox_')
        ORDER BY t.relname, a.attnum
    LOOP
        EXECUTE format('ALTER TABLE %I RENAME CONSTRAINT %I TO %I',
            item.relname, item.conname, item.relname || '_' || item.attname || '_not_null');
    END LOOP;
END
$$;
-- +goose StatementEnd
