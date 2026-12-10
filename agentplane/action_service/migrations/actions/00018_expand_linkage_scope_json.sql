-- +goose Up
-- Scope arrays are read whole; SQL does not filter on their elements.
ALTER TABLE mcp_linkage_flow ADD COLUMN scopes_json json;
-- +goose StatementBegin
CREATE FUNCTION mcp_linkage_flow_mirror_scope_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.scopes_json := NEW.scopes::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER mcp_linkage_flow_mirror_scope_json BEFORE INSERT OR UPDATE OF scopes ON mcp_linkage_flow
FOR EACH ROW EXECUTE FUNCTION mcp_linkage_flow_mirror_scope_json();

ALTER TABLE mcp_oauth_token_state ADD COLUMN scope_json json;
-- +goose StatementBegin
CREATE FUNCTION mcp_oauth_token_state_mirror_scope_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.scope_json := NEW.scope::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER mcp_oauth_token_state_mirror_scope_json BEFORE INSERT OR UPDATE OF scope ON mcp_oauth_token_state
FOR EACH ROW EXECUTE FUNCTION mcp_oauth_token_state_mirror_scope_json();

ALTER TABLE mcp_server_linkage ADD COLUMN scopes_json json;
-- +goose StatementBegin
CREATE FUNCTION mcp_server_linkage_mirror_scope_json() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.scopes_json := NEW.scopes::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER mcp_server_linkage_mirror_scope_json BEFORE INSERT OR UPDATE OF scopes ON mcp_server_linkage
FOR EACH ROW EXECUTE FUNCTION mcp_server_linkage_mirror_scope_json();

-- +goose Down
DROP TRIGGER mcp_linkage_flow_mirror_scope_json ON mcp_linkage_flow;
DROP FUNCTION mcp_linkage_flow_mirror_scope_json();
ALTER TABLE mcp_linkage_flow DROP COLUMN scopes_json;
DROP TRIGGER mcp_oauth_token_state_mirror_scope_json ON mcp_oauth_token_state;
DROP FUNCTION mcp_oauth_token_state_mirror_scope_json();
ALTER TABLE mcp_oauth_token_state DROP COLUMN scope_json;
DROP TRIGGER mcp_server_linkage_mirror_scope_json ON mcp_server_linkage;
DROP FUNCTION mcp_server_linkage_mirror_scope_json();
ALTER TABLE mcp_server_linkage DROP COLUMN scopes_json;
