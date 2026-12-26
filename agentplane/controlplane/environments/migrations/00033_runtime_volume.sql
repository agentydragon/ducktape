-- +goose Up
-- Every template names the Sandbox's own Runtime volume. Existing templates get a
-- claim like their state volume's until their declarations are applied again.
ALTER TABLE environment_template
    ADD COLUMN runtime_name text,
    ADD COLUMN runtime_claim json,
    ADD COLUMN runtime_layout text,
    ADD COLUMN runtime_filesystem text;

UPDATE environment_template SET
    runtime_name = 'runtime',
    runtime_claim = state_claim,
    runtime_layout = state_layout,
    runtime_filesystem = state_filesystem;

ALTER TABLE environment_template
    ALTER COLUMN runtime_name SET NOT NULL,
    ALTER COLUMN runtime_claim SET NOT NULL,
    ALTER COLUMN runtime_layout SET NOT NULL;

CREATE OR REPLACE VIEW template_fields AS
SELECT name, uid, backend, pod, vm, boot_image, runner_image, vcpu_count, memory_mib,
       state_name, state_claim, state_layout, state_filesystem,
       workspace_name, workspace_claim, workspace_layout, workspace_filesystem,
       runtime_name, runtime_claim, runtime_layout, runtime_filesystem
FROM environment_template;

ALTER TABLE environment_owned_claim
    DROP CONSTRAINT environment_owned_claim_purpose_check,
    ADD CONSTRAINT environment_owned_claim_purpose_check CHECK (purpose IN ('State', 'Workspace', 'Runtime'));
