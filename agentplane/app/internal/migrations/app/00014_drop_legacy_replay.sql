-- +goose Up
-- Requires all App readers (including rollback) to have retired the UUIDv4
-- lookup. Migration 13 already prevents replayed text from being inserted.
DROP TRIGGER legacy_draft_replay_guard ON thread_draft_revision;
DROP FUNCTION guard_legacy_draft_replay();
DROP FUNCTION legacy_draft_replay(uuid, text, text, uuid);
DROP TABLE thread_draft_legacy_replay;
