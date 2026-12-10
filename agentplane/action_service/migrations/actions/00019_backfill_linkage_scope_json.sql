-- +goose Up
UPDATE mcp_linkage_flow SET scopes_json=scopes::json WHERE scopes_json IS NULL;
ALTER TABLE mcp_linkage_flow ADD CONSTRAINT mcp_linkage_flow_scopes_json_not_null CHECK (scopes_json IS NOT NULL) NOT VALID;
ALTER TABLE mcp_linkage_flow VALIDATE CONSTRAINT mcp_linkage_flow_scopes_json_not_null;

UPDATE mcp_oauth_token_state SET scope_json=scope::json WHERE scope_json IS NULL;
ALTER TABLE mcp_oauth_token_state ADD CONSTRAINT mcp_oauth_token_state_scope_json_not_null CHECK (scope_json IS NOT NULL) NOT VALID;
ALTER TABLE mcp_oauth_token_state VALIDATE CONSTRAINT mcp_oauth_token_state_scope_json_not_null;

UPDATE mcp_server_linkage SET scopes_json=scopes::json WHERE scopes_json IS NULL;
ALTER TABLE mcp_server_linkage ADD CONSTRAINT mcp_server_linkage_scopes_json_not_null CHECK (scopes_json IS NOT NULL) NOT VALID;
ALTER TABLE mcp_server_linkage VALIDATE CONSTRAINT mcp_server_linkage_scopes_json_not_null;

-- +goose Down
ALTER TABLE mcp_linkage_flow DROP CONSTRAINT mcp_linkage_flow_scopes_json_not_null;
ALTER TABLE mcp_oauth_token_state DROP CONSTRAINT mcp_oauth_token_state_scope_json_not_null;
ALTER TABLE mcp_server_linkage DROP CONSTRAINT mcp_server_linkage_scopes_json_not_null;
