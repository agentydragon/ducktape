-- +goose Up
-- Delete the Sessions a retired ServiceAccount writer wrote, with everything stored under them.
-- No current writer can bind to them, and their writer_{namespace,name,uid} columns drop next.
DELETE FROM session_view_payload_chunk WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_view_payload_manifest WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_view_native_link WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_view_evidence WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_view_entity WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_view_checkpoint WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_history_summary WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_projection_lease WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_event_settled_range WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_event_settlement WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_event_removed_range WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_event_block WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
DELETE FROM session_event WHERE session_id IN (SELECT id FROM session_history WHERE writer_uid IS NOT NULL);
-- session_fold_pending cascades.
DELETE FROM session_history WHERE writer_uid IS NOT NULL;
