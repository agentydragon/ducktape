-- +goose Up
-- The Dispatcher records Identities by UID alone, so the next release can stop writing the stored names.
ALTER TABLE session_record
    DROP CONSTRAINT ck_session_creator_identity,
    DROP CONSTRAINT ck_session_execution_identity,
    DROP CONSTRAINT ck_session_service_proof,
    ADD CONSTRAINT ck_session_creator_identity CHECK (
        (creator_identity_pod_name IS NULL) = (creator_identity_pod_uid IS NULL)
        AND (creator_identity_pod_name IS NULL OR creator_identity_uid IS NOT NULL)),
    ADD CONSTRAINT ck_session_service_proof CHECK (
        (service_spiffe_id IS NULL OR (service_spiffe_id ~ '^spiffe://agentplane/[a-z0-9-]+$' AND creator_identity_uid IS NULL))
        AND (num_nonnulls(delegated_identity_uid, action_request_id, action_execution_id) = 0
            OR (service_spiffe_id IS NOT NULL AND num_nonnulls(delegated_identity_uid, action_request_id, action_execution_id) = 3)));
ALTER TABLE dispatch_record
    DROP CONSTRAINT ck_dispatch_actor_identity,
    DROP CONSTRAINT ck_dispatch_service_proof,
    ADD CONSTRAINT ck_dispatch_actor_identity CHECK (
        (actor_identity_pod_name IS NULL) = (actor_identity_pod_uid IS NULL)
        AND (actor_identity_pod_name IS NULL OR actor_identity_uid IS NOT NULL)),
    ADD CONSTRAINT ck_dispatch_service_proof CHECK (
        (service_spiffe_id IS NULL OR (service_spiffe_id ~ '^spiffe://agentplane/[a-z0-9-]+$' AND actor_identity_uid IS NULL))
        AND (num_nonnulls(delegated_identity_uid, action_request_id, action_execution_id) = 0
            OR (service_spiffe_id IS NOT NULL AND num_nonnulls(delegated_identity_uid, action_request_id, action_execution_id) = 3)));

-- Session watches route an Identity's changes by its UID alone.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.version_session_write() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    BEGIN
        -- The counter's row lock lasts until commit. A sequence alone lets a later
        -- version commit first and advance a reader past an uncommitted change.
        UPDATE session_watch_version SET version = version + 1
            WHERE singleton RETURNING version INTO NEW.version;
        PERFORM pg_notify('agentplane_dispatcher_session', 'all');
        PERFORM pg_notify('agentplane_dispatcher_session', 'identity:' || NEW.execution_identity_uid::text);
        RETURN NEW;
    END;
    $$;
-- +goose StatementEnd
