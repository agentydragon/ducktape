"""Create the archive schema as of revision 0007.

A database already at 0007 applies nothing. Alembic rejects an older one: first bring it to 0007 with the last
commit that holds revisions 0001 to 0007.
"""

import sqlalchemy as sa
from alembic import op
from sqlalchemy.dialects.postgresql import JSONB

revision = "0007_drop_unchanged_codex_titles"
down_revision = None
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.create_table(
        "codex_title_candidates",
        sa.Column("id", sa.BigInteger(), sa.Identity(), nullable=False),
        sa.Column("machine_id", sa.String(length=100), nullable=False),
        sa.Column("native_session_id", sa.String(), nullable=False),
        sa.Column("source_path", sa.String(), nullable=False),
        sa.Column("field", sa.String(length=20), nullable=False),
        sa.Column("value", sa.String(), nullable=False),
        sa.Column("captured_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("snapshot_id", sa.String(length=64), nullable=False),
        sa.CheckConstraint("field IN ('title', 'session_kind')", name="ck_codex_title_candidates_field"),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index(
        "idx_codex_title_candidates_machine_native", "codex_title_candidates", ["machine_id", "native_session_id"]
    )
    op.create_table(
        "machines",
        sa.Column("id", sa.String(length=100), nullable=False),
        sa.Column("display_name", sa.String(length=200), nullable=False),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_table(
        "record_payloads",
        sa.Column("id", sa.Uuid(), nullable=False),
        sa.Column("sha256", sa.String(length=64), nullable=False),
        sa.Column("parser_version", sa.String(length=50), nullable=False),
        sa.Column("raw_bytes", sa.LargeBinary(), nullable=False),
        sa.Column("parse_error", sa.Text()),
        sa.Column("timestamp", sa.DateTime(timezone=True)),
        sa.Column("kind", sa.Text()),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("sha256", "parser_version", name="uq_record_payloads_sha_parser"),
    )
    op.create_table(
        "codex_title_backfill",
        sa.Column("machine_id", sa.String(length=100), nullable=False),
        sa.Column("snapshot_id", sa.String(length=64)),
        sa.Column("native_session_id", sa.String()),
        sa.Column("latest_snapshot_seeded", sa.Boolean(), nullable=False),
        sa.Column("complete", sa.Boolean(), nullable=False),
        sa.ForeignKeyConstraint(["machine_id"], ["machines.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("machine_id"),
    )
    op.create_table(
        "restic_snapshots",
        sa.Column("machine_id", sa.String(length=100), nullable=False),
        sa.Column("snapshot_id", sa.String(length=64), nullable=False),
        sa.Column("captured_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("parent_snapshot_id", sa.String(length=64)),
        sa.Column("tree_id", sa.String(length=64)),
        sa.Column("paths", JSONB(), nullable=False),
        sa.Column("comparison_snapshot_id", sa.String(length=64)),
        sa.Column("inventory_status", sa.String(length=20), nullable=False),
        sa.Column("inventory_error", sa.String()),
        sa.Column("processing_status", sa.String(length=20), nullable=False),
        sa.Column("capture_status", sa.String(length=20), nullable=False),
        sa.Column("codex_metadata_status", sa.String(length=20), server_default="pending", nullable=False),
        sa.Column("codex_metadata_error", sa.String()),
        sa.CheckConstraint(
            "capture_status IN ('unknown', 'complete', 'incomplete')", name="ck_restic_snapshots_capture_status"
        ),
        sa.CheckConstraint(
            "codex_metadata_status IN ('pending', 'complete', 'partial', 'failed')",
            name="ck_restic_snapshots_codex_metadata_status",
        ),
        sa.CheckConstraint(
            "inventory_status IN ('pending', 'complete', 'failed')", name="ck_restic_snapshots_inventory_status"
        ),
        sa.CheckConstraint(
            "processing_status IN ('pending', 'complete', 'failed')", name="ck_restic_snapshots_processing_status"
        ),
        sa.ForeignKeyConstraint(["machine_id"], ["machines.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("machine_id", "snapshot_id"),
    )
    op.create_index("idx_restic_snapshots_machine_time", "restic_snapshots", ["machine_id", "captured_at"])
    op.create_table(
        "session_roots",
        sa.Column("machine_id", sa.String(length=100), nullable=False),
        sa.Column("harness", sa.String(length=20), nullable=False),
        sa.Column("root_path", sa.String(), nullable=False),
        sa.CheckConstraint("harness IN ('claude', 'codex')", name="ck_session_roots_harness"),
        sa.ForeignKeyConstraint(["machine_id"], ["machines.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("machine_id", "harness", "root_path"),
    )
    op.create_table(
        "sessions",
        sa.Column("id", sa.Uuid(), nullable=False),
        sa.Column("machine_id", sa.String(length=100), nullable=False),
        sa.Column("harness", sa.String(length=20), nullable=False),
        sa.Column("source_path", sa.String(), nullable=False),
        sa.Column("source_relative_path", sa.String(), nullable=False),
        sa.Column("native_session_id", sa.String()),
        sa.Column("native_session_id_inferred", sa.Boolean(), nullable=False),
        sa.Column("native_session_id_conflict", sa.Boolean(), nullable=False),
        sa.Column("native_session_id_candidates", JSONB(), nullable=False),
        sa.Column("parent_session_id", sa.Uuid()),
        sa.Column("parent_native_session_id", sa.String()),
        sa.Column("parent_native_session_id_conflict", sa.Boolean(), nullable=False),
        sa.Column("parent_native_session_id_candidates", JSONB(), nullable=False),
        sa.Column("parent_link_kind", sa.String(length=40)),
        sa.Column("identity_inferred", sa.Boolean(), nullable=False),
        sa.Column("title", sa.String()),
        sa.Column("cwd", sa.String()),
        sa.Column("started_at", sa.DateTime(timezone=True)),
        sa.Column("last_activity_at", sa.DateTime(timezone=True)),
        sa.Column("codex_title_from_metadata", sa.Boolean(), server_default=sa.text("false"), nullable=False),
        sa.Column("session_kind", sa.String(length=20)),
        sa.Column("claude_title_projection_version", sa.Integer()),
        sa.CheckConstraint("harness IN ('claude', 'codex')", name="ck_sessions_harness"),
        sa.CheckConstraint(
            "session_kind IS NULL OR session_kind IN ('main', 'subagent', 'guardian', 'unknown')",
            name="ck_sessions_session_kind",
        ),
        sa.ForeignKeyConstraint(["machine_id"], ["machines.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("machine_id", "harness", "source_path", name="uq_sessions_source_path"),
    )
    op.create_index(
        "idx_sessions_machine_harness_activity", "sessions", ["machine_id", "harness", "last_activity_at", "id"]
    )
    op.create_index(
        "idx_sessions_machine_harness_conflict", "sessions", ["machine_id", "harness", "native_session_id_conflict"]
    )
    op.create_index(
        "idx_sessions_machine_harness_kind_activity",
        "sessions",
        ["machine_id", "harness", "session_kind", "last_activity_at", "id"],
    )
    op.create_index("idx_sessions_machine_harness_native", "sessions", ["machine_id", "harness", "native_session_id"])
    op.create_table(
        "usage_observations",
        sa.Column("payload_id", sa.Uuid(), nullable=False),
        sa.Column("observation_index", sa.Integer(), nullable=False),
        sa.Column("source_field", sa.Text(), nullable=False),
        sa.Column("counter_kind", sa.Text(), nullable=False),
        sa.Column("model", sa.Text()),
        sa.Column("response_id", sa.Text()),
        sa.Column("message_id", sa.Text()),
        sa.Column("turn_id", sa.Text()),
        sa.Column("input_tokens", sa.BigInteger()),
        sa.Column("output_tokens", sa.BigInteger()),
        sa.Column("cache_read_input_tokens", sa.BigInteger()),
        sa.Column("cache_write_input_tokens", sa.BigInteger()),
        sa.Column("reasoning_output_tokens", sa.BigInteger()),
        sa.Column("total_tokens", sa.BigInteger()),
        sa.CheckConstraint(
            "counter_kind IN ('response', 'last_response', 'turn', 'thread', 'session', 'message', 'result', 'model_result')",
            name="ck_usage_observations_counter_kind",
        ),
        sa.CheckConstraint("observation_index >= 0", name="ck_usage_observations_index"),
        sa.ForeignKeyConstraint(["payload_id"], ["record_payloads.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("payload_id", "observation_index"),
    )
    op.create_table(
        "codex_title_observations",
        sa.Column("machine_id", sa.String(length=100), nullable=False),
        sa.Column("snapshot_id", sa.String(length=64), nullable=False),
        sa.Column("native_session_id", sa.String(), nullable=False),
        sa.Column("source_path", sa.String(), nullable=False),
        sa.Column("title", sa.String()),
        sa.Column("title_source", sa.String(length=30)),
        sa.Column("updated_at", sa.DateTime(timezone=True)),
        sa.Column("session_kind", sa.String(length=20)),
        sa.CheckConstraint(
            "session_kind IS NULL OR session_kind IN ('main', 'subagent', 'guardian', 'unknown')",
            name="ck_codex_title_observations_session_kind",
        ),
        sa.ForeignKeyConstraint(
            ["machine_id", "snapshot_id"],
            ["restic_snapshots.machine_id", "restic_snapshots.snapshot_id"],
            ondelete="RESTRICT",
        ),
        sa.PrimaryKeyConstraint("machine_id", "snapshot_id", "native_session_id"),
    )
    op.create_index("idx_codex_title_machine_native", "codex_title_observations", ["machine_id", "native_session_id"])
    op.create_table(
        "file_versions",
        sa.Column("id", sa.Uuid(), nullable=False),
        sa.Column("session_id", sa.Uuid(), nullable=False),
        sa.Column("sha256", sa.String(length=64), nullable=False),
        sa.Column("byte_size", sa.BigInteger(), nullable=False),
        sa.Column("source_path", sa.String(), nullable=False),
        sa.Column("first_seen_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("last_seen_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("first_snapshot_id", sa.String(length=64), nullable=False),
        sa.Column("complete", sa.Boolean(), nullable=False),
        sa.Column("parse_issue_count", sa.Integer(), nullable=False),
        sa.Column("record_count", sa.Integer(), nullable=False),
        sa.Column("parent_version_id", sa.Uuid()),
        sa.Column("shared_prefix_record_count", sa.Integer(), nullable=False),
        sa.Column("is_checkpoint", sa.Boolean(), nullable=False),
        sa.Column("delta_depth", sa.Integer(), nullable=False),
        sa.Column("parser_version", sa.String(length=50), nullable=False),
        sa.CheckConstraint("byte_size >= 0", name="ck_file_versions_byte_size"),
        sa.CheckConstraint("delta_depth >= 0", name="ck_file_versions_delta_depth"),
        sa.CheckConstraint("parse_issue_count >= 0", name="ck_file_versions_parse_issue_count"),
        sa.CheckConstraint("record_count >= 0", name="ck_file_versions_record_count"),
        sa.ForeignKeyConstraint(["parent_version_id"], ["file_versions.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("session_id", "sha256", name="uq_file_versions_session_sha256"),
    )
    op.create_index("idx_file_versions_session_seen", "file_versions", ["session_id", "first_seen_at", "id"])
    op.create_table(
        "file_version_imports",
        sa.Column("id", sa.Uuid(), nullable=False),
        sa.Column("session_id", sa.Uuid(), nullable=False),
        sa.Column("sha256", sa.String(length=64), nullable=False),
        sa.Column("parser_version", sa.String(length=50), nullable=False),
        sa.Column("byte_size", sa.BigInteger(), nullable=False),
        sa.Column("record_count", sa.Integer(), nullable=False),
        sa.Column("imported_record_count", sa.Integer(), nullable=False),
        sa.Column("parse_issue_count", sa.Integer(), nullable=False),
        sa.Column("parent_version_id", sa.Uuid()),
        sa.Column("shared_prefix_record_count", sa.Integer(), nullable=False),
        sa.CheckConstraint("byte_size >= 0", name="ck_file_version_imports_byte_size"),
        sa.CheckConstraint(
            "imported_record_count >= 0 AND imported_record_count <= record_count",
            name="ck_file_version_imports_progress",
        ),
        sa.CheckConstraint(
            "parse_issue_count >= 0 AND parse_issue_count <= imported_record_count",
            name="ck_file_version_imports_issues",
        ),
        sa.CheckConstraint(
            "shared_prefix_record_count >= 0 AND shared_prefix_record_count <= imported_record_count",
            name="ck_file_version_imports_prefix",
        ),
        sa.ForeignKeyConstraint(["parent_version_id"], ["file_versions.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("session_id", "sha256", name="uq_file_version_imports_session_sha256"),
    )
    op.create_table(
        "file_version_records",
        sa.Column("file_version_id", sa.Uuid(), nullable=False),
        sa.Column("ordinal", sa.Integer(), nullable=False),
        sa.Column("byte_offset", sa.BigInteger(), nullable=False),
        sa.Column("payload_id", sa.Uuid(), nullable=False),
        sa.CheckConstraint("byte_offset >= 0", name="ck_file_version_records_offset"),
        sa.CheckConstraint("ordinal >= 0", name="ck_file_version_records_ordinal"),
        sa.ForeignKeyConstraint(["file_version_id"], ["file_versions.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(["payload_id"], ["record_payloads.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("file_version_id", "ordinal"),
    )
    op.create_index("idx_file_version_records_payload", "file_version_records", ["payload_id"])
    op.create_table(
        "snapshot_files",
        sa.Column("machine_id", sa.String(length=100), nullable=False),
        sa.Column("snapshot_id", sa.String(length=64), nullable=False),
        sa.Column("path", sa.String(), nullable=False),
        sa.Column("session_id", sa.Uuid()),
        sa.Column("change_kind", sa.String(length=20), nullable=False),
        sa.Column("file_type", sa.String(length=30), nullable=False),
        sa.Column("byte_size", sa.BigInteger(), nullable=False),
        sa.Column("modified_at", sa.DateTime(timezone=True)),
        sa.Column("status", sa.String(length=20), nullable=False),
        sa.Column("file_version_id", sa.Uuid()),
        sa.Column("error", sa.String()),
        sa.CheckConstraint(
            "status IN ('pending', 'not_indexed', 'unclassified', 'deleted', 'complete', 'partial', 'failed')",
            name="ck_snapshot_files_status",
        ),
        sa.CheckConstraint("byte_size >= 0", name="ck_snapshot_files_byte_size"),
        sa.ForeignKeyConstraint(["file_version_id"], ["file_versions.id"], ondelete="RESTRICT"),
        sa.ForeignKeyConstraint(
            ["machine_id", "snapshot_id"],
            ["restic_snapshots.machine_id", "restic_snapshots.snapshot_id"],
            ondelete="RESTRICT",
        ),
        sa.ForeignKeyConstraint(["session_id"], ["sessions.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("machine_id", "snapshot_id", "path"),
    )
    op.create_index("idx_snapshot_files_retry", "snapshot_files", ["status", "machine_id", "snapshot_id"])
    op.create_index("idx_snapshot_files_version", "snapshot_files", ["file_version_id"])
    op.create_table(
        "file_version_import_records",
        sa.Column("import_id", sa.Uuid(), nullable=False),
        sa.Column("ordinal", sa.Integer(), nullable=False),
        sa.Column("byte_offset", sa.BigInteger(), nullable=False),
        sa.Column("payload_id", sa.Uuid(), nullable=False),
        sa.CheckConstraint("byte_offset >= 0", name="ck_file_version_import_records_offset"),
        sa.CheckConstraint("ordinal >= 0", name="ck_file_version_import_records_ordinal"),
        sa.ForeignKeyConstraint(["import_id"], ["file_version_imports.id"], ondelete="CASCADE"),
        sa.ForeignKeyConstraint(["payload_id"], ["record_payloads.id"], ondelete="RESTRICT"),
        sa.PrimaryKeyConstraint("import_id", "ordinal"),
    )
    # Hash collisions only serialize unrelated machines; full paths are compared without a size-limited index.
    op.execute("""
        CREATE FUNCTION archive_lock_codex_title(machine text) RETURNS void
        LANGUAGE sql AS $$
            SELECT pg_advisory_xact_lock(hashtextextended(machine, 741327));
        $$
    """)
    op.execute("""
        CREATE FUNCTION archive_update_codex_title_candidate() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            candidate codex_title_candidates%ROWTYPE;
            field_name text;
            new_value text;
            observed_at timestamptz;
            replacement record;
        BEGIN
            IF TG_OP = 'UPDATE' AND
                (OLD.machine_id, OLD.snapshot_id, OLD.native_session_id, OLD.source_path, OLD.title, OLD.session_kind)
                IS NOT DISTINCT FROM
                (NEW.machine_id, NEW.snapshot_id, NEW.native_session_id, NEW.source_path, NEW.title, NEW.session_kind)
            THEN
                RETURN NEW;
            END IF;
            IF TG_OP <> 'INSERT' THEN
                PERFORM archive_lock_codex_title(OLD.machine_id);
                FOREACH field_name IN ARRAY ARRAY['title', 'session_kind'] LOOP
                    -- A retry can retract a winner, null one field, or move its path.
                    -- Recompute only that field's former mapping, using the native-ID index.
                    SELECT * INTO candidate FROM codex_title_candidates
                    WHERE machine_id = OLD.machine_id AND native_session_id = OLD.native_session_id
                        AND source_path = OLD.source_path AND field = field_name;
                    IF FOUND AND candidate.snapshot_id = OLD.snapshot_id AND (
                        TG_OP = 'DELETE' OR NEW.machine_id IS DISTINCT FROM OLD.machine_id
                        OR NEW.native_session_id IS DISTINCT FROM OLD.native_session_id
                        OR NEW.source_path IS DISTINCT FROM OLD.source_path
                        OR CASE field_name WHEN 'title' THEN NEW.title ELSE NEW.session_kind END IS NULL
                    ) THEN
                        SELECT o.snapshot_id, s.captured_at,
                            CASE field_name WHEN 'title' THEN o.title ELSE o.session_kind END AS value
                        INTO replacement
                        FROM codex_title_observations o
                        JOIN restic_snapshots s USING (machine_id, snapshot_id)
                        WHERE o.machine_id = OLD.machine_id AND o.native_session_id = OLD.native_session_id
                            AND o.source_path = OLD.source_path
                            AND CASE field_name WHEN 'title' THEN o.title ELSE o.session_kind END IS NOT NULL
                        ORDER BY s.captured_at DESC, o.snapshot_id DESC LIMIT 1;
                        IF FOUND THEN
                            UPDATE codex_title_candidates SET snapshot_id = replacement.snapshot_id,
                                captured_at = replacement.captured_at, value = replacement.value
                            WHERE id = candidate.id;
                        ELSE
                            DELETE FROM codex_title_candidates WHERE id = candidate.id;
                        END IF;
                    END IF;
                END LOOP;
            END IF;
            IF TG_OP <> 'DELETE' THEN
                PERFORM archive_lock_codex_title(NEW.machine_id);
                SELECT captured_at INTO STRICT observed_at FROM restic_snapshots
                WHERE machine_id = NEW.machine_id AND snapshot_id = NEW.snapshot_id;
                FOREACH field_name IN ARRAY ARRAY['title', 'session_kind'] LOOP
                    new_value := CASE field_name WHEN 'title' THEN NEW.title ELSE NEW.session_kind END;
                    IF new_value IS NULL THEN CONTINUE; END IF;
                    SELECT * INTO candidate FROM codex_title_candidates
                    WHERE machine_id = NEW.machine_id AND native_session_id = NEW.native_session_id
                        AND source_path = NEW.source_path AND field = field_name;
                    IF NOT FOUND THEN
                        INSERT INTO codex_title_candidates
                            (machine_id, native_session_id, source_path, field, value, captured_at, snapshot_id)
                        VALUES (NEW.machine_id, NEW.native_session_id, NEW.source_path, field_name,
                            new_value, observed_at, NEW.snapshot_id);
                    ELSIF (observed_at, NEW.snapshot_id) > (candidate.captured_at, candidate.snapshot_id)
                        OR ((observed_at, NEW.snapshot_id) = (candidate.captured_at, candidate.snapshot_id)
                            AND candidate.value IS DISTINCT FROM new_value) THEN
                        UPDATE codex_title_candidates SET value = new_value,
                            captured_at = observed_at, snapshot_id = NEW.snapshot_id
                        WHERE id = candidate.id;
                    END IF;
                END LOOP;
                RETURN NEW;
            END IF;
            RETURN OLD;
        END;
        $$
    """)
    op.execute("""
        CREATE TRIGGER codex_title_candidates_changed
        AFTER INSERT OR UPDATE OR DELETE ON codex_title_observations
        FOR EACH ROW EXECUTE FUNCTION archive_update_codex_title_candidate()
    """)


def downgrade() -> None:
    raise NotImplementedError("the archive baseline has no older schema")
