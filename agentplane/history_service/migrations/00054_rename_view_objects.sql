-- +goose Up
-- Name constraints and indexes after their tables, as PostgreSQL would for a new table.
-- +goose StatementBegin
DO $$
DECLARE
    item record;
BEGIN
    FOR item IN
        SELECT conrelid::regclass AS relation, conname AS old_name,
            regexp_replace(regexp_replace(regexp_replace(conname,
                '^thread_history_summary_', 'session_history_summary_'),
                '^thread_', 'session_view_'),
                '_(thread_id|state_pb)_not_null$',
                CASE WHEN conname LIKE '%\_state\_pb\_%' THEN '_state' ELSE '_session_id' END || '_not_null') AS new_name
        FROM pg_constraint
        WHERE connamespace = current_schema()::regnamespace AND conname LIKE 'thread\_%'
    LOOP
        EXECUTE format('ALTER TABLE %s RENAME CONSTRAINT %I TO %I', item.relation, item.old_name, item.new_name);
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER INDEX ix_thread_history_summary_first_event RENAME TO ix_session_history_summary_first_event;
ALTER INDEX ix_thread_entity_scope_entity_index RENAME TO ix_session_view_entity_entity_index;
ALTER INDEX ix_thread_entity_scope_revision RENAME TO ix_session_view_entity_revision;
ALTER INDEX ix_thread_entity_scope_cursor RENAME TO ix_session_view_entity_cursor;
ALTER INDEX ix_thread_entity_scope_pending_cursor RENAME TO ix_session_view_entity_pending_cursor;
ALTER INDEX ix_thread_entity_scope_segment_cursor RENAME TO ix_session_view_entity_segment_cursor;
