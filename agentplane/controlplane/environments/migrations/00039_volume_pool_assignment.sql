-- +goose Up
-- Keep the original create intent distinct from an operator's later assignment.
ALTER TABLE environment_volume ADD COLUMN legacy_pool_assignment boolean NOT NULL DEFAULT false;
CREATE TRIGGER volume_pool_change AFTER UPDATE OF pool_uid ON environment_volume
    FOR EACH ROW EXECUTE FUNCTION notify_volume_change();
