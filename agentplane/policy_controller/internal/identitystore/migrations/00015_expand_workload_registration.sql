-- +goose Up
SET LOCAL lock_timeout = '5s';

ALTER TABLE workload_registration
    ADD COLUMN subject_identity_name text,
    ADD COLUMN subject_identity_uid uuid,
    ADD COLUMN object_json json,
    ADD CONSTRAINT workload_registration_subject_name_required
        CHECK (subject_identity_name IS NOT NULL AND subject_identity_name <> '') NOT VALID,
    ADD CONSTRAINT workload_registration_json_required
        CHECK (object_json IS NOT NULL AND json_typeof(object_json) = 'object') NOT VALID;

-- Legacy replicas write only object. Mirror both representations until every
-- supported serving binary supplies the typed pair in its own writes.
-- +goose StatementBegin
CREATE FUNCTION workload_registration_mirror_object() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    subject_uid_text text;
BEGIN
    NEW.subject_identity_name := NEW.object #>> '{spec,subject,identity,name}';
    subject_uid_text := NULLIF(NEW.object #>> '{spec,subject,identity,uid}', '');
    NEW.subject_identity_uid := subject_uid_text::uuid;
    -- The old guard compares text against a canonical UUID. Do not silently
    -- change which Identity a noncanonical legacy write would protect.
    IF NEW.subject_identity_uid::text IS DISTINCT FROM subject_uid_text THEN
        RAISE EXCEPTION 'workload registration has a noncanonical subject UID';
    END IF;
    NEW.object_json := NEW.object::json;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER workload_registration_mirror_object
    BEFORE INSERT OR UPDATE ON workload_registration
    FOR EACH ROW EXECUTE FUNCTION workload_registration_mirror_object();
