-- +goose NO TRANSACTION
-- +goose Up
-- The mirror covers inserts and updates behind the cursor. Commit each batch so
-- backfill doesn't hold row locks against projectors for the entire table.
-- +goose StatementBegin
CREATE OR REPLACE PROCEDURE backfill_history_entity_json() LANGUAGE plpgsql AS $$
DECLARE
    last_row thread_entity%ROWTYPE;
BEGIN
    LOOP
        WITH batch AS MATERIALIZED (
            SELECT thread_id, projection_epoch, entity_kind, entity_id
            FROM thread_entity
            WHERE state_json IS NULL
              AND (last_row.thread_id IS NULL OR
                   (thread_id, projection_epoch, entity_kind, entity_id) >
                   (last_row.thread_id, last_row.projection_epoch, last_row.entity_kind, last_row.entity_id))
            ORDER BY thread_id, projection_epoch, entity_kind, entity_id
            LIMIT 2000
        ), updated AS (
            UPDATE thread_entity AS entity SET state_json = entity.state::json
            FROM batch WHERE (entity.thread_id, entity.projection_epoch, entity.entity_kind, entity.entity_id) =
                             (batch.thread_id, batch.projection_epoch, batch.entity_kind, batch.entity_id)
        )
        SELECT thread_id, projection_epoch, entity_kind, entity_id
        INTO last_row.thread_id, last_row.projection_epoch, last_row.entity_kind, last_row.entity_id
        FROM batch ORDER BY thread_id DESC, projection_epoch DESC, entity_kind DESC, entity_id DESC LIMIT 1;
        EXIT WHEN NOT FOUND;
        COMMIT;
    END LOOP;
END;
$$;
-- +goose StatementEnd
CALL backfill_history_entity_json();
DROP PROCEDURE backfill_history_entity_json();
ALTER TABLE thread_entity ADD CONSTRAINT thread_entity_state_json_not_null
CHECK (state_json IS NOT NULL) NOT VALID;
ALTER TABLE thread_entity VALIDATE CONSTRAINT thread_entity_state_json_not_null;

-- +goose Down
ALTER TABLE thread_entity DROP CONSTRAINT thread_entity_state_json_not_null;
