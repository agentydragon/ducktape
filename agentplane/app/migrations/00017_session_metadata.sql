-- +goose Up
-- Old App replicas upsert through these simple, automatically updatable views.
ALTER TABLE thread RENAME TO session_metadata;
CREATE VIEW thread AS SELECT id, name, created_at FROM session_metadata;

ALTER TABLE command_notice_acknowledgement RENAME TO session_command_notice_acknowledgement;
ALTER TABLE session_command_notice_acknowledgement RENAME COLUMN thread_id TO session_id;
CREATE VIEW command_notice_acknowledgement AS
SELECT acknowledgement_id, session_id AS thread_id, operator_issuer, operator_subject,
       command_id, receipt_version, acknowledged_at
FROM session_command_notice_acknowledgement;

ALTER TABLE execution_failure_acknowledgement RENAME TO session_execution_failure_acknowledgement;
ALTER TABLE session_execution_failure_acknowledgement RENAME COLUMN thread_id TO session_id;
CREATE VIEW execution_failure_acknowledgement AS
SELECT session_id AS thread_id, operator_issuer, operator_subject, command_id,
       outcome_cursor, acknowledged_at, acknowledgement_id
FROM session_execution_failure_acknowledgement;

-- +goose Down
DROP VIEW execution_failure_acknowledgement;
ALTER TABLE session_execution_failure_acknowledgement RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_execution_failure_acknowledgement RENAME TO execution_failure_acknowledgement;
DROP VIEW command_notice_acknowledgement;
ALTER TABLE session_command_notice_acknowledgement RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_command_notice_acknowledgement RENAME TO command_notice_acknowledgement;
DROP VIEW thread;
ALTER TABLE session_metadata RENAME TO thread;
