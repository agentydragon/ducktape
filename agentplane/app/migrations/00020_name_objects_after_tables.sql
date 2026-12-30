-- +goose Up
-- Name objects after their tables, as PostgreSQL would for a new table. It shortens names over 63 bytes.
-- +goose StatementBegin
DO $$
DECLARE
    item record;
BEGIN
    FOR item IN
        SELECT conrelid::regclass AS relation, old_name, new_name
        FROM pg_constraint JOIN (VALUES
            ('thread_draft_replay_thread_id_not_null', 'draft_replay_target_id_not_null'),
            ('thread_draft_replay_operator_issuer_not_null', 'draft_replay_operator_issuer_not_null'),
            ('thread_draft_replay_operator_subject_not_null', 'draft_replay_operator_subject_not_null'),
            ('thread_draft_replay_writer_not_null', 'draft_replay_writer_not_null'),
            ('thread_draft_replay_retired_not_null', 'draft_replay_retired_not_null'),
            ('thread_draft_replay_separated_not_null', 'draft_replay_separated_not_null'),
            ('command_notice_acknowledgement_operator_issuer_check',
                'session_command_notice_acknowledgement_operator_issuer_check'),
            ('command_notice_acknowledgement_operator_subject_check',
                'session_command_notice_acknowledgement_operator_subject_check'),
            ('command_notice_acknowledgement_command_id_check',
                'session_command_notice_acknowledgement_command_id_check'),
            ('command_notice_acknowledgement_receipt_version_check',
                'session_command_notice_acknowledgement_receipt_version_check'),
            ('command_notice_acknowledgement_acknowledgement_id_not_null',
                'session_command_notice_acknowledgem_acknowledgement_id_not_null'),
            ('command_notice_acknowledgement_thread_id_not_null',
                'session_command_notice_acknowledgement_session_id_not_null'),
            ('command_notice_acknowledgement_operator_issuer_not_null',
                'session_command_notice_acknowledgement_operator_issuer_not_null'),
            ('command_notice_acknowledgement_operator_subject_not_null',
                'session_command_notice_acknowledgemen_operator_subject_not_null'),
            ('command_notice_acknowledgement_command_id_not_null',
                'session_command_notice_acknowledgement_command_id_not_null'),
            ('command_notice_acknowledgement_receipt_version_not_null',
                'session_command_notice_acknowledgement_receipt_version_not_null'),
            ('command_notice_acknowledgement_acknowledged_at_not_null',
                'session_command_notice_acknowledgement_acknowledged_at_not_null'),
            ('command_notice_acknowledgement_pkey', 'session_command_notice_acknowledgement_pkey'),
            ('command_notice_acknowledgemen_thread_id_operator_issuer_ope_key',
                'session_command_notice_acknow_session_id_operator_issuer_op_key'),
            ('thread_draft_revision_thread_id_not_null', 'draft_revision_target_id_not_null'),
            ('thread_draft_revision_operator_issuer_not_null', 'draft_revision_operator_issuer_not_null'),
            ('thread_draft_revision_operator_subject_not_null', 'draft_revision_operator_subject_not_null'),
            ('thread_draft_revision_revision_id_not_null', 'draft_revision_revision_id_not_null'),
            ('thread_draft_revision_updated_at_not_null', 'draft_revision_updated_at_not_null'),
            ('thread_draft_revision_separated_not_null', 'draft_revision_separated_not_null'),
            ('execution_failure_acknowledgement_operator_issuer_check',
                'session_execution_failure_acknowledgement_operator_issuer_check'),
            ('execution_failure_acknowledgement_operator_subject_check',
                'session_execution_failure_acknowledgemen_operator_subject_check'),
            ('execution_failure_acknowledgement_command_id_check',
                'session_execution_failure_acknowledgement_command_id_check'),
            ('execution_failure_acknowledgement_outcome_cursor_check',
                'session_execution_failure_acknowledgement_outcome_cursor_check'),
            ('execution_failure_acknowledgement_thread_id_not_null',
                'session_execution_failure_acknowledgement_session_id_not_null'),
            ('execution_failure_acknowledgement_operator_issuer_not_null',
                'session_execution_failure_acknowledgem_operator_issuer_not_null'),
            ('execution_failure_acknowledgement_operator_subject_not_null',
                'session_execution_failure_acknowledge_operator_subject_not_null'),
            ('execution_failure_acknowledgement_command_id_not_null',
                'session_execution_failure_acknowledgement_command_id_not_null'),
            ('execution_failure_acknowledgement_outcome_cursor_not_null',
                'session_execution_failure_acknowledgeme_outcome_cursor_not_null'),
            ('execution_failure_acknowledgement_acknowledged_at_not_null',
                'session_execution_failure_acknowledgem_acknowledged_at_not_null'),
            ('execution_failure_acknowledgement_acknowledgement_id_not_null',
                'session_execution_failure_acknowled_acknowledgement_id_not_null'),
            ('execution_failure_acknowledgement_pkey', 'session_execution_failure_acknowledgement_pkey'),
            ('execution_failure_acknowledgement_acknowledgement_id_key',
                'session_execution_failure_acknowledgemen_acknowledgement_id_key'),
            ('thread_id_not_null', 'session_metadata_id_not_null'),
            ('thread_created_at_not_null', 'session_metadata_created_at_not_null'),
            ('thread_pkey', 'session_metadata_pkey')
        ) AS renamed (old_name, new_name) ON conname = old_name
        WHERE connamespace = current_schema()::regnamespace
    LOOP
        EXECUTE format('ALTER TABLE %s RENAME CONSTRAINT %I TO %I', item.relation, item.old_name, item.new_name);
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER INDEX command_notice_acknowledgement_history RENAME TO session_command_notice_acknowledgement_history;
ALTER INDEX execution_failure_acknowledgement_history RENAME TO session_execution_failure_acknowledgement_history;
ALTER SEQUENCE command_notice_acknowledgement_acknowledgement_id_seq
    RENAME TO session_command_notice_acknowledgement_acknowledgement_id_seq;
ALTER SEQUENCE execution_failure_acknowledgement_acknowledgement_id_seq
    RENAME TO session_execution_failure_acknowledgemen_acknowledgement_id_seq;
