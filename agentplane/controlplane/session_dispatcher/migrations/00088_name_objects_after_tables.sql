-- +goose Up
-- Name objects after their tables and columns, as PostgreSQL would for a new table. dispatcher_thread_id_pkey keeps its
-- name: internal/store/historical_session.go matches it.
-- +goose StatementBegin
DO $$
DECLARE
    item record;
BEGIN
    FOR item IN
        SELECT conrelid::regclass AS relation, old_name, new_name
        FROM pg_constraint JOIN (VALUES
            ('deleted_sandbox_sandbox_uid_not_null', 'deleted_environment_environment_uid_not_null'),
            ('dispatch_command_id_not_null', 'dispatch_record_command_id_not_null'),
            ('dispatch_command_not_null', 'dispatch_record_command_not_null'),
            ('dispatch_created_at_not_null', 'dispatch_record_created_at_not_null'),
            ('dispatch_delivery_attempted_not_null', 'dispatch_record_delivery_attempted_not_null'),
            ('dispatch_operation_value_not_null', 'dispatch_record_operation_value_not_null'),
            ('dispatch_position_not_null', 'dispatch_record_position_not_null'),
            ('dispatch_sandbox_uid_not_null', 'dispatch_record_environment_uid_not_null'),
            ('dispatch_session_id_not_null', 'dispatch_record_session_id_not_null'),
            ('dispatch_state_value_not_null', 'dispatch_record_state_value_not_null'),
            ('dispatch_traceparent_not_null', 'dispatch_record_traceparent_not_null'),
            ('dispatch_updated_at_not_null', 'dispatch_record_updated_at_not_null'),
            ('dispatch_version_not_null', 'dispatch_record_version_not_null'),
            ('dispatch_wake_assessment_not_null', 'dispatch_record_wake_assessment_not_null'),
            ('dispatch_pkey', 'dispatch_record_pkey'),
            ('dispatch_command_id_key', 'dispatch_record_command_id_key'),
            ('dispatcher_thread_id_session_id_not_null', 'dispatcher_session_id_session_id_not_null'),
            ('historical_thread_session_id_check', 'historical_session_session_id_check'),
            ('historical_thread_archived_not_null', 'historical_session_archived_not_null'),
            ('historical_thread_session_id_not_null', 'historical_session_session_id_not_null'),
            ('historical_thread_version_not_null', 'historical_session_version_not_null'),
            ('historical_thread_pkey', 'historical_session_pkey'),
            ('historical_thread_watch_version_singleton_check', 'historical_session_watch_version_singleton_check'),
            ('historical_thread_watch_version_version_check', 'historical_session_watch_version_version_check'),
            ('historical_thread_watch_version_singleton_not_null',
                'historical_session_watch_version_singleton_not_null'),
            ('historical_thread_watch_version_version_not_null', 'historical_session_watch_version_version_not_null'),
            ('historical_thread_watch_version_pkey', 'historical_session_watch_version_pkey'),
            ('wake_attempt_attempted_at_not_null', 'identity_wake_reservation_attempted_at_not_null'),
            ('wake_attempt_caller_name_not_null', 'identity_wake_reservation_caller_name_not_null'),
            ('wake_attempt_caller_namespace_not_null', 'identity_wake_reservation_caller_namespace_not_null'),
            ('wake_attempt_caller_uid_not_null', 'identity_wake_reservation_caller_uid_not_null'),
            ('wake_attempt_sandbox_uid_not_null', 'identity_wake_reservation_environment_uid_not_null'),
            ('wake_attempt_wake_generation_not_null', 'identity_wake_reservation_wake_generation_not_null'),
            ('service_wake_attempt_attempted_at_not_null', 'service_wake_reservation_attempted_at_not_null'),
            ('service_wake_attempt_sandbox_uid_not_null', 'service_wake_reservation_environment_uid_not_null'),
            ('service_wake_attempt_service_spiffe_id_not_null', 'service_wake_reservation_service_spiffe_id_not_null'),
            ('service_wake_attempt_wake_generation_not_null', 'service_wake_reservation_wake_generation_not_null'),
            ('session_created_at_not_null', 'session_record_created_at_not_null'),
            ('session_retain_detached_input_not_null', 'session_record_retain_detached_input_not_null'),
            ('session_sandbox_uid_not_null', 'session_record_environment_uid_not_null'),
            ('session_session_id_not_null', 'session_record_session_id_not_null'),
            ('session_spec_not_null', 'session_record_spec_not_null'),
            ('session_state_value_not_null', 'session_record_state_value_not_null'),
            ('session_traceparent_not_null', 'session_record_traceparent_not_null'),
            ('session_updated_at_not_null', 'session_record_updated_at_not_null'),
            ('session_version_not_null', 'session_record_version_not_null'),
            ('session_wake_assessment_not_null', 'session_record_wake_assessment_not_null'),
            -- Databases older than the 77 baseline have these names in place of session_*_not_null.
            ('session_opening_created_at_not_null', 'session_record_created_at_not_null'),
            ('session_opening_sandbox_uid_not_null', 'session_record_environment_uid_not_null'),
            ('session_opening_session_id_not_null', 'session_record_session_id_not_null'),
            ('session_opening_spec_not_null', 'session_record_spec_not_null'),
            ('session_opening_traceparent_not_null', 'session_record_traceparent_not_null'),
            ('session_opening_updated_at_not_null', 'session_record_updated_at_not_null'),
            ('session_opening_wake_assessment_not_null', 'session_record_wake_assessment_not_null'),
            ('session_opening_pkey', 'session_record_pkey')
        ) AS renamed (old_name, new_name) ON conname = old_name
        WHERE connamespace = current_schema()::regnamespace
    LOOP
        EXECUTE format('ALTER TABLE %s RENAME CONSTRAINT %I TO %I', item.relation, item.old_name, item.new_name);
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER INDEX session_activity_stream_epoch RENAME TO session_activity_watch_stream_epoch_idx;
ALTER INDEX historical_thread_version_idx RENAME TO historical_session_version_idx;
ALTER INDEX session_version_idx RENAME TO session_record_version_idx;
ALTER SEQUENCE dispatch_position_seq RENAME TO dispatch_record_position_seq;
