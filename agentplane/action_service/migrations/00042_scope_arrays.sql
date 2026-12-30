-- +goose Up
-- Scopes are RFC 6749 scope-tokens, which the linkage authority checks, so text[] holds them. ALTER COLUMN ... USING
-- takes no subquery, so each list moves to a new column. These tables hold a row per configured MCP server.
ALTER TABLE mcp_server_linkage ADD COLUMN scope_tokens text[];
UPDATE mcp_server_linkage SET scope_tokens = ARRAY(SELECT json_array_elements_text(scopes));
ALTER TABLE mcp_server_linkage DROP COLUMN scopes;
ALTER TABLE mcp_server_linkage RENAME COLUMN scope_tokens TO scopes;
ALTER TABLE mcp_server_linkage ALTER COLUMN scopes SET NOT NULL;

ALTER TABLE mcp_linkage_flow ADD COLUMN scope_tokens text[];
UPDATE mcp_linkage_flow SET scope_tokens = ARRAY(SELECT json_array_elements_text(scopes));
ALTER TABLE mcp_linkage_flow DROP COLUMN scopes;
ALTER TABLE mcp_linkage_flow RENAME COLUMN scope_tokens TO scopes;
ALTER TABLE mcp_linkage_flow ALTER COLUMN scopes SET NOT NULL;

-- A token's scopes repeat its linkage's, which Linkages reads; nothing reads this column. Writers stop here, and a
-- later migration drops it.
ALTER TABLE mcp_oauth_token_state ALTER COLUMN scope DROP NOT NULL,
    DROP CONSTRAINT mcp_oauth_token_state_scope_json_not_null;
