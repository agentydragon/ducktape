-- +goose Up
-- Contract step: every History replica reads and writes only environment_{name,uid}.
DROP TRIGGER history_environment_mirror ON session_history;
DROP FUNCTION mirror_history_environment();
ALTER TABLE session_history DROP COLUMN sandbox_namespace, DROP COLUMN sandbox_name, DROP COLUMN sandbox_uid;
