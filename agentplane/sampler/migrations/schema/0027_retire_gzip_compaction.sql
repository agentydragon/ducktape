-- +goose Up
SET LOCAL lock_timeout = '1s';

-- Keep the trigger installed; only new or updated block metadata uses this function.
-- Standalone event rows do not pass through it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_event_block_set_metadata() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    prefix bytea := substring(NEW.payload FROM 1 FOR 8);
BEGIN
    IF octet_length(prefix) = 8 AND substring(prefix FROM 1 FOR 4) = decode('41504201', 'hex') THEN
        NEW.block_format := 'apb_v1';
        NEW.uncompressed_bytes := (get_byte(prefix, 4)::bigint << 24) + (get_byte(prefix, 5) << 16)
                                + (get_byte(prefix, 6) << 8) + get_byte(prefix, 7);
    ELSE
        NEW.block_format := 'unknown';
        NEW.uncompressed_bytes := NULL;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

ALTER TABLE sampler_session DROP COLUMN journal_compacted_through;
