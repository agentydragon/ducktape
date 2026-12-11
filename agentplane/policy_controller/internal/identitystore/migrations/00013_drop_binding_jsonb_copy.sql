-- +goose Up
SET LOCAL lock_timeout = '5s';
LOCK TABLE policy_object IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER policy_binding_compat ON policy_object;
DROP FUNCTION policy_binding_compat();
-- Preserve the prior JSONPath checks exactly. Only bindings need the cast.
ALTER TABLE policy_object
    DROP CONSTRAINT policy_binding_egress_ready_retired,
    DROP CONSTRAINT policy_binding_actions_ready_retired,
    DROP COLUMN binding_compat_jsonb,
    ADD CONSTRAINT policy_binding_egress_ready_retired CHECK (
        CASE WHEN kind = 'PolicyBinding' THEN
            NOT jsonb_path_exists(object::jsonb, '$.status.conditions[*] ? (@.type == "EgressReady")')
        ELSE TRUE END
    ) NOT VALID,
    ADD CONSTRAINT policy_binding_actions_ready_retired CHECK (
        CASE WHEN kind = 'PolicyBinding' THEN
            NOT jsonb_path_exists(object::jsonb, '$.status.conditions[*] ? (@.type == "ActionsReady")')
        ELSE TRUE END
    ) NOT VALID;

-- Use the authoritative document for the expiry projection. PolicySets can
-- contain opaque schema values and never need to be decoded by this trigger.
-- +goose StatementBegin
CREATE FUNCTION policy_binding_project_expiry() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.binding_expires_at := CASE WHEN NEW.kind = 'PolicyBinding'
        THEN (NEW.object #>> '{spec,expiresAt}')::timestamptz END;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER policy_binding_project_expiry BEFORE INSERT OR UPDATE OF object, kind ON policy_object
FOR EACH ROW EXECUTE FUNCTION policy_binding_project_expiry();

-- +goose Down
SET LOCAL lock_timeout = '5s';
LOCK TABLE policy_object IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER policy_binding_project_expiry ON policy_object;
DROP FUNCTION policy_binding_project_expiry();
ALTER TABLE policy_object
    DROP CONSTRAINT policy_binding_egress_ready_retired,
    DROP CONSTRAINT policy_binding_actions_ready_retired,
    ADD COLUMN binding_compat_jsonb jsonb;
UPDATE policy_object SET binding_compat_jsonb = object::jsonb WHERE kind = 'PolicyBinding';
ALTER TABLE policy_object
    ADD CONSTRAINT policy_binding_egress_ready_retired CHECK (
        kind <> 'PolicyBinding' OR NOT jsonb_path_exists(binding_compat_jsonb, '$.status.conditions[*] ? (@.type == "EgressReady")')
    ),
    ADD CONSTRAINT policy_binding_actions_ready_retired CHECK (
        kind <> 'PolicyBinding' OR NOT jsonb_path_exists(binding_compat_jsonb, '$.status.conditions[*] ? (@.type == "ActionsReady")')
    );
-- +goose StatementBegin
CREATE FUNCTION policy_binding_compat() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.kind = 'PolicyBinding' THEN
        NEW.binding_compat_jsonb := NEW.object::jsonb;
        NEW.binding_expires_at := (NEW.binding_compat_jsonb #>> '{spec,expiresAt}')::timestamptz;
    ELSE
        NEW.binding_compat_jsonb := NULL;
        NEW.binding_expires_at := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE TRIGGER policy_binding_compat BEFORE INSERT OR UPDATE OF object, kind ON policy_object
FOR EACH ROW EXECUTE FUNCTION policy_binding_compat();
