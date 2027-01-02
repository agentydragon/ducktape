-- +goose NO TRANSACTION
-- +goose Up

-- An interrupted concurrent build can leave an invalid index behind.
DROP INDEX CONCURRENTLY IF EXISTS code_mode_cell_origin_intent_idx;
CREATE INDEX CONCURRENTLY code_mode_cell_origin_intent_idx ON code_mode_cell (origin_intent_id);
