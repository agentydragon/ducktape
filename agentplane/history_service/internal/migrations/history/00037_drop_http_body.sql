-- +goose Up
-- Drop detached diagnostics without rewriting journal entries or their digest references.
DROP TABLE session_http_body;
