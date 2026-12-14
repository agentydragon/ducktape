-- +goose Up
-- Roll back the transaction before retiring the legacy readers if consent
-- history would be hidden. The baseline already requires bound_caller IS NULL.
LOCK TABLE external_connection, external_connection_grant, connection_enrollment IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM external_connection WHERE legacy_bound_caller IS NOT NULL)
        OR EXISTS (SELECT FROM external_connection_grant WHERE original_caller IS NOT NULL)
        OR EXISTS (SELECT FROM connection_enrollment WHERE caller IS NOT NULL) THEN
        RAISE EXCEPTION 'Migrate legacy MCP ServiceAccount consent before installing typed Identity references';
    END IF;
END
$$;
-- +goose StatementEnd

-- The old Go codec writes exactly these two keys. Require a lossless round
-- trip for every stored snapshot, including the UUID spelling. SQL NULL is
-- the only representation of an absent Identity.
-- +goose StatementBegin
CREATE FUNCTION mcp_identity_document(identity_name text, identity_uid uuid)
RETURNS jsonb LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT jsonb_build_object('name', identity_name, 'uid', identity_uid)
$$;
-- +goose StatementEnd

-- Writers change either the document (old) or the pair (new). On insert
-- the OLD fields are null. If both change, the equality check below requires
-- agreement. Only the reference columns participate in the conversion.

ALTER TABLE external_connection
    ADD COLUMN bound_identity_name text,
    ADD COLUMN bound_identity_uid uuid,
    ADD CONSTRAINT external_connection_no_legacy_caller CHECK (legacy_bound_caller IS NULL),
    ADD CONSTRAINT bound_identity_complete CHECK (
        (bound_identity_name IS NULL) = (bound_identity_uid IS NULL)
        AND bound_identity_name IS DISTINCT FROM ''
    );

UPDATE external_connection
SET bound_identity_name = bound_identity->>'name', bound_identity_uid = (bound_identity->>'uid')::uuid
WHERE bound_identity IS NOT NULL;

ALTER TABLE external_connection ADD CONSTRAINT bound_identity_matches_document CHECK (
    bound_identity IS NOT DISTINCT FROM mcp_identity_document(bound_identity_name, bound_identity_uid)
);

-- +goose StatementBegin
CREATE FUNCTION sync_bound_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.bound_identity IS NOT DISTINCT FROM OLD.bound_identity THEN
        NEW.bound_identity := mcp_identity_document(NEW.bound_identity_name, NEW.bound_identity_uid);
    ELSIF (NEW.bound_identity_name, NEW.bound_identity_uid) IS NOT DISTINCT FROM
          (OLD.bound_identity_name, OLD.bound_identity_uid) THEN
        NEW.bound_identity_name := NEW.bound_identity->>'name';
        NEW.bound_identity_uid := (NEW.bound_identity->>'uid')::uuid;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER sync_bound_identity
    BEFORE INSERT OR UPDATE OF bound_identity, bound_identity_name, bound_identity_uid
    ON external_connection FOR EACH ROW EXECUTE FUNCTION sync_bound_identity();

ALTER TABLE external_connection_grant
    ADD COLUMN original_identity_name text,
    ADD COLUMN original_identity_uid uuid,
    ADD CONSTRAINT external_connection_grant_no_legacy_caller CHECK (original_caller IS NULL),
    ADD CONSTRAINT original_identity_complete CHECK (
        (original_identity_name IS NULL) = (original_identity_uid IS NULL)
        AND original_identity_name IS DISTINCT FROM ''
    );

UPDATE external_connection_grant
SET original_identity_name = original_identity->>'name', original_identity_uid = (original_identity->>'uid')::uuid
WHERE original_identity IS NOT NULL;

ALTER TABLE external_connection_grant ADD CONSTRAINT original_identity_matches_document CHECK (
    original_identity IS NOT DISTINCT FROM mcp_identity_document(original_identity_name, original_identity_uid)
);

-- +goose StatementBegin
CREATE FUNCTION sync_original_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.original_identity IS NOT DISTINCT FROM OLD.original_identity THEN
        NEW.original_identity := mcp_identity_document(NEW.original_identity_name, NEW.original_identity_uid);
    ELSIF (NEW.original_identity_name, NEW.original_identity_uid) IS NOT DISTINCT FROM
          (OLD.original_identity_name, OLD.original_identity_uid) THEN
        NEW.original_identity_name := NEW.original_identity->>'name';
        NEW.original_identity_uid := (NEW.original_identity->>'uid')::uuid;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER sync_original_identity
    BEFORE INSERT OR UPDATE OF original_identity, original_identity_name, original_identity_uid
    ON external_connection_grant FOR EACH ROW EXECUTE FUNCTION sync_original_identity();

ALTER TABLE connection_enrollment
    ADD COLUMN caller_identity_name text,
    ADD COLUMN caller_identity_uid uuid,
    ADD CONSTRAINT connection_enrollment_no_legacy_caller CHECK (caller IS NULL),
    ADD CONSTRAINT caller_identity_complete CHECK (
        (caller_identity_name IS NULL) = (caller_identity_uid IS NULL)
        AND caller_identity_name IS DISTINCT FROM ''
    );

UPDATE connection_enrollment
SET caller_identity_name = caller_identity->>'name', caller_identity_uid = (caller_identity->>'uid')::uuid
WHERE caller_identity IS NOT NULL;

ALTER TABLE connection_enrollment ADD CONSTRAINT caller_identity_matches_document CHECK (
    caller_identity IS NOT DISTINCT FROM mcp_identity_document(caller_identity_name, caller_identity_uid)
);

-- +goose StatementBegin
CREATE FUNCTION sync_caller_identity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.caller_identity IS NOT DISTINCT FROM OLD.caller_identity THEN
        NEW.caller_identity := mcp_identity_document(NEW.caller_identity_name, NEW.caller_identity_uid);
    ELSIF (NEW.caller_identity_name, NEW.caller_identity_uid) IS NOT DISTINCT FROM
          (OLD.caller_identity_name, OLD.caller_identity_uid) THEN
        NEW.caller_identity_name := NEW.caller_identity->>'name';
        NEW.caller_identity_uid := (NEW.caller_identity->>'uid')::uuid;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER sync_caller_identity
    BEFORE INSERT OR UPDATE OF caller_identity, caller_identity_name, caller_identity_uid
    ON connection_enrollment FOR EACH ROW EXECUTE FUNCTION sync_caller_identity();
