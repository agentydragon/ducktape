-- +goose Up
-- Existing listeners ignore the payload. Route every change to the Session
-- whose status depends on it, including both sides of a queue move.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION notify_sampler_activity() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    prior_id text;
    current_id text;
    conversation uuid;
BEGIN
    CASE TG_TABLE_NAME
        WHEN 'sampler_session' THEN
            prior_id := OLD.id;
            current_id := NEW.id;
        WHEN 'sampler_command' THEN
            prior_id := OLD.session_id;
            current_id := NEW.session_id;
        ELSE
            IF TG_TABLE_NAME = 'sampler_conversation' THEN
                conversation := NEW.id;
            ELSE
                conversation := COALESCE(NEW.conversation_id, OLD.conversation_id);
            END IF;
            -- conversation_id is unique. Membership changes notify directly,
            -- including when the Session is already gone.
            SELECT id INTO current_id FROM sampler_session WHERE conversation_id = conversation;
    END CASE;
    IF prior_id IS NOT NULL AND prior_id IS DISTINCT FROM current_id THEN
        PERFORM pg_notify('central_sampler_activity', prior_id);
    END IF;
    IF current_id IS NOT NULL THEN
        PERFORM pg_notify('central_sampler_activity', current_id);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd
