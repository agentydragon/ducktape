-- +goose Up
-- Live rows hold their registration in typed columns; revoked rows are tombstones that keep
-- only uid, for workload_registration_issued_uri.
ALTER TABLE workload_registration
    ADD COLUMN generation bigint,
    ADD COLUMN environment_name text,
    ADD COLUMN environment_uid text,
    ADD COLUMN action_box_identity_name text,
    ADD COLUMN action_box_identity_uid text,
    ADD COLUMN standing_declaration_uid text,
    ADD COLUMN vmi_uid text,
    ADD COLUMN pod_name text,
    ADD COLUMN pod_uid text,
    ADD COLUMN observed_generation bigint,
    ADD COLUMN credential_id text,
    ADD COLUMN secret_name text,
    ADD COLUMN accepted_pod_uid text,
    ADD COLUMN accepted_vmi_uid text,
    ADD COLUMN ready boolean,
    ADD COLUMN ready_reason text,
    ADD COLUMN ready_message text;

-- +goose StatementBegin
DO $$
DECLARE
    unrepresentable text;
BEGIN
    SELECT string_agg(namespace || '/' || name, ', ') INTO unrepresentable
    FROM workload_registration r
    WHERE NOT revoked AND (
        EXISTS (
            SELECT FROM json_object_keys(coalesce(object #> '{metadata,labels}', '{}')) k
            WHERE k NOT IN (
                'agentplane.allegedly.works/sandbox',
                'agentplane.allegedly.works/sandbox-uid',
                'agentplane.allegedly.works/unowned-workload-credential',
                'agentplane.allegedly.works/standing-workload-declaration-uid',
                'sandbox-actions.agentplane.allegedly.works/caller-identity',
                'sandbox-actions.agentplane.allegedly.works/caller-identity-uid'))
        OR (object #>> '{metadata,labels,agentplane.allegedly.works/unowned-workload-credential}' IS NULL)
            <> (object #>> '{metadata,labels,agentplane.allegedly.works/sandbox-uid}' IS NOT NULL)
        OR coalesce(object #>> '{metadata,labels,agentplane.allegedly.works/unowned-workload-credential}', 'true') <> 'true'
        OR object #> '{spec,binding,podUID}' IS NOT NULL AND (
            object #> '{spec,binding,vmiUID}' IS NOT NULL
            OR object #>> '{spec,pod,uid}' IS DISTINCT FROM object #>> '{spec,binding,podUID}')
        OR object #> '{spec,binding}' IS NULL AND object #> '{spec,pod}' IS NOT NULL
        OR object #> '{status,acceptedBinding,podUID}' IS NOT NULL
            AND object #> '{status,acceptedBinding,vmiUID}' IS NOT NULL
        OR EXISTS (
            SELECT FROM json_array_elements(coalesce(object #> '{status,conditions}', '[]')) c
            WHERE c->>'type' <> 'Ready')
        OR json_array_length(coalesce(object #> '{status,conditions}', '[]')) > 1
        OR object #>> '{status,uri}' IS DISTINCT FROM
            'spiffe://agentplane/' || namespace || '/' || name || '/' || (object #>> '{status,credentialID}'));
    IF unrepresentable IS NOT NULL THEN
        RAISE EXCEPTION 'workload registrations without a typed form: %', unrepresentable;
    END IF;
END;
$$;
-- +goose StatementEnd

UPDATE workload_registration SET
    generation = (object #>> '{metadata,generation}')::bigint,
    environment_name = object #>> '{metadata,labels,agentplane.allegedly.works/sandbox}',
    environment_uid = object #>> '{metadata,labels,agentplane.allegedly.works/sandbox-uid}',
    action_box_identity_name = object #>> '{metadata,labels,sandbox-actions.agentplane.allegedly.works/caller-identity}',
    action_box_identity_uid = object #>> '{metadata,labels,sandbox-actions.agentplane.allegedly.works/caller-identity-uid}',
    standing_declaration_uid = object #>> '{metadata,labels,agentplane.allegedly.works/standing-workload-declaration-uid}',
    vmi_uid = object #>> '{spec,binding,vmiUID}',
    pod_name = object #>> '{spec,pod,name}',
    pod_uid = object #>> '{spec,pod,uid}',
    observed_generation = (object #>> '{status,observedGeneration}')::bigint,
    credential_id = object #>> '{status,credentialID}',
    secret_name = object #>> '{status,secretName}',
    accepted_pod_uid = object #>> '{status,acceptedBinding,podUID}',
    accepted_vmi_uid = object #>> '{status,acceptedBinding,vmiUID}',
    ready = (object #>> '{status,conditions,0,status}') = 'True',
    ready_reason = object #>> '{status,conditions,0,reason}',
    ready_message = coalesce(object #>> '{status,conditions,0,message}',
        CASE WHEN object #> '{status,conditions,0}' IS NOT NULL THEN '' END)
WHERE NOT revoked;

ALTER TABLE workload_registration
    ADD CONSTRAINT workload_registration_generation CHECK (revoked OR generation > 0),
    ADD CONSTRAINT workload_registration_one_holder CHECK (
        revoked OR num_nonnulls(environment_uid, action_box_identity_uid, standing_declaration_uid) = 1),
    ADD CONSTRAINT workload_registration_environment CHECK (
        (environment_name IS NULL) = (environment_uid IS NULL) AND environment_name <> '' AND environment_uid <> ''),
    ADD CONSTRAINT workload_registration_action_box CHECK (
        (action_box_identity_name IS NULL) = (action_box_identity_uid IS NULL)
        AND action_box_identity_name <> '' AND action_box_identity_uid <> ''),
    ADD CONSTRAINT workload_registration_standing CHECK (standing_declaration_uid <> ''),
    ADD CONSTRAINT workload_registration_pod CHECK (
        (pod_name IS NULL) = (pod_uid IS NULL) AND pod_name <> '' AND pod_uid <> '' AND vmi_uid <> ''),
    ADD CONSTRAINT workload_registration_report CHECK (
        observed_generation > 0 AND credential_id <> '' AND secret_name <> ''
        AND accepted_pod_uid <> '' AND accepted_vmi_uid <> ''
        AND num_nonnulls(accepted_pod_uid, accepted_vmi_uid) <= 1
        AND (ready IS NULL) = (ready_reason IS NULL) AND (ready IS NULL) = (ready_message IS NULL)
        AND ready_reason <> '');

-- +goose StatementBegin
-- Replicas from before this migration read object and write only object. Keep object current
-- for their reads, and refuse their writes: a write they make would bypass the typed columns.
CREATE FUNCTION workload_registration_legacy_object() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'INSERT' AND NEW.object IS NOT NULL AND NOT NEW.revoked
       OR TG_OP = 'UPDATE' AND NEW.object::text IS DISTINCT FROM OLD.object::text THEN
        RAISE check_violation USING CONSTRAINT = 'workload_registration_typed_writer',
            MESSAGE = 'workload registrations are written through their typed columns';
    END IF;
    IF NEW.revoked THEN
        RETURN NEW;
    END IF;
    NEW.object := json_strip_nulls(json_build_object(
        'metadata', json_build_object(
            'name', NEW.name, 'namespace', NEW.namespace, 'uid', NEW.uid, 'generation', NEW.generation,
            'labels', CASE
                WHEN NEW.environment_uid IS NOT NULL THEN json_build_object(
                    'agentplane.allegedly.works/sandbox', NEW.environment_name,
                    'agentplane.allegedly.works/sandbox-uid', NEW.environment_uid)
                WHEN NEW.action_box_identity_uid IS NOT NULL THEN json_build_object(
                    'agentplane.allegedly.works/unowned-workload-credential', 'true',
                    'sandbox-actions.agentplane.allegedly.works/caller-identity', NEW.action_box_identity_name,
                    'sandbox-actions.agentplane.allegedly.works/caller-identity-uid', NEW.action_box_identity_uid)
                ELSE json_build_object(
                    'agentplane.allegedly.works/unowned-workload-credential', 'true',
                    'agentplane.allegedly.works/standing-workload-declaration-uid', NEW.standing_declaration_uid)
            END),
        'spec', json_build_object(
            'subject', json_build_object('identity', json_build_object(
                'name', NEW.subject_identity_name, 'uid', NEW.subject_identity_uid)),
            'binding', CASE
                WHEN NEW.vmi_uid IS NOT NULL THEN json_build_object('vmiUID', NEW.vmi_uid)
                WHEN NEW.pod_uid IS NOT NULL THEN json_build_object('podUID', NEW.pod_uid)
            END,
            'pod', CASE WHEN NEW.pod_uid IS NOT NULL THEN json_build_object('name', NEW.pod_name, 'uid', NEW.pod_uid) END),
        'status', json_build_object(
            'observedGeneration', NEW.observed_generation,
            'credentialID', NEW.credential_id,
            'uri', 'spiffe://agentplane/' || NEW.namespace || '/' || NEW.name || '/' || NEW.credential_id,
            'secretName', NEW.secret_name,
            'acceptedBinding', CASE
                WHEN NEW.accepted_vmi_uid IS NOT NULL THEN json_build_object('vmiUID', NEW.accepted_vmi_uid)
                WHEN NEW.accepted_pod_uid IS NOT NULL THEN json_build_object('podUID', NEW.accepted_pod_uid)
            END,
            'conditions', CASE WHEN NEW.ready IS NOT NULL THEN json_build_array(json_build_object(
                'type', 'Ready', 'status', CASE WHEN NEW.ready THEN 'True' ELSE 'False' END,
                'reason', NEW.ready_reason, 'message', NEW.ready_message,
                'observedGeneration', NEW.observed_generation))
            END)));
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER workload_registration_legacy_object BEFORE INSERT OR UPDATE ON workload_registration
    FOR EACH ROW EXECUTE FUNCTION workload_registration_legacy_object();
