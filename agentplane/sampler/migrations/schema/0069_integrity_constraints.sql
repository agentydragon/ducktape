-- +goose Up
-- NOT VALID checks new and changed rows from now on without scanning existing rows under the
-- DDL lock. 0070 validates existing rows with a lock that lets application writes continue.
SET LOCAL lock_timeout = '250ms';

-- Writers insert the intent before pointing the conversation at it.
ALTER TABLE sampler_conversation
    ADD CONSTRAINT sampler_conversation_pending_intent_fk
    FOREIGN KEY (pending_intent_id) REFERENCES sampler_intent (id) NOT VALID;

-- The active command is one of the Session's own admitted commands.
ALTER TABLE sampler_session
    ADD CONSTRAINT sampler_session_active_command_fk
    FOREIGN KEY (id, active_command) REFERENCES sampler_command (session_id, id) NOT VALID;

-- Keep in sync with IntentKind in internal/sessionstore/types.go. Add a new kind here, in its
-- own migration, before a binary writes it.
ALTER TABLE sampler_intent
    ADD CONSTRAINT sampler_intent_effect_kind_check CHECK (
        effect_kind IN ('cell', 'sampling', 'compaction', 'interrupt', 'tool', 'executor', 'interrupt_process')
    ) NOT VALID;
