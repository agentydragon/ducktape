-- +goose Up
-- Nothing has read or written the token's scopes since 00042; its linkage holds them.
ALTER TABLE mcp_oauth_token_state DROP COLUMN scope;
