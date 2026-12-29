-- +goose Up
-- During rollout both controller versions must lock and update the same attachment.
-- Keep the existing FK's ON DELETE SET NULL and volume_change notifications on the table.
CREATE VIEW environment_volume_attachment AS
SELECT uid, sandbox_uid AS environment_uid, purpose, layout, filesystem, deleting,
       retired, allocation_started_at, allocation_uncertain
FROM environment_volume;

-- +goose Down
DROP VIEW environment_volume_attachment;
