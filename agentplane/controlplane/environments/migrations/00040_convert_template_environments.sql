-- +goose Up
-- Give each Environment on a template the spec that starts the same workload. The template name and UID stay until
-- templates are deleted, so a binary that predates specs can still run these Environments.
-- +goose StatementBegin
DO $$
DECLARE
    -- Serialized agentplane.environments.v1.EnvironmentSpec, with only the backend set. The Pod carries `sizes`.
    pod_backend CONSTANT bytea := '\x1a1e0a1c0a100a043235306d12033147691a0332476912080a01321203384769';
    vm_backend CONSTANT bytea := '\x2200';
    -- What both Pod templates give the container that runs commands.
    sizes CONSTANT jsonb := '{"requests": {"cpu": "250m", "memory": "1Gi", "ephemeral-storage": "2Gi"},
                              "limits": {"cpu": "2", "memory": "8Gi"}}';
    converted record;
    remaining text;
BEGIN
    -- Hold off creates and updates, not reads, until the check below has passed.
    LOCK TABLE sandbox_record IN SHARE ROW EXCLUSIVE MODE;

    FOR converted IN
        UPDATE sandbox_record r SET
            backend_proto = CASE WHEN t.vm IS NULL THEN pod_backend ELSE vm_backend END,
            resource_version = GREATEST(nextval('sandbox_record_version'), r.resource_version + 1)
        FROM environment_template t
        WHERE r.template_uid = t.uid AND r.backend_proto IS NULL
          AND (t.vm IS NOT NULL OR (
              SELECT c->'resources' FROM jsonb_array_elements(t.pod::jsonb->'spec'->'containers') c
              WHERE c->>'name' = 'codex-executor') = sizes)
          -- A spec needs both Volumes, in the layouts its backend mounts.
          AND EXISTS (SELECT FROM environment_volume v
              WHERE v.sandbox_uid = r.uid AND v.purpose = 'HarnessStore' AND v.layout = 'DirectoryTree')
          AND EXISTS (SELECT FROM environment_volume v
              WHERE v.sandbox_uid = r.uid AND v.purpose = 'Workspace'
                AND v.layout = CASE WHEN t.vm IS NULL THEN 'DirectoryTree' ELSE 'BlockFilesystem' END)
        RETURNING r.namespace, r.name
    LOOP
        PERFORM pg_notify('sandbox_record_changes', converted.namespace || '/' || converted.name);
    END LOOP;

    -- An Environment being deleted never starts again.
    SELECT string_agg(r.name, ', ' ORDER BY r.name) INTO remaining
    FROM sandbox_record r JOIN environment_spec e ON e.environment_uid = r.uid
    WHERE r.backend_proto IS NULL AND e.delete_requested_at IS NULL;
    IF remaining IS NOT NULL THEN
        RAISE EXCEPTION 'no spec matches the template or Volumes of these Environments: %', remaining;
    END IF;
END;
$$;
-- +goose StatementEnd
