-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Migration 30 can leave mismatched pairs inert. Keep their status and
-- removal paths usable, but require complete pins on every spec change.
-- +goose StatementBegin
CREATE FUNCTION check_role_pins() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    spec json;
BEGIN
    spec := policy_pin_spec(NEW.object);
    -- The controller can reorder fields when re-encoding a migrated grant.
    IF TG_OP = 'UPDATE' AND OLD.kind = NEW.kind
        AND policy_pin_spec(OLD.object)::jsonb = spec::jsonb THEN
        RETURN NEW;
    END IF;
    IF policy_uid_list(spec->'roleSetRefs') IS NOT TRUE
       OR spec->'roleSets' IS NOT NULL OR spec->'roleSetUids' IS NOT NULL THEN
        RAISE check_violation USING CONSTRAINT = 'service_account_grant_pins',
            MESSAGE = 'ServiceAccountGrant requires UID-only role set references';
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER service_account_grant_pins BEFORE INSERT OR UPDATE OF object, kind ON policy_object
FOR EACH ROW WHEN (NEW.kind = 'ServiceAccountGrant') EXECUTE FUNCTION check_role_pins();

-- +goose Down
DROP TRIGGER service_account_grant_pins ON policy_object;
DROP FUNCTION check_role_pins();
