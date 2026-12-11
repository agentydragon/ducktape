-- +goose Up
-- Some migration tests reapply version metadata against the current schema.
-- +goose StatementBegin
DO $$
BEGIN
    LOCK TABLE sampler_conversation IN ACCESS EXCLUSIVE MODE;
    DROP TRIGGER sampler_environment_context_mirror ON sampler_conversation;
    IF NOT EXISTS (SELECT 1 FROM pg_attribute
        WHERE attrelid = 'sampler_conversation'::regclass AND attname = 'environment_context_jsonb' AND NOT attisdropped) THEN
        ALTER TABLE sampler_conversation RENAME COLUMN environment_context TO environment_context_jsonb;
        ALTER TABLE sampler_conversation RENAME COLUMN environment_context_json TO environment_context;
    ELSE
        ALTER TABLE sampler_conversation DROP COLUMN environment_context_json;
    END IF;
END;
$$;
-- +goose StatementEnd
