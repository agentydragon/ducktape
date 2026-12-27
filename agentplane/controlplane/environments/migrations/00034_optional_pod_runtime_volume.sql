-- +goose Up
-- Existing declarations and owned claims stay intact. Only a native Pod can omit the whole slot.
ALTER TABLE environment_template
    ALTER COLUMN runtime_name DROP NOT NULL,
    ALTER COLUMN runtime_claim DROP NOT NULL,
    ALTER COLUMN runtime_layout DROP NOT NULL,
    ADD CONSTRAINT environment_template_runtime_volume_check CHECK (
        (backend = 'pod' AND runtime_name IS NULL AND runtime_claim IS NULL
            AND runtime_layout IS NULL AND runtime_filesystem IS NULL)
        OR (runtime_name IS NOT NULL AND runtime_claim IS NOT NULL AND runtime_layout IS NOT NULL)
    );

-- Refresh sqlc's view of the result columns after changing their nullability.
CREATE OR REPLACE VIEW template_fields AS
SELECT name, uid, backend, pod, vm, boot_image, runner_image, vcpu_count, memory_mib,
       state_name, state_claim, state_layout, state_filesystem,
       workspace_name, workspace_claim, workspace_layout, workspace_filesystem,
       runtime_name, runtime_claim, runtime_layout, runtime_filesystem
FROM environment_template;
