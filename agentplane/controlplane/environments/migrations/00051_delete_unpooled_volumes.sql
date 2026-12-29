-- +goose Up
-- Volumes retired before storage pools existed. The Dispatcher refuses a HarnessStore whose row is
-- missing as it refuses a retired one, and a late retry of their pool-less create is now rejected.
DELETE FROM environment_volume_kubernetes_claim c USING environment_volume v
WHERE c.volume_uid = v.uid AND v.pool_uid IS NULL;
DELETE FROM environment_volume WHERE pool_uid IS NULL;
