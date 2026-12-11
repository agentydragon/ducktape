-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE action_request DROP COLUMN arguments_jsonb;
ALTER TABLE action_execution DROP COLUMN result_jsonb, DROP COLUMN error_jsonb;
ALTER TABLE mcp_linkage_flow DROP COLUMN scopes_jsonb;
ALTER TABLE mcp_oauth_token_state DROP COLUMN scope_jsonb;
ALTER TABLE mcp_server_linkage DROP COLUMN scopes_jsonb;

-- +goose Down
-- Older Down migrations populate these columns from the live JSON values.
ALTER TABLE action_request ADD COLUMN arguments_jsonb jsonb;
ALTER TABLE action_execution ADD COLUMN result_jsonb jsonb, ADD COLUMN error_jsonb jsonb;
ALTER TABLE mcp_linkage_flow ADD COLUMN scopes_jsonb jsonb;
ALTER TABLE mcp_oauth_token_state ADD COLUMN scope_jsonb jsonb;
ALTER TABLE mcp_server_linkage ADD COLUMN scopes_jsonb jsonb;
