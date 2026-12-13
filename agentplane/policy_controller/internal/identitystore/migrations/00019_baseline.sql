-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $$
DECLARE
    version bigint := (SELECT max(version_id) FROM policy_controller_goose_version WHERE is_applied);
BEGIN
    IF version = 18 AND to_regclass('workload_registration_live_typed_subject') IS NOT NULL THEN
        ALTER TABLE policy_object
            DROP CONSTRAINT policy_binding_egress_ready_retired,
            DROP CONSTRAINT policy_binding_actions_ready_retired,
            ADD COLUMN binding_projection_supplied boolean NOT NULL DEFAULT false;
    ELSIF version = 0 THEN
        -- Updating one shared counter makes revisions follow commit order.
        CREATE TABLE identity_revision (
            singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
            revision bigint NOT NULL CHECK (revision >= 0)
        );
        INSERT INTO identity_revision (singleton, revision) VALUES (true, 0);

        -- A deleted Identity stays as a tombstone (deleted_at set) so revisions stay comparable across restarts.
        CREATE TABLE identity (
            uid uuid PRIMARY KEY,
            name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 253),
            description text NOT NULL,
            idempotency_key text UNIQUE CHECK (char_length(idempotency_key) BETWEEN 1 AND 200),
            -- Digest of the rest of the keyed request; set exactly when idempotency_key is.
            request_digest text,
            revision bigint NOT NULL CHECK (revision >= 1),
            created_at timestamptz NOT NULL,
            deleted_at timestamptz,
            CHECK ((idempotency_key IS NULL) = (request_digest IS NULL))
        );
        -- A name has at most one live incarnation.
        CREATE UNIQUE INDEX identity_live_name ON identity (name) WHERE deleted_at IS NULL;
        CREATE INDEX identity_revision_order ON identity (revision);

        -- An owner's hold on one Identity incarnation; any claim blocks DeleteIdentity.
        CREATE TABLE identity_claim (
            identity_uid uuid NOT NULL REFERENCES identity (uid),
            owner_kind text NOT NULL CHECK (owner_kind IN ('sandbox', 'session', 'connection')),
            claim_key text NOT NULL CHECK (claim_key <> ''),
            registered_at timestamptz NOT NULL,
            PRIMARY KEY (identity_uid, owner_kind, claim_key)
        );

        -- At most one replica holds the lease for a named background job.
        CREATE TABLE singleton_lease (
            name text PRIMARY KEY CHECK (name <> ''),
            holder uuid NOT NULL,
            expires_at timestamptz NOT NULL
        );

        CREATE TABLE policy_revision (
            singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
            revision bigint NOT NULL CHECK (revision >= 0)
        );
        INSERT INTO policy_revision (revision) VALUES (0);

        CREATE TABLE policy_object (
            kind text NOT NULL CHECK (kind IN (
                'PolicyBinding', 'PolicySet', 'ManagedServiceAccount',
                'ServiceAccountGrant', 'KubernetesRoleSet', 'EgressCredential'
            )),
            name text NOT NULL,
            uid uuid NOT NULL UNIQUE,
            revision bigint NOT NULL,
            identity_uid uuid REFERENCES identity (uid),
            identity_owned boolean NOT NULL DEFAULT false,
            object json NOT NULL,
            binding_expires_at timestamptz,
            binding_projection_supplied boolean NOT NULL DEFAULT false,
            PRIMARY KEY (kind, name),
            CHECK (identity_uid IS NULL OR kind = 'PolicyBinding'),
            CHECK (NOT identity_owned OR identity_uid IS NOT NULL)
        );
        CREATE INDEX policy_object_identity ON policy_object (identity_uid) WHERE identity_uid IS NOT NULL;

        -- Keep a successful create's key after deletion so that retries cannot claim a replacement.
        CREATE TABLE policy_create_key (
            kind text NOT NULL CHECK (kind IN (
                'PolicyBinding', 'PolicySet', 'ManagedServiceAccount',
                'ServiceAccountGrant', 'KubernetesRoleSet', 'EgressCredential'
            )),
            name text NOT NULL,
            caller text NOT NULL,
            key text NOT NULL CHECK (char_length(key) BETWEEN 1 AND 200),
            digest text NOT NULL,
            record_uid uuid NOT NULL,
            PRIMARY KEY (kind, name, caller, key)
        );

        -- Installing this schema does not copy Kubernetes data or select a new authority.
        CREATE TABLE workload_registration_authority (
            singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
            epoch bigint NOT NULL CHECK (epoch > 0),
            phase text NOT NULL CHECK (phase IN ('kubernetes', 'postgres', 'frozen')),
            source_revision text NOT NULL DEFAULT ''
        );
        INSERT INTO workload_registration_authority (epoch, phase) VALUES (1, 'kubernetes');

        CREATE TABLE workload_registration (
            namespace text NOT NULL CHECK (namespace <> ''),
            name text NOT NULL CHECK (name <> ''),
            uid uuid PRIMARY KEY,
            revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
            revoked boolean NOT NULL DEFAULT false,
            subject_identity_name text NOT NULL
                CONSTRAINT workload_registration_subject_name_required CHECK (subject_identity_name <> ''),
            subject_identity_uid uuid,
            object json NOT NULL CONSTRAINT workload_registration_json_required CHECK (json_typeof(object) = 'object')
        );
        CREATE UNIQUE INDEX workload_registration_live_name ON workload_registration (namespace, name) WHERE NOT revoked;
        CREATE INDEX workload_registration_live_typed_subject
            ON workload_registration (subject_identity_name, subject_identity_uid) WHERE NOT revoked;

        -- Do not accept an issuer accidentally reusing a retired identifier. Uniqueness
        -- is scoped to the exact URI because the verifier matches the full URI.
        CREATE TABLE workload_registration_issued_uri (
            uri text PRIMARY KEY,
            registration_uid uuid NOT NULL REFERENCES workload_registration (uid)
        );
    ELSE
        RAISE EXCEPTION 'expected an empty database or Policy v18 with typed registration subjects, found version %', version;
    END IF;
END;
$$;
-- +goose StatementEnd

-- Older writers still rely on the trigger to project expiry and guard retired conditions.
-- The flag is consumed by the trigger and never stored as true.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION policy_binding_project_expiry() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    legacy_binding jsonb;
BEGIN
    IF NEW.kind <> 'PolicyBinding' THEN
        NEW.binding_expires_at := NULL;
    ELSIF NOT NEW.binding_projection_supplied THEN
        legacy_binding := NEW.object::jsonb;
        IF jsonb_path_exists(legacy_binding, '$.status.conditions[*] ? (@.type == "EgressReady")') THEN
            RAISE check_violation USING CONSTRAINT = 'policy_binding_egress_ready_retired';
        END IF;
        IF jsonb_path_exists(legacy_binding, '$.status.conditions[*] ? (@.type == "ActionsReady")') THEN
            RAISE check_violation USING CONSTRAINT = 'policy_binding_actions_ready_retired';
        END IF;
        NEW.binding_expires_at := (legacy_binding #>> '{spec,expiresAt}')::timestamptz;
    END IF;
    NEW.binding_projection_supplied := false;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER policy_binding_project_expiry BEFORE INSERT OR UPDATE OF object, kind ON policy_object
FOR EACH ROW EXECUTE FUNCTION policy_binding_project_expiry();
