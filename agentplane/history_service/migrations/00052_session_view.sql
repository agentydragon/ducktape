-- +goose Up
-- Older History replicas still upsert on the original names while the rollout runs.
ALTER TABLE thread_checkpoint RENAME TO session_view_checkpoint;
ALTER TABLE session_view_checkpoint RENAME COLUMN thread_id TO session_id;
CREATE VIEW thread_checkpoint AS
SELECT session_id AS thread_id, source_id, projection_epoch, through_cursor
FROM session_view_checkpoint;

ALTER TABLE thread_entity RENAME TO session_view_entity;
ALTER TABLE session_view_entity RENAME COLUMN thread_id TO session_id;
CREATE VIEW thread_entity AS
SELECT session_id AS thread_id, projection_epoch, entity_kind, entity_id, cursor, revision_cursor, pending, entity_index, state
FROM session_view_entity;

ALTER TABLE thread_evidence RENAME TO session_view_evidence;
ALTER TABLE session_view_evidence RENAME COLUMN thread_id TO session_id;
CREATE VIEW thread_evidence AS
SELECT session_id AS thread_id, projection_epoch, entity_cursor, observation_cursor
FROM session_view_evidence;

ALTER TABLE thread_history_summary RENAME TO session_history_summary;
ALTER TABLE session_history_summary RENAME COLUMN thread_id TO session_id;
CREATE VIEW thread_history_summary AS
SELECT session_id AS thread_id, last_event_at, last_turn_status, last_model_activity_at, first_event_at, idle_since, "end", attached
FROM session_history_summary;

ALTER TABLE thread_native_link RENAME TO session_view_native_link;
ALTER TABLE session_view_native_link RENAME COLUMN thread_id TO session_id;
CREATE VIEW thread_native_link AS
SELECT session_id AS thread_id, projection_epoch, entity_cursor, observation_cursor, source_sequence
FROM session_view_native_link;

ALTER TABLE thread_payload_chunk RENAME TO session_view_payload_chunk;
ALTER TABLE session_view_payload_chunk RENAME COLUMN thread_id TO session_id;
CREATE VIEW thread_payload_chunk AS
SELECT session_id AS thread_id, projection_epoch, owner_cursor, owner_id, field, generation, chunk_index, text
FROM session_view_payload_chunk;

ALTER TABLE thread_payload_manifest RENAME TO session_view_payload_manifest;
ALTER TABLE session_view_payload_manifest RENAME COLUMN thread_id TO session_id;
CREATE VIEW thread_payload_manifest AS
SELECT session_id AS thread_id, projection_epoch, owner_cursor, owner_id, field, generation, revision_cursor, chunk_count, content_bytes
FROM session_view_payload_manifest;

-- +goose Down
DROP VIEW thread_checkpoint;
ALTER TABLE session_view_checkpoint RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_view_checkpoint RENAME TO thread_checkpoint;
DROP VIEW thread_entity;
ALTER TABLE session_view_entity RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_view_entity RENAME TO thread_entity;
DROP VIEW thread_evidence;
ALTER TABLE session_view_evidence RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_view_evidence RENAME TO thread_evidence;
DROP VIEW thread_history_summary;
ALTER TABLE session_history_summary RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_history_summary RENAME TO thread_history_summary;
DROP VIEW thread_native_link;
ALTER TABLE session_view_native_link RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_view_native_link RENAME TO thread_native_link;
DROP VIEW thread_payload_chunk;
ALTER TABLE session_view_payload_chunk RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_view_payload_chunk RENAME TO thread_payload_chunk;
DROP VIEW thread_payload_manifest;
ALTER TABLE session_view_payload_manifest RENAME COLUMN session_id TO thread_id;
ALTER TABLE session_view_payload_manifest RENAME TO thread_payload_manifest;
