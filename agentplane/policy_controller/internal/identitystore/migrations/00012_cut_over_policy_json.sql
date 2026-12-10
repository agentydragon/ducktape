-- +goose Up
LOCK TABLE policy_object IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER policy_object_mirror_json ON policy_object;
ALTER TABLE policy_object ALTER COLUMN object_json SET NOT NULL, ALTER COLUMN object DROP NOT NULL;
ALTER TABLE policy_object RENAME COLUMN object TO binding_compat_jsonb;
ALTER TABLE policy_object RENAME COLUMN object_json TO object;

-- Keep the existing database checks that refuse retired PolicyBinding conditions
-- from old replicas. The old metrics query also reads JSON within PolicyBindings
-- only, so they must remain jsonb-compatible through this roll.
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
UPDATE policy_object SET binding_compat_jsonb = NULL WHERE kind = 'PolicySet';

-- +goose Down
-- Fail the downgrade atomically if a raw PolicySet cannot fit in jsonb.
LOCK TABLE policy_object IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER policy_binding_compat ON policy_object;
DROP FUNCTION policy_binding_compat();
UPDATE policy_object SET binding_compat_jsonb = object::jsonb;
ALTER TABLE policy_object RENAME COLUMN object TO object_json;
ALTER TABLE policy_object RENAME COLUMN binding_compat_jsonb TO object;
ALTER TABLE policy_object ALTER COLUMN object SET NOT NULL, ALTER COLUMN object_json DROP NOT NULL;
CREATE TRIGGER policy_object_mirror_json BEFORE INSERT OR UPDATE OF object, kind ON policy_object
FOR EACH ROW EXECUTE FUNCTION policy_object_mirror_json();
