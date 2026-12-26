"""Keep only Codex title observations that differ from the previous one.

An observation equal to its native ID's previous one carries no information for the candidate
projection, and importers now skip them (`CodexMetadataProjector._may_skip_unchanged`). This drops
the existing ones with the same rule: compare each observation with the native ID's previous
observation in snapshot order, and keep a full set at the first finished snapshot after an unfinished
one, because that unfinished snapshot can still add observations when it is retried.

Each snapshot's rows are read once through the primary key, with no sort. The rows kept go to a
temporary table; the observation and candidate tables are then truncated, which returns their files at
commit, and the kept rows are inserted again so the existing trigger rebuilds the candidates.
"""

from alembic import op

revision = "0007_drop_unchanged_codex_titles"
down_revision = "0006_file_version_imports"
branch_labels = None
depends_on = None


def upgrade() -> None:
    # Taken up front so no lock upgrade can deadlock with an importer.
    op.execute("LOCK TABLE codex_title_observations, codex_title_candidates IN ACCESS EXCLUSIVE MODE")
    op.execute("""
        CREATE TEMPORARY TABLE codex_title_kept ON COMMIT DROP AS
        SELECT * FROM codex_title_observations WITH NO DATA
    """)
    op.execute("""
        CREATE TEMPORARY TABLE codex_title_previous (
            machine_id text,
            native_session_id text,
            source_path text,
            title text,
            title_source text,
            updated_at timestamptz,
            session_kind text,
            PRIMARY KEY (machine_id, native_session_id)
        ) ON COMMIT DROP
    """)
    op.execute("""
        DO $$
        DECLARE
            snapshot record;
            keep_all boolean;
            -- Machines with an unfinished snapshot since their last full set.
            pending_full text[] := '{}';
        BEGIN
            FOR snapshot IN
                SELECT machine_id, snapshot_id, codex_metadata_status IN ('complete', 'partial') AS finished
                FROM restic_snapshots ORDER BY captured_at, snapshot_id, machine_id
            LOOP
                keep_all := snapshot.finished AND snapshot.machine_id = ANY(pending_full);
                IF NOT snapshot.finished THEN
                    pending_full := array_append(array_remove(pending_full, snapshot.machine_id), snapshot.machine_id);
                ELSIF keep_all THEN
                    pending_full := array_remove(pending_full, snapshot.machine_id);
                END IF;
                WITH kept AS (
                    INSERT INTO codex_title_kept
                    SELECT o.* FROM codex_title_observations o
                    LEFT JOIN codex_title_previous p
                        ON p.machine_id = o.machine_id AND p.native_session_id = o.native_session_id
                    WHERE o.machine_id = snapshot.machine_id AND o.snapshot_id = snapshot.snapshot_id
                        AND (keep_all OR p.native_session_id IS NULL
                            OR (p.source_path, p.title, p.title_source, p.updated_at, p.session_kind)
                                IS DISTINCT FROM (o.source_path, o.title, o.title_source, o.updated_at, o.session_kind))
                    RETURNING machine_id, native_session_id, source_path, title, title_source, updated_at, session_kind
                )
                INSERT INTO codex_title_previous SELECT * FROM kept
                ON CONFLICT (machine_id, native_session_id) DO UPDATE SET
                    source_path = EXCLUDED.source_path,
                    title = EXCLUDED.title,
                    title_source = EXCLUDED.title_source,
                    updated_at = EXCLUDED.updated_at,
                    session_kind = EXCLUDED.session_kind;
            END LOOP;
        END;
        $$
    """)
    op.execute("TRUNCATE codex_title_candidates, codex_title_observations")
    op.execute("INSERT INTO codex_title_observations SELECT * FROM codex_title_kept")


def downgrade() -> None:
    # The schema is unchanged. Reimporting the Restic snapshots restores the dropped history.
    pass
