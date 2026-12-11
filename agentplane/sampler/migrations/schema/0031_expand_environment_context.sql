-- +goose Up
ALTER TABLE sampler_conversation ADD COLUMN IF NOT EXISTS environment_context_json json;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_environment_context_mirror() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.environment_context_json := NEW.environment_context::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

DROP TRIGGER IF EXISTS sampler_environment_context_mirror ON sampler_conversation;
CREATE TRIGGER sampler_environment_context_mirror BEFORE INSERT OR UPDATE OF environment_context ON sampler_conversation
FOR EACH ROW EXECUTE FUNCTION sampler_environment_context_mirror();
