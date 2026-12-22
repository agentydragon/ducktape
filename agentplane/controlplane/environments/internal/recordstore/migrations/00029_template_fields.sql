-- +goose Up
-- Keep old replicas' spec reads and writes working during the rollout. The
-- typed view deliberately excludes spec so its removal won't change scans.
ALTER TABLE environment_template
    ADD COLUMN backend text,
    ADD COLUMN pod json,
    ADD COLUMN vm json,
    ADD COLUMN boot_image text,
    ADD COLUMN runner_image text,
    ADD COLUMN vcpu_count integer,
    ADD COLUMN memory_mib bigint,
    ADD COLUMN state_name text,
    ADD COLUMN state_claim json,
    ADD COLUMN state_layout text,
    ADD COLUMN state_filesystem text,
    ADD COLUMN workspace_name text,
    ADD COLUMN workspace_claim json,
    ADD COLUMN workspace_layout text,
    ADD COLUMN workspace_filesystem text;

-- +goose StatementBegin
CREATE FUNCTION import_template_spec() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    fc json := NEW.spec->'firecracker';
    state json := NEW.spec->'stateVolume';
    workspace json := NEW.spec->'workspaceVolume';
BEGIN
    IF num_nonnulls(NEW.spec->'pod', NEW.spec->'vm', fc) <> 1 THEN
        RAISE EXCEPTION 'template % must have one backend', NEW.name;
    END IF;
    NEW.backend := CASE WHEN fc IS NOT NULL THEN 'firecracker'
                        WHEN NEW.spec->'vm' IS NOT NULL THEN 'vm' ELSE 'pod' END;
    NEW.pod := COALESCE(NEW.spec->'pod', fc->'pod');
    NEW.vm := NEW.spec->'vm';
    NEW.boot_image := fc->>'bootImage';
    NEW.runner_image := fc->>'runnerImage';
    NEW.vcpu_count := (fc->>'vcpuCount')::integer;
    NEW.memory_mib := (fc->>'memoryMiB')::bigint;
    NEW.state_name := state->>'name';
    NEW.state_claim := state->'claim';
    NEW.state_layout := state->'layout'->>'type';
    NEW.state_filesystem := state->'layout'->>'filesystem';
    NEW.workspace_name := workspace->>'name';
    NEW.workspace_claim := workspace->'claim';
    NEW.workspace_layout := workspace->'layout'->>'type';
    NEW.workspace_filesystem := workspace->'layout'->>'filesystem';
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER import_template_spec BEFORE INSERT OR UPDATE OF spec ON environment_template
FOR EACH ROW WHEN (NEW.spec IS NOT NULL) EXECUTE FUNCTION import_template_spec();

UPDATE environment_template SET spec = spec;

ALTER TABLE environment_template
    ALTER COLUMN backend SET NOT NULL,
    ALTER COLUMN state_name SET NOT NULL,
    ALTER COLUMN state_claim SET NOT NULL,
    ALTER COLUMN state_layout SET NOT NULL,
    ADD CHECK (backend IN ('pod', 'vm', 'firecracker')),
    ADD CHECK ((backend = 'vm') = (vm IS NOT NULL)),
    ADD CHECK ((backend <> 'vm') = (pod IS NOT NULL)),
    ADD CHECK (num_nonnulls(boot_image, runner_image, vcpu_count, memory_mib)
        = CASE WHEN backend = 'firecracker' THEN 4 ELSE 0 END),
    ADD CHECK ((workspace_name IS NULL AND workspace_claim IS NULL AND workspace_layout IS NULL AND workspace_filesystem IS NULL)
        OR (workspace_name IS NOT NULL AND workspace_claim IS NOT NULL AND workspace_layout IS NOT NULL));

CREATE VIEW template_fields AS
SELECT name, uid, backend, pod, vm, boot_image, runner_image, vcpu_count, memory_mib,
       state_name, state_claim, state_layout, state_filesystem,
       workspace_name, workspace_claim, workspace_layout, workspace_filesystem
FROM environment_template;
