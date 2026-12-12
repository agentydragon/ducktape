-- +goose Up
-- Staging already has v8. Only empty databases should execute this baseline.
-- +goose StatementBegin
DO $app_baseline$
BEGIN
    IF EXISTS (SELECT 1 FROM agentplane_app_goose_version WHERE version_id > 0) OR EXISTS (
        SELECT 1 FROM pg_class WHERE relnamespace = current_schema()::regnamespace
            AND relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
            AND relname NOT IN ('agentplane_app_goose_version', 'agentplane_app_goose_version_id_seq')
    ) THEN
        RAISE EXCEPTION 'app baseline requires an empty database or applied version 8';
    END IF;
END
$app_baseline$;
-- +goose StatementEnd

CREATE TABLE thread (
    id uuid PRIMARY KEY,
    name text,
    created_at timestamptz NOT NULL
);

CREATE TABLE operator_browser_session (
    id text PRIMARY KEY,
    expires_at timestamptz NOT NULL,
    payload jsonb NOT NULL,
    absolute_expires_at timestamptz NOT NULL,
    operator_issuer text,
    operator_subject text,
    operator_username text,
    access_token text,
    access_token_expires_at timestamptz,
    refresh_token text,
    CONSTRAINT operator_browser_session_operator_whole
        CHECK ((operator_issuer IS NULL) = (operator_subject IS NULL)
            AND (operator_issuer IS NULL) = (operator_username IS NULL)),
    CONSTRAINT operator_browser_session_access_token_whole
        CHECK ((access_token IS NULL) = (access_token_expires_at IS NULL)),
    CONSTRAINT operator_browser_session_tokens_logged_in
        CHECK (access_token IS NULL OR operator_issuer IS NOT NULL),
    CONSTRAINT operator_browser_session_refresh_token_with_access_token
        CHECK (refresh_token IS NULL OR access_token IS NOT NULL)
);
CREATE INDEX ix_operator_browser_session_expires_at ON operator_browser_session (expires_at);

-- Sessions can exist without App-owned title metadata. Dispatcher owns their lifetime.
CREATE TABLE command_notice_acknowledgement (
    acknowledgement_id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL CHECK (operator_issuer <> ''),
    operator_subject text NOT NULL CHECK (operator_subject <> ''),
    command_id text NOT NULL CHECK (octet_length(command_id) BETWEEN 1 AND 1024),
    receipt_version bigint NOT NULL CHECK (receipt_version > 0),
    acknowledged_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE (thread_id, operator_issuer, operator_subject, command_id, receipt_version)
);
CREATE INDEX command_notice_acknowledgement_history
    ON command_notice_acknowledgement (thread_id, operator_issuer, operator_subject, acknowledgement_id DESC);

CREATE TABLE execution_failure_acknowledgement (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL CHECK (operator_issuer <> ''),
    operator_subject text NOT NULL CHECK (operator_subject <> ''),
    command_id text NOT NULL CHECK (octet_length(command_id) BETWEEN 1 AND 1024),
    outcome_cursor bigint NOT NULL CHECK (outcome_cursor > 0),
    acknowledged_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    acknowledgement_id bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    PRIMARY KEY (thread_id, operator_issuer, operator_subject, command_id, outcome_cursor)
);
CREATE INDEX execution_failure_acknowledgement_history
    ON execution_failure_acknowledgement (thread_id, operator_issuer, operator_subject, acknowledgement_id DESC);

-- Dispatcher-owned Sessions need not have App thread metadata.
CREATE TABLE thread_draft_revision (
    thread_id uuid NOT NULL,
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    revision_id uuid NOT NULL,
    body text CHECK (octet_length(body) BETWEEN 1 AND 262144),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    separated boolean NOT NULL DEFAULT false,
    PRIMARY KEY (thread_id, operator_issuer, operator_subject, revision_id)
);
-- Retired revisions retain only metadata, so delayed retries cannot restore their text.
CREATE INDEX thread_draft_visible ON thread_draft_revision
    (thread_id, operator_issuer, operator_subject, updated_at DESC)
    WHERE body IS NOT NULL;
