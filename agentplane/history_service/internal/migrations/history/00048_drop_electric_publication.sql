-- +goose Up
-- Nothing decodes the fold tables since Electric's removal. The `electric` role stays
-- while the baseline grants it.
DROP PUBLICATION electric_publication_agentplane_history;
REVOKE SELECT ON thread_checkpoint, thread_entity, thread_payload_chunk, thread_payload_manifest FROM electric;
REVOKE USAGE ON SCHEMA public FROM electric;
-- Under logical WAL, FULL logs each updated or deleted row's whole old version.
ALTER TABLE thread_checkpoint REPLICA IDENTITY DEFAULT;
ALTER TABLE thread_entity REPLICA IDENTITY DEFAULT;
ALTER TABLE thread_payload_chunk REPLICA IDENTITY DEFAULT;
ALTER TABLE thread_payload_manifest REPLICA IDENTITY DEFAULT;
