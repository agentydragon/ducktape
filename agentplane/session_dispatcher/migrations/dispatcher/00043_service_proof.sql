-- +goose Up
-- Old readers reject a service proof alongside an actor/creator Identity. Keep
-- the delegated Identity separate from both workload and execution Identities.
ALTER TABLE dispatch
    ADD COLUMN service_spiffe_id text,
    ADD COLUMN delegated_identity_name text,
    ADD COLUMN delegated_identity_uid uuid,
    ADD COLUMN action_request_id uuid,
    ADD COLUMN action_execution_id uuid,
    ADD CONSTRAINT ck_dispatch_service_proof CHECK (
        (service_spiffe_id IS NULL OR (
            service_spiffe_id ~ '^spiffe://agentplane/[a-z0-9-]+$' AND actor_identity_name IS NULL))
        AND (num_nonnulls(delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id) = 0
            OR (service_spiffe_id IS NOT NULL AND delegated_identity_name <> '' AND
                num_nonnulls(delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id) = 4))
    ) NOT VALID;

ALTER TABLE session
    ADD COLUMN service_spiffe_id text,
    ADD COLUMN delegated_identity_name text,
    ADD COLUMN delegated_identity_uid uuid,
    ADD COLUMN action_request_id uuid,
    ADD COLUMN action_execution_id uuid,
    ADD CONSTRAINT ck_session_service_proof CHECK (
        (service_spiffe_id IS NULL OR (
            service_spiffe_id ~ '^spiffe://agentplane/[a-z0-9-]+$' AND creator_identity_name IS NULL))
        AND (num_nonnulls(delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id) = 0
            OR (service_spiffe_id IS NOT NULL AND delegated_identity_name <> '' AND
                num_nonnulls(delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id) = 4))
    ) NOT VALID;

-- Keep the exact encoding/json field names expected by rollback readers.
-- +goose StatementBegin
CREATE FUNCTION dispatcher_legacy_proof(actor text, name text, uid uuid, request_id uuid, execution_id uuid)
RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE
        WHEN actor IS NULL THEN NULL
        WHEN name IS NULL THEN jsonb_build_object('actor_spiffe_id', actor)
        ELSE jsonb_build_object('actor_spiffe_id', actor,
            'identity', jsonb_build_object('name', name, 'uid', uid),
            'action', jsonb_build_object('RequestID', request_id, 'ExecutionID', execution_id))
    END
$$;
-- +goose StatementEnd

-- Check every historical proof before casting. Require an exact round trip
-- so an unknown key, missing field or noncanonical ID cannot disappear.
-- +goose StatementBegin
DO $$
DECLARE
    invalid_dispatch bigint;
    invalid_session bigint;
    canonical_uuid constant text := '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$';
BEGIN
    WITH proofs AS (
        SELECT 'dispatch' AS source, service_attribution AS proof FROM dispatch WHERE service_attribution IS NOT NULL
        UNION ALL
        SELECT 'session', service_attribution FROM session WHERE service_attribution IS NOT NULL
    ), fields AS (
        SELECT source, proof, proof->>'actor_spiffe_id' AS actor,
            proof#>>'{identity,name}' AS name, proof#>>'{identity,uid}' AS uid,
            proof#>>'{action,RequestID}' AS request_id, proof#>>'{action,ExecutionID}' AS execution_id
        FROM proofs
    )
    SELECT count(*) FILTER (WHERE source='dispatch'), count(*) FILTER (WHERE source='session')
    INTO invalid_dispatch, invalid_session FROM fields
    WHERE (actor ~ '^spiffe://agentplane/[a-z0-9-]+$' AND CASE
        WHEN name IS NULL THEN proof = dispatcher_legacy_proof(actor, NULL, NULL, NULL, NULL)
        WHEN name <> '' AND uid ~ canonical_uuid AND request_id ~ canonical_uuid AND execution_id ~ canonical_uuid
            THEN proof = dispatcher_legacy_proof(actor, name, uid::uuid, request_id::uuid, execution_id::uuid)
        ELSE false END) IS NOT TRUE;
    IF invalid_dispatch + invalid_session > 0 THEN
        RAISE EXCEPTION 'Invalid historical service proofs: dispatch=%, session=%. Check attribution before retrying.',
            invalid_dispatch, invalid_session;
    END IF;
END
$$;
-- +goose StatementEnd

-- Proofs are immutable after admission. Old binaries insert only JSON, new
-- ones only typed columns. Backfill uses the same projection as old inserts.
-- +goose StatementBegin
CREATE FUNCTION dispatcher_sync_service_proof() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.service_attribution IS NULL THEN
        NEW.service_attribution := dispatcher_legacy_proof(NEW.service_spiffe_id,
            NEW.delegated_identity_name, NEW.delegated_identity_uid, NEW.action_request_id, NEW.action_execution_id);
    ELSIF num_nonnulls(NEW.service_spiffe_id, NEW.delegated_identity_name, NEW.delegated_identity_uid,
                       NEW.action_request_id, NEW.action_execution_id) = 0 THEN
        NEW.service_spiffe_id := NEW.service_attribution->>'actor_spiffe_id';
        NEW.delegated_identity_name := NEW.service_attribution#>>'{identity,name}';
        NEW.delegated_identity_uid := (NEW.service_attribution#>>'{identity,uid}')::uuid;
        NEW.action_request_id := (NEW.service_attribution#>>'{action,RequestID}')::uuid;
        NEW.action_execution_id := (NEW.service_attribution#>>'{action,ExecutionID}')::uuid;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER dispatch_service_proof BEFORE INSERT OR UPDATE ON dispatch
    FOR EACH ROW WHEN (NEW.service_spiffe_id IS NULL AND NEW.service_attribution IS NOT NULL
                    OR NEW.service_spiffe_id IS NOT NULL AND NEW.service_attribution IS NULL)
    EXECUTE FUNCTION dispatcher_sync_service_proof();

CREATE TRIGGER session_service_proof BEFORE INSERT OR UPDATE ON session
    FOR EACH ROW WHEN (NEW.service_spiffe_id IS NULL AND NEW.service_attribution IS NOT NULL
                    OR NEW.service_spiffe_id IS NOT NULL AND NEW.service_attribution IS NULL)
    EXECUTE FUNCTION dispatcher_sync_service_proof();

-- Existing rows are checked after the batched backfill. Any writes during
-- migration already have to agree, including an old replica updating state.
ALTER TABLE dispatch ADD CONSTRAINT ck_dispatch_legacy_proof CHECK (
    service_attribution IS NOT DISTINCT FROM dispatcher_legacy_proof(service_spiffe_id,
        delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id)
) NOT VALID;
ALTER TABLE session ADD CONSTRAINT ck_session_legacy_proof CHECK (
    service_attribution IS NOT DISTINCT FROM dispatcher_legacy_proof(service_spiffe_id,
        delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id)
) NOT VALID;
