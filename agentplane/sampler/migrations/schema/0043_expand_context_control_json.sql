-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE sampler_conversation
    ADD COLUMN transcript_control_json json,
    ADD COLUMN active_control_json json;

-- +goose StatementBegin
CREATE FUNCTION sampler_mirror_context_control() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.transcript_control_json := NEW.transcript_control::json;
    NEW.active_control_json := NEW.active_control::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER sampler_mirror_context_control
    BEFORE INSERT OR UPDATE OF transcript_control, active_control ON sampler_conversation
    FOR EACH ROW EXECUTE FUNCTION sampler_mirror_context_control();
