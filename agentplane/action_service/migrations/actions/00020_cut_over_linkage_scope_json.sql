-- +goose Up
LOCK TABLE mcp_linkage_flow, mcp_oauth_token_state, mcp_server_linkage IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER mcp_linkage_flow_mirror_scope_json ON mcp_linkage_flow;
ALTER TABLE mcp_linkage_flow ALTER COLUMN scopes_json SET NOT NULL, ALTER COLUMN scopes DROP NOT NULL;
ALTER TABLE mcp_linkage_flow RENAME COLUMN scopes TO scopes_jsonb;
ALTER TABLE mcp_linkage_flow RENAME COLUMN scopes_json TO scopes;

DROP TRIGGER mcp_oauth_token_state_mirror_scope_json ON mcp_oauth_token_state;
ALTER TABLE mcp_oauth_token_state ALTER COLUMN scope_json SET NOT NULL, ALTER COLUMN scope DROP NOT NULL;
ALTER TABLE mcp_oauth_token_state RENAME COLUMN scope TO scope_jsonb;
ALTER TABLE mcp_oauth_token_state RENAME COLUMN scope_json TO scope;

DROP TRIGGER mcp_server_linkage_mirror_scope_json ON mcp_server_linkage;
ALTER TABLE mcp_server_linkage ALTER COLUMN scopes_json SET NOT NULL, ALTER COLUMN scopes DROP NOT NULL;
ALTER TABLE mcp_server_linkage RENAME COLUMN scopes TO scopes_jsonb;
ALTER TABLE mcp_server_linkage RENAME COLUMN scopes_json TO scopes;

-- +goose Down
-- Every live value must fit jsonb for this transaction to succeed.
LOCK TABLE mcp_linkage_flow, mcp_oauth_token_state, mcp_server_linkage IN ACCESS EXCLUSIVE MODE;
UPDATE mcp_linkage_flow SET scopes_jsonb=scopes::jsonb;
ALTER TABLE mcp_linkage_flow RENAME COLUMN scopes TO scopes_json;
ALTER TABLE mcp_linkage_flow RENAME COLUMN scopes_jsonb TO scopes;
ALTER TABLE mcp_linkage_flow ALTER COLUMN scopes SET NOT NULL, ALTER COLUMN scopes_json DROP NOT NULL;
CREATE TRIGGER mcp_linkage_flow_mirror_scope_json BEFORE INSERT OR UPDATE OF scopes ON mcp_linkage_flow
FOR EACH ROW EXECUTE FUNCTION mcp_linkage_flow_mirror_scope_json();

UPDATE mcp_oauth_token_state SET scope_jsonb=scope::jsonb;
ALTER TABLE mcp_oauth_token_state RENAME COLUMN scope TO scope_json;
ALTER TABLE mcp_oauth_token_state RENAME COLUMN scope_jsonb TO scope;
ALTER TABLE mcp_oauth_token_state ALTER COLUMN scope SET NOT NULL, ALTER COLUMN scope_json DROP NOT NULL;
CREATE TRIGGER mcp_oauth_token_state_mirror_scope_json BEFORE INSERT OR UPDATE OF scope ON mcp_oauth_token_state
FOR EACH ROW EXECUTE FUNCTION mcp_oauth_token_state_mirror_scope_json();

UPDATE mcp_server_linkage SET scopes_jsonb=scopes::jsonb;
ALTER TABLE mcp_server_linkage RENAME COLUMN scopes TO scopes_json;
ALTER TABLE mcp_server_linkage RENAME COLUMN scopes_jsonb TO scopes;
ALTER TABLE mcp_server_linkage ALTER COLUMN scopes SET NOT NULL, ALTER COLUMN scopes_json DROP NOT NULL;
CREATE TRIGGER mcp_server_linkage_mirror_scope_json BEFORE INSERT OR UPDATE OF scopes ON mcp_server_linkage
FOR EACH ROW EXECUTE FUNCTION mcp_server_linkage_mirror_scope_json();
