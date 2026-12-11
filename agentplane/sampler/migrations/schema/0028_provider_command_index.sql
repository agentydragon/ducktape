-- +goose NO TRANSACTION
-- +goose Up
-- A failed concurrent build leaves an invalid index; do not let IF NOT EXISTS
-- mistake it for a completed build on the next startup.
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_index WHERE indexrelid = to_regclass('sampler_intent_provider_command_idx') AND NOT indisvalid) THEN
        DROP INDEX sampler_intent_provider_command_idx;
    END IF;
END
$$;
-- +goose StatementEnd

-- Recovery looks for a drained attempt belonging to the active command before
-- each model step. Exclude non-provider intents without indexing mutable JSON.
CREATE INDEX CONCURRENTLY IF NOT EXISTS sampler_intent_provider_command_idx
    ON sampler_intent (conversation_id, provider_command_id, generation)
    WHERE provider_command_id IS NOT NULL;
