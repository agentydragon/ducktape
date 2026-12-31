-- This runs only in sqlc's schema model. Keep old images' physical column through the rollout.
-- CLEANUP(added 2026-12-31): Remove this source when a real migration drops the retired column.
ALTER TABLE action_request DROP COLUMN IF EXISTS acting_identity_uid;
