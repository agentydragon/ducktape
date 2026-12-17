-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Serialized NativeContinuation, independent of transient activity and host lifetime.
ALTER TABLE session ADD COLUMN native_continuation bytea;
