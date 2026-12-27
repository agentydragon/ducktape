-- +goose Up
-- No backend needs a Runtime disk. Preserve the old columns/view for readers
-- during rollout; removing a template slot must not delete an existing PVC.
ALTER TABLE environment_template DROP CONSTRAINT environment_template_runtime_volume_check;
