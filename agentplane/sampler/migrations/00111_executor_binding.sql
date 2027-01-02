-- +goose Up
-- A Session owns a unique conversation. Retiring a native session clears the
-- handle and shell but keeps the last verified incarnation for this target.
CREATE TABLE sampler_executor_binding (
    conversation_id uuid NOT NULL REFERENCES sampler_conversation(id),
    environment_uid text NOT NULL CHECK (environment_uid <> ''),
    incarnation_uid text NOT NULL CHECK (incarnation_uid <> ''),
    executor_session text CHECK (executor_session <> ''),
    executor_shell text,
    PRIMARY KEY (conversation_id, environment_uid),
    CHECK (executor_session IS NOT NULL OR executor_shell IS NULL)
);

-- Fixed-target Sessions have no per-process target. Existing rows all have
-- NULL here, so enforce the key for new writes without a startup table scan.
ALTER TABLE sampler_process
    ADD COLUMN environment_uid text,
    ADD CONSTRAINT sampler_process_executor_binding_fkey
        FOREIGN KEY (conversation_id, environment_uid)
        REFERENCES sampler_executor_binding(conversation_id, environment_uid) NOT VALID;
