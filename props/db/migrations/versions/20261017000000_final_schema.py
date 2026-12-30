"""Create the Props schema as of revision 20261017000000.

A database already at this revision applies nothing. Alembic rejects an older one: first bring it to
20261017000000 with a commit that still holds the older revisions.
"""

import os

import sqlalchemy as sa
from alembic import op
from sqlalchemy.dialects import postgresql

revision: str = "20261017000000"
down_revision: str | None = None
branch_labels: str | None = None
depends_on: str | None = None

_AGENT_RUN_STATUS = postgresql.ENUM(
    "in_progress", "exited", "timed_out", "cancelled", "startup_failed", name="agent_run_status_enum", create_type=False
)
_AGENT_TYPE = postgresql.ENUM(
    "critic",
    "grader",
    "critic_dev_optimize",
    "freeform",
    "critic_dev_improve",
    name="agent_type_enum",
    create_type=False,
)
_EXAMPLE_KIND = postgresql.ENUM("whole_snapshot", "file_set", name="example_kind_enum", create_type=False)
_SPLIT = postgresql.ENUM("train", "valid", "test", name="split_enum", create_type=False)

# Every agent's login is a member of `agent_base`; row-level security narrows it by the run that the login names.
_AGENT = "agent_base"
_EVALUATOR = "evaluator_base"


def upgrade() -> None:
    conn = op.get_bind()
    _create_roles()
    # `LANGUAGE sql` bodies are checked against their tables at creation, and several functions precede theirs.
    check_bodies = conn.scalar(sa.text("SHOW check_function_bodies"))
    op.execute("SET LOCAL check_function_bodies = false")
    op.execute("CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public")
    _create_types()
    _create_agent_runs()
    _create_llm_requests()
    _create_snapshots()
    _create_ground_truth()
    _create_critiques()
    _create_grading()
    _create_clustering()
    _create_scores()
    _enable_row_level_security()
    _grant()
    conn.execute(sa.text("SELECT set_config('check_function_bodies', :value, true)"), {"value": check_bodies})
    op.execute("REFRESH MATERIALIZED VIEW examples")


def downgrade() -> None:
    op.execute("DROP SCHEMA public CASCADE")
    op.execute("CREATE SCHEMA public")
    op.execute("GRANT ALL ON SCHEMA public TO PUBLIC")


def _create_roles() -> None:
    conn = op.get_bind()
    op.execute("""
        DO $$ BEGIN
            IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'agent_base') THEN
                CREATE ROLE agent_base NOLOGIN;
            END IF;
            IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'evaluator_base') THEN
                CREATE ROLE evaluator_base NOLOGIN;
            END IF;
        END $$;
        ALTER ROLE evaluator_base NOBYPASSRLS;
    """)
    if not conn.scalar(sa.text("SELECT 1 FROM pg_roles WHERE rolname = 'evaluator'")):
        password = os.environ.get("PROPS_EVALUATOR_PASSWORD")
        if password:
            conn.execute(sa.text("CREATE ROLE evaluator LOGIN PASSWORD :pw IN ROLE evaluator_base"), {"pw": password})
        else:
            op.execute("CREATE ROLE evaluator LOGIN IN ROLE evaluator_base")


def _create_types() -> None:
    for enum in (_AGENT_RUN_STATUS, _AGENT_TYPE, _EXAMPLE_KIND, _SPLIT):
        enum.create(op.get_bind(), checkfirst=False)
    op.execute("""
        CREATE TYPE stats_with_ci AS (
            n integer,
            mean double precision,
            min double precision,
            max double precision,
            lcb95 double precision,
            ucb95 double precision
        )
    """)
    op.execute(r"""
COMMENT ON TYPE stats_with_ci IS 'Statistics with 95% confidence interval bounds. Used for aggregated metrics.
- n: sample count
- mean: sample mean
- min: minimum value
- max: maximum value
- lcb95: lower 95% confidence bound (mean - 1.96 * stddev/sqrt(n))
- ucb95: upper 95% confidence bound (mean + 1.96 * stddev/sqrt(n))
Returns NULL for lcb95/ucb95 when n < 2 (insufficient samples for CI).'
    """)


def _str(name: str, *, nullable: bool = False, primary_key: bool = False, comment: str | None = None) -> sa.Column[str]:
    return sa.Column(name, sa.String, nullable=nullable, primary_key=primary_key, comment=comment)


def _text(name: str, *, nullable: bool = False, comment: str | None = None) -> sa.Column[str]:
    return sa.Column(name, sa.Text, nullable=nullable, comment=comment)


def _uuid(
    name: str, *, nullable: bool = False, primary_key: bool = False, comment: str | None = None
) -> sa.Column[str]:
    return sa.Column(name, postgresql.UUID, nullable=nullable, primary_key=primary_key, comment=comment)


def _int(name: str, *, nullable: bool = False, comment: str | None = None) -> sa.Column[int]:
    return sa.Column(name, sa.Integer, nullable=nullable, comment=comment)


def _now(name: str, *, timezone: bool = False) -> sa.Column[sa.DateTime]:
    return sa.Column(name, sa.DateTime(timezone=timezone), nullable=False, server_default=sa.text("now()"))


def _api_shape(table: str) -> list[sa.Column[str] | sa.CheckConstraint]:
    return [
        sa.Column("api_shape", sa.String, nullable=False, server_default="responses"),
        sa.CheckConstraint(
            "api_shape IN ('responses', 'chat_completions', 'anthropic')", name=f"{table}_api_shape_check"
        ),
    ]


def _slug_like(name: str, column: str) -> sa.CheckConstraint:
    return sa.CheckConstraint(
        f"{column} ~ '^[a-z0-9_-]+$' AND length({column}) >= 5 AND length({column}) <= 40", name=name
    )


def _cascade_fk(columns: list[str], table: str, targets: list[str], name: str | None = None) -> sa.ForeignKeyConstraint:
    return sa.ForeignKeyConstraint(columns, [f"{table}.{t}" for t in targets], name=name, ondelete="CASCADE")


def _trigger(name: str, table: str, events: str, function: str) -> None:
    op.execute(f"CREATE TRIGGER {name} BEFORE {events} ON {table} FOR EACH ROW EXECUTE FUNCTION {function}()")


def _notify_trigger(table: str, events: str, function: str, name: str) -> None:
    op.execute(f"CREATE TRIGGER trg_notify_{name} AFTER {events} ON {table} FOR EACH ROW EXECUTE FUNCTION {function}()")


def _create_agent_runs() -> None:
    op.execute(r"""
CREATE FUNCTION is_valid_digest(val text) RETURNS boolean LANGUAGE sql IMMUTABLE AS $_$
            SELECT val ~ '^sha256:[0-9a-f]{64}$'
        $_$
    """)

    op.execute(r"""
CREATE FUNCTION all_valid_digests(arr jsonb) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
            SELECT NOT EXISTS (
                SELECT 1
                FROM jsonb_array_elements_text(arr) AS d
                WHERE NOT public.is_valid_digest(d)
            )
        $$
    """)
    op.create_table(
        "agent_definitions",
        sa.Column("digest", sa.Text, primary_key=True, comment="OCI image digest (sha256:...)"),
        sa.Column(
            "agent_type", _AGENT_TYPE, nullable=False, comment="Agent type enum (maps to repository name in registry)"
        ),
        _uuid(
            "created_by_agent_run_id",
            nullable=True,
            comment="Agent run that created this image (NULL for builtin images)",
        ),
        _text("base_digest", nullable=True, comment="Parent image digest if this is a layered image"),
        _now("created_at", timezone=True),
        _now("updated_at", timezone=True),
        _text(
            "display_name", nullable=True, comment="Human-readable name from OCI label org.opencontainers.image.title"
        ),
        sa.CheckConstraint("is_valid_digest(digest)", name="check_digest_format"),
        comment="Agent images as OCI digests. Registry proxy writes rows on manifest push.",
    )
    op.create_table(
        "agent_runs",
        _uuid("agent_run_id", primary_key=True),
        sa.Column("image_digest", sa.Text, nullable=False, comment="OCI image digest (FK to agent_definitions.digest)"),
        _uuid(
            "parent_agent_run_id",
            nullable=True,
            comment="Parent agent that spawned this sub-agent (NULL for top-level)",
        ),
        _text("model"),
        sa.Column(
            "type_config",
            postgresql.JSONB,
            nullable=False,
            comment="JSONB with agent_type discriminator and type-specific fields",
        ),
        _now("created_at", timezone=True),
        sa.Column(
            "status",
            _AGENT_RUN_STATUS,
            nullable=False,
            server_default="in_progress",
            comment="Terminal status of the agent run",
        ),
        _int(
            "container_exit_code",
            nullable=True,
            comment="Container exit code (NULL if still running or not container-based)",
        ),
        sa.Column(
            "budget_usd",
            sa.Double,
            nullable=False,
            comment="Max USD cost allowed for this agent (including child agents). Enforced by proxy.",
        ),
        _int(
            "timeout_seconds", nullable=True, comment="Max seconds before agent is killed. Enforced by agent_registry."
        ),
        sa.Column("started_at", sa.DateTime(timezone=True), comment="When container started executing"),
        sa.Column("ended_at", sa.DateTime(timezone=True), comment="When container finished (success or failure)"),
        _now("updated_at", timezone=True),
        sa.CheckConstraint(
            """
            type_config ->> 'agent_type' <> 'critic_dev_improve'
            OR jsonb_array_length(type_config -> 'allowed_examples') > 0
            """,
            name="check_allowed_examples_not_empty",
        ),
        sa.CheckConstraint(
            """
            type_config ->> 'agent_type' <> 'critic_dev_improve'
            OR jsonb_array_length(type_config -> 'baseline_image_digests') > 0
                AND all_valid_digests(type_config -> 'baseline_image_digests')
            """,
            name="check_baseline_digests",
        ),
        sa.ForeignKeyConstraint(["image_digest"], ["agent_definitions.digest"], deferrable=True, initially="DEFERRED"),
        sa.ForeignKeyConstraint(
            ["parent_agent_run_id"], ["agent_runs.agent_run_id"], deferrable=True, initially="DEFERRED"
        ),
        comment="Unified table for all agent runs (critics, graders, optimizers, freeform)",
    )
    op.create_foreign_key(
        "fk_agent_definitions_created_by",
        "agent_definitions",
        "agent_runs",
        ["created_by_agent_run_id"],
        ["agent_run_id"],
        deferrable=True,
        initially="DEFERRED",
    )
    op.create_table(
        "agent_role_salt",
        sa.Column("id", sa.Integer, primary_key=True, autoincrement=False, server_default=sa.text("1")),
        sa.Column("salt", sa.LargeBinary, nullable=False, server_default=sa.text("gen_random_bytes(32)")),
        sa.CheckConstraint("id = 1", name="agent_role_salt_id_check"),
        comment="Singleton containing salt for deterministic agent password derivation",
    )
    op.execute("INSERT INTO agent_role_salt (id) VALUES (1)")
    # Who the session is.
    op.execute(r"""
CREATE FUNCTION current_agent_run_id() RETURNS uuid LANGUAGE sql STABLE AS $$
            SELECT CASE
                WHEN session_user LIKE 'agent_%'
                THEN substring(session_user from 'agent_([0-9a-f-]+)')::uuid
                ELSE NULL
            END
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION current_agent_run_id() IS 'Uses session_user (not current_user) so it works inside SECURITY DEFINER functions.'
    """)

    op.execute(r"""
CREATE FUNCTION current_agent_type_config() RETURNS jsonb LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT type_config
            FROM agent_runs
            WHERE agent_run_id = current_agent_run_id()
        $$
    """)

    op.execute(r"""
CREATE FUNCTION current_agent_type() RETURNS text LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT current_agent_type_config()->>'agent_type'
        $$
    """)

    op.execute(r"""
CREATE FUNCTION current_grader_snapshot_slug() RETURNS text LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT (type_config->>'snapshot_slug')::text
            FROM agent_runs
            WHERE agent_run_id = current_agent_run_id()
              AND (type_config->>'agent_type') = 'grader'
        $$
    """)

    op.execute(r"""
CREATE FUNCTION is_own_run_as(p_run_id uuid, p_type text) RETURNS boolean LANGUAGE plpgsql STABLE AS $$
        BEGIN
            RETURN p_run_id = current_agent_run_id() AND current_agent_type() = p_type;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION get_agent_type_config(p_agent_run_id uuid) RETURNS jsonb LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT type_config
            FROM agent_runs
            WHERE agent_run_id = p_agent_run_id
        $$
    """)

    op.execute(r"""
CREATE FUNCTION is_agent_ancestor(ancestor_id uuid, descendant_id uuid) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER AS $$
        WITH RECURSIVE ancestors AS (
            SELECT agent_run_id, parent_agent_run_id
            FROM agent_runs
            WHERE agent_run_id = descendant_id

            UNION ALL

            SELECT ar.agent_run_id, ar.parent_agent_run_id
            FROM agent_runs ar
            JOIN ancestors a ON ar.agent_run_id = a.parent_agent_run_id
        )
        SELECT EXISTS (
            SELECT 1 FROM ancestors WHERE agent_run_id = ancestor_id
        );
        $$
    """)

    op.execute(r"""
CREATE FUNCTION derive_agent_password(run_id uuid) RETURNS text LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT encode(
                sha256((SELECT salt FROM agent_role_salt) || run_id::text::bytea),
                'hex'
            )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION create_agent_role(run_id uuid) RETURNS void LANGUAGE plpgsql SECURITY DEFINER AS $$
        DECLARE
            username TEXT := 'agent_' || run_id::text;
            password TEXT := derive_agent_password(run_id);
        BEGIN
            IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = username) THEN
                EXECUTE format('CREATE ROLE %I LOGIN PASSWORD %L', username, password);
                EXECUTE format('GRANT agent_base TO %I', username);
            END IF;
        END
        $$
    """)


def _create_llm_requests() -> None:
    op.create_table(
        "model_metadata",
        _str("model_id", primary_key=True),
        sa.Column("input_usd_per_1m_tokens", sa.Double, nullable=False),
        sa.Column("cached_input_usd_per_1m_tokens", sa.Double),
        sa.Column("output_usd_per_1m_tokens", sa.Double, nullable=False),
        _int("context_window_tokens"),
        _int("max_output_tokens", nullable=True),
        _str("upstream_name"),
        _str("upstream_model", nullable=True),
        _now("created_at"),
        _now("updated_at"),
        *_api_shape("model_metadata"),
    )
    op.create_table(
        "llm_requests",
        sa.Column("id", sa.BigInteger, primary_key=True),
        _uuid("agent_run_id"),
        _str("model"),
        sa.Column("request_body", postgresql.JSONB, nullable=False),
        sa.Column("response_body", postgresql.JSONB),
        _text("error", nullable=True),
        _int("input_tokens", nullable=True),
        _int("cached_input_tokens", nullable=True),
        _int("output_tokens", nullable=True),
        _int("latency_ms", nullable=True),
        _now("created_at"),
        *_api_shape("llm_requests"),
        sa.ForeignKeyConstraint(
            ["agent_run_id"], ["agent_runs.agent_run_id"], name="fk_llm_requests_agent_run_id", ondelete="CASCADE"
        ),
        sa.ForeignKeyConstraint(["model"], ["model_metadata.model_id"], name="fk_llm_requests_model"),
        comment="LLM API requests logged by the proxy. Replaces events table for LLM tracking.",
    )
    op.create_index("ix_llm_requests_agent_run_created", "llm_requests", ["agent_run_id", "created_at"])
    op.create_index("ix_llm_requests_agent_run_id", "llm_requests", ["agent_run_id"])
    op.create_index("ix_llm_requests_model", "llm_requests", ["model"])
    op.execute("""
        CREATE VIEW llm_request_costs AS
        SELECT r.id, r.agent_run_id, r.model, r.input_tokens, r.cached_input_tokens, r.output_tokens, r.latency_ms,
            r.created_at,
            (COALESCE(r.input_tokens, 0) - COALESCE(r.cached_input_tokens, 0))::double precision
                * COALESCE(m.input_usd_per_1m_tokens, 0) / 1000000.0
            + COALESCE(r.cached_input_tokens, 0)::double precision
                * COALESCE(m.cached_input_usd_per_1m_tokens, 0) / 1000000.0
            + COALESCE(r.output_tokens, 0)::double precision * COALESCE(m.output_usd_per_1m_tokens, 0) / 1000000.0
                AS cost_usd
        FROM llm_requests r
        LEFT JOIN model_metadata m ON r.model = m.model_id
    """)
    op.execute("""
        CREATE VIEW llm_run_costs AS
        SELECT agent_run_id, model,
            sum(input_tokens) AS input_tokens,
            sum(cached_input_tokens) AS cached_input_tokens,
            sum(output_tokens) AS output_tokens,
            sum(cost_usd) AS cost_usd,
            count(*) AS request_count
        FROM llm_request_costs
        GROUP BY agent_run_id, model
    """)
    op.execute("""
        CREATE VIEW agent_run_budget_status AS
        SELECT ar.agent_run_id, ar.budget_usd,
            COALESCE(own.spent_usd, 0) AS own_spent_usd,
            COALESCE(tree.spent_usd, 0) AS tree_spent_usd,
            ar.budget_usd - COALESCE(tree.spent_usd, 0) AS remaining_usd
        FROM agent_runs ar
        LEFT JOIN LATERAL (
            SELECT sum(c.cost_usd) AS spent_usd FROM llm_request_costs c WHERE c.agent_run_id = ar.agent_run_id
        ) own ON true
        LEFT JOIN LATERAL (
            SELECT sum(c.cost_usd) AS spent_usd
            FROM (
                WITH RECURSIVE run_tree AS (
                    SELECT ar.agent_run_id
                    UNION ALL
                    SELECT child.agent_run_id
                    FROM agent_runs child
                    JOIN run_tree rt ON child.parent_agent_run_id = rt.agent_run_id
                )
                SELECT rt.agent_run_id FROM run_tree rt
            ) tree_nodes
            JOIN llm_request_costs c ON c.agent_run_id = tree_nodes.agent_run_id
        ) tree ON true
    """)
    op.execute(
        "COMMENT ON VIEW agent_run_budget_status IS 'Per-agent-run budget status. own_spent_usd = direct LLM costs, "
        "tree_spent_usd = recursive subtree costs (including self). remaining_usd = budget - tree_spent.'"
    )


def _create_snapshots() -> None:
    op.create_table(
        "snapshots",
        _str("slug", primary_key=True),
        sa.Column("split", _SPLIT, nullable=False),
        sa.Column("content", sa.LargeBinary, comment="tar archive of source code"),
        sa.Column("source", postgresql.JSONB, comment="provenance"),
        sa.Column("bundle", postgresql.JSONB),
        _now("created_at"),
        _now("updated_at"),
    )
    op.create_table(
        "snapshot_files",
        _str("snapshot_slug", primary_key=True),
        _str(
            "file_path",
            primary_key=True,
            comment='Path relative to snapshot root (e.g., "src/utils.py"). NOT absolute paths.',
        ),
        _int("line_count"),
        sa.ForeignKeyConstraint(["snapshot_slug"], ["snapshots.slug"], ondelete="RESTRICT"),
        comment="All files in each snapshot. Used for FK validation of file paths in occurrences and trigger sets.",
    )
    op.create_table(
        "file_sets",
        _str("snapshot_slug", primary_key=True),
        _str("files_hash", primary_key=True),
        _now("created_at"),
        sa.ForeignKeyConstraint(["snapshot_slug"], ["snapshots.slug"], ondelete="RESTRICT"),
        comment="Content-addressable file sets for training examples. PK is (snapshot_slug, files_hash) where files_hash = MD5 of sorted file paths. Deduplicated by PK constraint - same files always produce same hash.",
    )
    op.create_table(
        "file_set_members",
        _str("snapshot_slug", primary_key=True),
        _str("files_hash", primary_key=True),
        _str("file_path", primary_key=True),
        _cascade_fk(["snapshot_slug", "file_path"], "snapshot_files", ["snapshot_slug", "file_path"]),
        _cascade_fk(["snapshot_slug", "files_hash"], "file_sets", ["snapshot_slug", "files_hash"]),
        comment="Files belonging to each file set. FK to snapshot_files validates file paths exist in snapshot.",
    )
    op.create_index("idx_file_set_members_file_path", "file_set_members", ["snapshot_slug", "file_path"])
    op.execute(r"""
CREATE FUNCTION notify_snapshot_created() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            PERFORM pg_notify('snapshot_created', jsonb_build_object(
                'operation', TG_OP,
                'snapshot_slug', NEW.slug
            )::text);
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION is_train_snapshot(slug text) RETURNS boolean LANGUAGE sql STABLE AS $$
            SELECT EXISTS (
                SELECT 1 FROM snapshots
                WHERE snapshots.slug = is_train_snapshot.slug AND split = 'train'
            )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION is_valid_snapshot(slug text) RETURNS boolean LANGUAGE sql STABLE AS $$
            SELECT EXISTS (
                SELECT 1 FROM snapshots
                WHERE snapshots.slug = is_valid_snapshot.slug AND split = 'valid'
            )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION is_train_or_valid_snapshot(slug text) RETURNS boolean LANGUAGE sql STABLE AS $$
            SELECT EXISTS (
                SELECT 1 FROM snapshots
                WHERE snapshots.slug = is_train_or_valid_snapshot.slug
                  AND split IN ('train', 'valid')
            )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION is_train_agent_run(run_id uuid) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT COALESCE(
                CASE get_agent_type_config(run_id)->>'agent_type'
                    WHEN 'critic' THEN is_train_snapshot(get_agent_type_config(run_id)->'example'->>'snapshot_slug')
                    WHEN 'grader' THEN is_train_snapshot(get_agent_type_config(run_id)->>'snapshot_slug')
                    ELSE FALSE
                END,
                FALSE
            )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION get_agent_run_ids_for_train_snapshots() RETURNS SETOF uuid LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT agent_run_id
            FROM agent_runs
            WHERE type_config->>'agent_type' IN ('critic', 'grader')
              AND type_config->'example'->>'snapshot_slug' IN (SELECT slug FROM snapshots WHERE split = 'train')
        $$
    """)

    op.execute(r"""
CREATE FUNCTION is_improvement_snapshot_allowed(p_slug text) RETURNS boolean LANGUAGE sql STABLE AS $$
            SELECT COALESCE(
                (current_agent_type() = 'critic_dev_improve')
                AND EXISTS (
                    SELECT 1 FROM jsonb_array_elements(current_agent_type_config()->'allowed_examples') elem
                    WHERE elem->>'snapshot_slug' = p_slug
                ),
                FALSE
            )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION is_improvement_example_allowed(p_snapshot_slug text, p_example_kind example_kind_enum, p_files_hash text) RETURNS boolean LANGUAGE sql STABLE AS $$
            SELECT COALESCE(
                (current_agent_type() = 'critic_dev_improve')
                AND EXISTS (
                    SELECT 1 FROM jsonb_array_elements(current_agent_type_config()->'allowed_examples') elem
                    WHERE elem->>'snapshot_slug' = p_snapshot_slug
                      AND (elem->>'kind')::example_kind_enum = p_example_kind
                      AND (
                          -- NULL files_hash for whole_snapshot examples
                          (p_example_kind = 'whole_snapshot' AND (elem->>'files_hash') IS NULL)
                          OR (p_example_kind = 'file_set' AND (elem->>'files_hash') = p_files_hash)
                      )
                ),
                FALSE
            )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION get_improvement_allowed_agent_run_ids() RETURNS SETOF uuid LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT ar.agent_run_id
            FROM agent_runs ar
            WHERE current_agent_type() = 'critic_dev_improve'
              AND ar.type_config->>'agent_type' IN ('critic', 'grader')
              AND EXISTS (
                  SELECT 1 FROM jsonb_array_elements(current_agent_type_config()->'allowed_examples') elem
                  WHERE elem->>'snapshot_slug' = ar.type_config->'example'->>'snapshot_slug'
                    AND elem->>'kind' = ar.type_config->'example'->>'kind'
                    AND (
                        (ar.type_config->'example'->>'kind' = 'whole_snapshot' AND (elem->>'files_hash') IS NULL)
                        OR (ar.type_config->'example'->>'kind' = 'file_set' AND (elem->>'files_hash') = (ar.type_config->'example'->>'files_hash'))
                    )
              )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION can_access_snapshot_ground_truth(p_slug character varying) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT (current_agent_type() = 'critic_dev_optimize' AND is_train_snapshot(p_slug))
                OR (current_agent_type() = 'grader' AND p_slug = current_grader_snapshot_slug())
                OR (current_agent_type() = 'critic_dev_improve' AND is_improvement_snapshot_allowed(p_slug))
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION can_access_snapshot_ground_truth(p_slug character varying) IS 'Can agent access ground truth (TPs/FPs) for this snapshot?
- critic_dev_optimize: TRAIN only (prevents overfitting to validation)
- grader: assigned snapshot only
- critic_dev_improve: allowed snapshots from config'
    """)

    op.execute(r"""
CREATE FUNCTION can_list_snapshot_examples(p_slug character varying) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT CASE
                WHEN current_agent_type_config()->>'target_metric' = 'whole_repo'
                    THEN is_train_snapshot(p_slug)
                ELSE is_train_or_valid_snapshot(p_slug)
            END
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION can_list_snapshot_examples(p_slug character varying) IS 'Can optimizer list file_sets/examples from this snapshot?
whole_repo optimizers: TRAIN only (sample from train, validate on valid)
other optimizers: TRAIN+VALID (need to see valid examples for selection)'
    """)

    op.execute(r"""
CREATE FUNCTION can_read_agent_run_data(p_run_id uuid) RETURNS boolean LANGUAGE sql STABLE AS $$
            SELECT (current_agent_type() = 'critic_dev_optimize' AND is_train_agent_run(p_run_id))
                OR (p_run_id = current_agent_run_id())
                OR (current_agent_type() = 'critic_dev_improve'
                    AND p_run_id IN (SELECT get_improvement_allowed_agent_run_ids()))
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION can_read_agent_run_data(p_run_id uuid) IS 'Returns TRUE if current agent can read data for the given agent_run_id.
Grants access to: own run, optimizer on TRAIN runs, improvement on allowed runs.
Used by reported_issues, reported_issue_occurrences SELECT policies.'
    """)
    _notify_trigger("snapshots", "INSERT", "notify_snapshot_created", "snapshot_created")


def _create_ground_truth() -> None:
    op.execute(r"""
CREATE FUNCTION notify_gt_changed() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            v_row RECORD;
            v_item JSONB;
        BEGIN
            v_row := COALESCE(NEW, OLD);

            v_item := jsonb_build_object('table', TG_TABLE_NAME);

            CASE TG_TABLE_NAME
                WHEN 'true_positives' THEN
                    v_item := v_item || jsonb_build_object('tp_id', v_row.tp_id);
                WHEN 'true_positive_occurrences' THEN
                    v_item := v_item || jsonb_build_object('tp_id', v_row.tp_id, 'occurrence_id', v_row.occurrence_id);
                WHEN 'false_positives' THEN
                    v_item := v_item || jsonb_build_object('fp_id', v_row.fp_id);
                WHEN 'false_positive_occurrences' THEN
                    v_item := v_item || jsonb_build_object('fp_id', v_row.fp_id, 'occurrence_id', v_row.occurrence_id);
            END CASE;

            PERFORM pg_notify('grading_pending', jsonb_build_object(
                'operation', TG_OP,
                'item', v_item,
                'snapshot_slug', v_row.snapshot_slug
            )::text);
            RETURN v_row;
        END;
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION notify_gt_changed() IS 'INSERT/DELETE only (not UPDATE — wording fixes don''t need re-grade).'
    """)

    op.execute(r"""
CREATE FUNCTION validate_range_line_numbers() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            file_line_count INT;
            effective_end_line INT;
        BEGIN
            -- Unspecified line anchor: no range bounds to validate
            IF NEW.start_line IS NULL THEN
                RETURN NEW;
            END IF;

            -- Get line count for the referenced file
            SELECT line_count INTO file_line_count
            FROM snapshot_files
            WHERE snapshot_slug = NEW.snapshot_slug
              AND file_path = NEW.file_path;

            effective_end_line := COALESCE(NEW.end_line, NEW.start_line);

            -- Validate line range does not exceed file length
            IF effective_end_line > file_line_count THEN
                RAISE EXCEPTION 'Line range [%, %] exceeds file line count % for file % in snapshot %',
                    NEW.start_line, NEW.end_line, file_line_count, NEW.file_path, NEW.snapshot_slug;
            END IF;

            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION validate_range_line_numbers() IS 'Ensures end_line <= snapshot_files.line_count for ground truth ranges.'
    """)
    for kind, prefix, comment in (
        (
            "true",
            "tp",
            "Ground truth issues that SHOULD be found by critics. Each TP has occurrences in true_positive_occurrences.",
        ),
        ("false", "fp", "Patterns the labeler considers acceptable - teaches agents what NOT to flag."),
    ):
        issues, occurrences = f"{kind}_positives", f"{kind}_positive_occurrences"
        op.create_table(
            issues,
            _str("snapshot_slug", primary_key=True),
            _str(f"{prefix}_id", primary_key=True),
            _text("rationale"),
            _now("created_at"),
            _now("updated_at"),
            _slug_like(f"{prefix}_id_format", f"{prefix}_id"),
            _cascade_fk(["snapshot_slug"], "snapshots", ["slug"]),
            comment=comment,
        )
        op.create_table(
            occurrences,
            _str("snapshot_slug", primary_key=True),
            _str(f"{prefix}_id", primary_key=True),
            _str("occurrence_id", primary_key=True),
            _text("note", nullable=True),
            _text("match_file_restriction", nullable=True),
            _now("created_at"),
            _cascade_fk(["snapshot_slug", f"{prefix}_id"], issues, ["snapshot_slug", f"{prefix}_id"]),
            sa.ForeignKeyConstraint(
                ["snapshot_slug", "match_file_restriction"],
                ["file_sets.snapshot_slug", "file_sets.files_hash"],
                name=f"fk_{prefix}_occ_matchable_files",
                ondelete="RESTRICT",
            ),
            comment=f"Individual occurrences of {kind} positive {'issues' if prefix == 'tp' else 'patterns'}. Ranges stored in {prefix}_occurrence_ranges.",
        )
        _notify_trigger(issues, "INSERT OR DELETE", "notify_gt_changed", f"{issues}_changed")
        _notify_trigger(occurrences, "INSERT OR DELETE", "notify_gt_changed", f"{occurrences}_changed")
    op.create_table(
        "fp_occurrence_relevant_files",
        _str("snapshot_slug", primary_key=True),
        _str("fp_id", primary_key=True),
        _str("occurrence_id", primary_key=True),
        _str("file_path", primary_key=True),
        sa.ForeignKeyConstraint(
            ["snapshot_slug", "file_path"],
            ["snapshot_files.snapshot_slug", "snapshot_files.file_path"],
            name="fk_fp_relevant_file_snapshot_file",
            ondelete="CASCADE",
        ),
        _cascade_fk(
            ["snapshot_slug", "fp_id", "occurrence_id"],
            "false_positive_occurrences",
            ["snapshot_slug", "fp_id", "occurrence_id"],
        ),
        comment="Files that make false positive occurrences relevant (normalized from relevant_files JSONB)",
    )
    op.create_table(
        "occurrence_ranges",
        sa.Column("id", sa.Integer, primary_key=True),
        _str("snapshot_slug"),
        _str("tp_id", nullable=True),
        _str("fp_id", nullable=True),
        _str("occurrence_id"),
        _str("file_path"),
        _int("range_id", comment="0-based index within file"),
        _int("start_line", nullable=True),
        _int("end_line", nullable=True),
        _text("note", nullable=True),
        sa.CheckConstraint(
            """
            start_line IS NULL AND end_line IS NULL
            OR start_line IS NOT NULL AND (end_line IS NULL OR end_line >= start_line)
            """,
            name="occurrence_range_end_gte_start",
        ),
        sa.CheckConstraint("(tp_id IS NULL) <> (fp_id IS NULL)", name="occurrence_range_exclusive_arc"),
        sa.CheckConstraint("start_line IS NULL OR start_line >= 1", name="occurrence_range_start_line_positive"),
        sa.UniqueConstraint(
            "snapshot_slug", "tp_id", "fp_id", "occurrence_id", "file_path", "range_id", name="uq_occurrence_ranges"
        ),
        _cascade_fk(
            ["snapshot_slug", "tp_id", "occurrence_id"],
            "true_positive_occurrences",
            ["snapshot_slug", "tp_id", "occurrence_id"],
            name="fk_occurrence_range_tp",
        ),
        _cascade_fk(
            ["snapshot_slug", "fp_id", "occurrence_id"],
            "false_positive_occurrences",
            ["snapshot_slug", "fp_id", "occurrence_id"],
            name="fk_occurrence_range_fp",
        ),
        _cascade_fk(
            ["snapshot_slug", "file_path"],
            "snapshot_files",
            ["snapshot_slug", "file_path"],
            name="fk_occurrence_range_snapshot_file",
        ),
        comment="Line ranges within TP/FP occurrences (normalized from files JSONB). Exactly one of tp_id or fp_id must be set (exclusive arc pattern).",
    )
    _trigger("validate_occurrence_range_bounds", "occurrence_ranges", "INSERT OR UPDATE", "validate_range_line_numbers")
    # Recall scopes: which file sets an occurrence counts toward, and which critiques may be credited with it.
    op.create_table(
        "critic_scopes_expected_to_recall",
        _str("snapshot_slug", primary_key=True),
        _str("tp_id", primary_key=True),
        _str("occurrence_id", primary_key=True),
        _str("files_hash", primary_key=True),
        _now("created_at"),
        # PostgreSQL's generated name, cut to the identifier limit.
        _cascade_fk(
            ["snapshot_slug", "tp_id", "occurrence_id"],
            "true_positive_occurrences",
            ["snapshot_slug", "tp_id", "occurrence_id"],
            name="critic_scopes_expected_to_rec_snapshot_slug_tp_id_occurren_fkey",
        ),
        _cascade_fk(["snapshot_slug", "files_hash"], "file_sets", ["snapshot_slug", "files_hash"]),
        comment="M:N linking TP occurrences to file_sets defining EXPECTED recall scopes. Determines recall DENOMINATOR only - critics CAN find issues outside expected scopes. Each occurrence may have multiple alternative scopes (OR logic: any one suffices). Distinct from match_file_restriction which is a HARD constraint on grader credit.",
    )
    op.execute(r"""
CREATE FUNCTION is_tp_in_expected_recall_scope(p_snapshot_slug text, p_tp_id text, p_occurrence_id text, p_example_kind example_kind_enum, p_files_hash text) RETURNS boolean LANGUAGE sql STABLE
    SET search_path TO 'public' AS $$
            -- Whole-snapshot scope includes all TPs in recall denominator
            SELECT CASE
                WHEN p_example_kind = 'whole_snapshot' THEN TRUE
                ELSE EXISTS (
                    -- Check if any critic_scopes_expected_to_recall entry for this occurrence
                    -- is a subset of the reviewed scope
                    SELECT 1
                    FROM critic_scopes_expected_to_recall csetr
                    WHERE csetr.snapshot_slug = p_snapshot_slug
                      AND csetr.tp_id = p_tp_id
                      AND csetr.occurrence_id = p_occurrence_id
                      -- All files in this expected recall scope must be in the reviewed scope
                      AND NOT EXISTS (
                          SELECT 1 FROM file_set_members fsm
                          WHERE fsm.snapshot_slug = p_snapshot_slug
                            AND fsm.files_hash = csetr.files_hash
                            AND fsm.file_path NOT IN (
                                SELECT fsm2.file_path
                                FROM file_set_members fsm2
                                WHERE fsm2.snapshot_slug = p_snapshot_slug
                                  AND fsm2.files_hash = p_files_hash
                            )
                      )
                )
            END
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION is_tp_in_expected_recall_scope(p_snapshot_slug text, p_tp_id text, p_occurrence_id text, p_example_kind example_kind_enum, p_files_hash text) IS 'Returns TRUE if this TP occurrence should count toward recall denominator for the given scope.
Filters by (tp_id, occurrence_id) so only occurrences with matching scopes count.
For whole-snapshot scope, always returns TRUE.
NOTE: This determines the recall DENOMINATOR only. Critics CAN find issues outside expected scopes
(achieving >100%% recall). The match_file_restriction field separately constrains
where graders can give credit.'
    """)

    op.execute(r"""
CREATE FUNCTION is_fp_relevant_for_scope(p_snapshot_slug text, p_fp_id text, p_example_kind example_kind_enum, p_files_hash text) RETURNS boolean LANGUAGE sql STABLE
    SET search_path TO 'public' AS $$
        SELECT CASE
            WHEN p_example_kind = 'whole_snapshot' THEN TRUE
            ELSE EXISTS (
                SELECT 1
                FROM fp_occurrence_relevant_files frf
                WHERE frf.snapshot_slug = p_snapshot_slug
                  AND frf.fp_id = p_fp_id
                  AND frf.file_path IN (
                      SELECT fsm.file_path
                      FROM file_set_members fsm
                      WHERE fsm.snapshot_slug = p_snapshot_slug
                        AND fsm.files_hash = p_files_hash
                  )
            )
        END
    $$
    """)

    op.execute(r"""
CREATE FUNCTION occurrence_files_overlap(p_snapshot_slug character varying, p_files_hash character varying, p_files character varying[]) RETURNS boolean LANGUAGE sql STABLE
    SET search_path TO 'public' AS $$
        SELECT p_files_hash IS NULL
            OR EXISTS (
                SELECT 1 FROM file_set_members fsm
                WHERE fsm.snapshot_slug = p_snapshot_slug
                  AND fsm.files_hash = p_files_hash
                  AND fsm.file_path = ANY(p_files)
            )
    $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION occurrence_files_overlap(p_snapshot_slug character varying, p_files_hash character varying, p_files character varying[]) IS 'Canonical match_file_restriction matchability rule (OVERLAP).
TRUE if p_files_hash IS NULL (unrestricted) or at least one of p_files is in the
restriction file set. Single source of truth shared by matchable_occurrences()
(grading_pending view, workload estimation) and the enforce_edge_filter_scope trigger.'
    """)

    op.execute(r"""
CREATE FUNCTION matchable_occurrences(p_snapshot_slug character varying, p_files character varying[]) RETURNS TABLE(tp_id character varying, tp_occurrence_id character varying, fp_id character varying, fp_occurrence_id character varying) LANGUAGE sql STABLE AS $$
        SELECT tpo.tp_id, tpo.occurrence_id, NULL::VARCHAR, NULL::VARCHAR
        FROM true_positive_occurrences tpo
        WHERE tpo.snapshot_slug = p_snapshot_slug
          AND occurrence_files_overlap(tpo.snapshot_slug, tpo.match_file_restriction, p_files)
        UNION ALL
        SELECT NULL, NULL, fpo.fp_id, fpo.occurrence_id
        FROM false_positive_occurrences fpo
        WHERE fpo.snapshot_slug = p_snapshot_slug
          AND occurrence_files_overlap(fpo.snapshot_slug, fpo.match_file_restriction, p_files)
    $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION matchable_occurrences(p_snapshot_slug character varying, p_files character varying[]) IS 'Returns GT occurrences matchable from given files for a snapshot.
Used by:
- grading_pending view (drift detection)
- Edge validation trigger
- Workload estimation

NULL match_file_restriction = unrestricted (any critique can match)
Non-NULL = file-restricted (only critiques touching those files can match)'
    """)
    # A whole snapshot and each of its file sets, with how many TP occurrences a critic is expected to find.
    op.execute("""
        CREATE MATERIALIZED VIEW examples AS
        SELECT s.slug AS snapshot_slug,
            'whole_snapshot'::example_kind_enum AS example_kind,
            NULL::text AS files_hash,
            COALESCE((
                SELECT count(DISTINCT ROW(tpo.tp_id, tpo.occurrence_id))
                FROM true_positive_occurrences tpo
                JOIN true_positives t ON tpo.snapshot_slug = t.snapshot_slug AND tpo.tp_id = t.tp_id
                WHERE t.snapshot_slug = s.slug
            ), 0)::integer AS recall_denominator
        FROM snapshots s
        UNION ALL
        SELECT fs.snapshot_slug,
            'file_set'::example_kind_enum AS example_kind,
            fs.files_hash,
            COALESCE((
                SELECT count(DISTINCT ROW(tpo.tp_id, tpo.occurrence_id))
                FROM true_positive_occurrences tpo
                JOIN true_positives t ON tpo.snapshot_slug = t.snapshot_slug AND tpo.tp_id = t.tp_id
                WHERE t.snapshot_slug = fs.snapshot_slug
                    AND is_tp_in_expected_recall_scope(
                        fs.snapshot_slug, t.tp_id, tpo.occurrence_id, 'file_set'::example_kind_enum, fs.files_hash)
            ), 0)::integer AS recall_denominator
        FROM file_sets fs
        WITH NO DATA
    """)


def _create_critiques() -> None:
    op.execute(r"""
CREATE FUNCTION notify_critique_changed() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            v_snapshot_slug VARCHAR;
            v_item JSONB;
        BEGIN
            SELECT ar.type_config->'example'->>'snapshot_slug'
            INTO v_snapshot_slug
            FROM agent_runs ar
            WHERE ar.agent_run_id = NEW.agent_run_id;

            IF v_snapshot_slug IS NOT NULL THEN
                v_item := jsonb_build_object('table', TG_TABLE_NAME);

                CASE TG_TABLE_NAME
                    WHEN 'reported_issues' THEN
                        v_item := v_item || jsonb_build_object(
                            'agent_run_id', NEW.agent_run_id,
                            'issue_id', NEW.issue_id
                        );
                    WHEN 'reported_issue_occurrences' THEN
                        v_item := v_item || jsonb_build_object(
                            'occurrence_id', NEW.id,
                            'agent_run_id', NEW.agent_run_id,
                            'reported_issue_id', NEW.reported_issue_id
                        );
                END CASE;

                PERFORM pg_notify('grading_pending', jsonb_build_object(
                    'operation', TG_OP,
                    'item', v_item,
                    'snapshot_slug', v_snapshot_slug
                )::text);
            END IF;

            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION notify_critique_changed() IS 'Looks up snapshot_slug from agent_run type_config (critique tables don''t store it directly).'
    """)

    op.execute(r"""
CREATE FUNCTION validate_reported_issue_occ_basic_line_numbers() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            invalid_count INTEGER;
        BEGIN
            SELECT COUNT(*) INTO invalid_count
            FROM jsonb_array_elements(NEW.locations) AS loc
            WHERE (loc->>'start_line' IS NOT NULL AND (loc->>'start_line')::int < 1)
               OR (loc->>'end_line' IS NOT NULL AND (loc->>'end_line')::int < 1)
               OR (loc->>'start_line' IS NOT NULL AND loc->>'end_line' IS NOT NULL
                   AND (loc->>'end_line')::int < (loc->>'start_line')::int);

            IF invalid_count > 0 THEN
                RAISE EXCEPTION 'Invalid line numbers in reported issue occurrence: line numbers must be >= 1 and end_line >= start_line';
            END IF;

            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION validate_reported_issue_occ_basic_line_numbers() IS 'Basic checks (>= 1, end >= start). Cross-file validation in validate_reported_issue_line_numbers().'
    """)

    op.execute(r"""
CREATE FUNCTION validate_reported_issue_line_numbers() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
          loc jsonb;
          file_path text;
          start_ln int;
          end_ln int;
          max_lines int;
          example_snapshot text;
        BEGIN
          -- Get snapshot slug from agent run
          SELECT ar.type_config -> 'example' ->> 'snapshot_slug'
          INTO example_snapshot
          FROM agent_runs ar
          JOIN reported_issues ri ON ri.agent_run_id = ar.agent_run_id
          WHERE ar.agent_run_id = NEW.agent_run_id;

          -- Iterate through locations array
          FOR loc IN SELECT * FROM jsonb_array_elements(NEW.locations)
          LOOP
            file_path := loc->>'file';
            start_ln := (loc->>'start_line')::int;
            end_ln := (loc->>'end_line')::int;

            -- Skip if no line numbers specified
            CONTINUE WHEN start_ln IS NULL AND end_ln IS NULL;

            -- Get file's line count from snapshot_files
            SELECT line_count INTO max_lines
            FROM snapshot_files sf
            WHERE sf.snapshot_slug = example_snapshot
              AND sf.file_path = file_path;

            IF NOT FOUND THEN
              RAISE EXCEPTION 'File % not found in snapshot_files for snapshot %',
                file_path, example_snapshot;
            END IF;

            -- Validate line numbers against file bounds
            -- Use <= because line N exists in an N-line file (1-based indexing, inclusive range)
            IF start_ln IS NOT NULL AND start_ln > max_lines THEN
              RAISE EXCEPTION 'start_line % exceeds file line_count % for % (valid range: 1..%)',
                start_ln, max_lines, file_path, max_lines;
            END IF;

            IF end_ln IS NOT NULL AND end_ln > max_lines THEN
              RAISE EXCEPTION 'end_line % exceeds file line_count % for % (valid range: 1..%)',
                end_ln, max_lines, file_path, max_lines;
            END IF;
          END LOOP;

          RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION validate_reported_issue_line_numbers() IS 'Line numbers are 1-based inclusive: for line_count=N, valid range is 1..N.'
    """)
    op.create_table(
        "reported_issues",
        _uuid(
            "agent_run_id",
            primary_key=True,
            comment="FK to agent_runs - identifies which agent run reported this issue",
        ),
        _str("issue_id", primary_key=True),
        _text("rationale"),
        _now("created_at"),
        _now("updated_at"),
        _slug_like("issue_id_format", "issue_id"),
        _cascade_fk(["agent_run_id"], "agent_runs", ["agent_run_id"]),
        comment="Issues reported by critic agents. Each issue has a rationale and one or more occurrences. RLS: Critic sees own run only. Grader sees graded run only. Optimizer sees TRAIN runs.",
    )
    op.create_table(
        "reported_issue_occurrences",
        sa.Column("id", sa.Integer, primary_key=True),
        _uuid("agent_run_id", comment="FK to agent_runs (denormalized from reported_issues for RLS efficiency)"),
        _str("reported_issue_id"),
        sa.Column(
            "locations", postgresql.JSONB, nullable=False, comment="1+ location anchors: {file, start_line?, end_line?}"
        ),
        sa.Column("cancelled_at", sa.DateTime),
        _text("cancellation_reason", nullable=True),
        _now("created_at"),
        _now("updated_at"),
        sa.CheckConstraint("jsonb_array_length(locations) > 0", name="locations_not_empty"),
        # PostgreSQL's generated name, cut to the identifier limit.
        _cascade_fk(
            ["agent_run_id", "reported_issue_id"],
            "reported_issues",
            ["agent_run_id", "issue_id"],
            name="reported_issue_occurrences_agent_run_id_reported_issue_id_fkey",
        ),
        comment="Locations where a reported issue occurs. Each occurrence has file path and line range. RLS: Same as reported_issues (scoped by agent_run_id).",
    )
    _notify_trigger("reported_issues", "INSERT", "notify_critique_changed", "reported_issues_changed")
    _notify_trigger(
        "reported_issue_occurrences", "INSERT", "notify_critique_changed", "reported_issue_occurrences_changed"
    )
    _trigger(
        "validate_reported_issue_occ_basic_line_numbers_trigger",
        "reported_issue_occurrences",
        "INSERT OR UPDATE",
        "validate_reported_issue_occ_basic_line_numbers",
    )


def _create_grading() -> None:
    op.execute(r"""
CREATE FUNCTION is_critique_on_grader_snapshot(p_critique_run_id uuid) RETURNS boolean LANGUAGE sql STABLE SECURITY DEFINER AS $$
            SELECT EXISTS (
                SELECT 1 FROM agent_runs critique
                WHERE critique.agent_run_id = p_critique_run_id
                  AND (critique.type_config->>'agent_type') = 'critic'
                  AND (critique.type_config->'example'->>'snapshot_slug') = current_grader_snapshot_slug()
            )
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_edge_credit_sum() RETURNS trigger LANGUAGE plpgsql AS $$
        DECLARE
            current_total FLOAT;
        BEGIN
            -- Get current total (excluding this row if updating)
            IF NEW.tp_id IS NOT NULL THEN
                SELECT COALESCE(SUM(credit), 0.0) INTO current_total
                FROM grading_edges
                WHERE critique_run_id = NEW.critique_run_id
                  AND tp_id = NEW.tp_id
                  AND tp_occurrence_id = NEW.tp_occurrence_id
                  AND id != COALESCE(NEW.id, -1);
            ELSE
                SELECT COALESCE(SUM(credit), 0.0) INTO current_total
                FROM grading_edges
                WHERE critique_run_id = NEW.critique_run_id
                  AND fp_id = NEW.fp_id
                  AND fp_occurrence_id = NEW.fp_occurrence_id
                  AND id != COALESCE(NEW.id, -1);
            END IF;

            -- Check if adding new credit would exceed 1.0
            IF current_total + NEW.credit > 1.0 THEN
                RAISE EXCEPTION 'Credit sum for occurrence would exceed 1.0 (current: %, new: %)',
                    current_total, NEW.credit;
            END IF;

            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_edge_matches_filter_scope() RETURNS trigger LANGUAGE plpgsql
    SET search_path TO 'public' AS $$
    DECLARE
        filter_hash TEXT;
        reported_files VARCHAR[];
    BEGIN
        IF NEW.tp_id IS NOT NULL THEN
            SELECT match_file_restriction INTO filter_hash
            FROM true_positive_occurrences
            WHERE snapshot_slug = NEW.snapshot_slug
              AND tp_id = NEW.tp_id
              AND occurrence_id = NEW.tp_occurrence_id;
        ELSE
            SELECT match_file_restriction INTO filter_hash
            FROM false_positive_occurrences
            WHERE snapshot_slug = NEW.snapshot_slug
              AND fp_id = NEW.fp_id
              AND occurrence_id = NEW.fp_occurrence_id;
        END IF;

        IF filter_hash IS NULL THEN
            RETURN NEW;
        END IF;

        -- Files this critique issue reported (reported_issue_occurrences.locations
        -- is a JSONB array of {file, start_line?, end_line?}).
        SELECT array_agg(DISTINCT loc->>'file')
        INTO reported_files
        FROM reported_issue_occurrences rio
        CROSS JOIN LATERAL jsonb_array_elements(rio.locations) AS loc
        WHERE rio.agent_run_id = NEW.critique_run_id
          AND rio.reported_issue_id = NEW.critique_issue_id
          AND loc->>'file' IS NOT NULL;

        IF NOT occurrence_files_overlap(NEW.snapshot_slug, filter_hash, COALESCE(reported_files, ARRAY[]::VARCHAR[])) THEN
            RAISE EXCEPTION 'Critique issue % reports no files overlapping target occurrence match_file_restriction scope (filter: %)',
                NEW.critique_issue_id, filter_hash;
        END IF;

        RETURN NEW;
    END;
    $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION check_edge_matches_filter_scope() IS 'Validates that grading edges only target occurrences whose match_file_restriction
includes the files where the critique issue was reported. Prevents matching
a critique to an occurrence that could not have been found from those files.'
    """)

    op.execute(r"""
CREATE FUNCTION check_positive_edge_not_clustered() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF NEW.credit > 0 AND EXISTS (
                SELECT 1 FROM issue_cluster_members icm
                WHERE icm.critique_run_id = NEW.critique_run_id
                  AND icm.critique_issue_id = NEW.critique_issue_id
            ) THEN
                RAISE EXCEPTION
                    'Cannot assign credit > 0 to issue (%, %) — remove from cluster first',
                    NEW.critique_run_id, NEW.critique_issue_id;
            END IF;
            RETURN NEW;
        END;
        $$
    """)
    op.create_table(
        "grading_edges",
        sa.Column("id", sa.Integer, primary_key=True),
        _uuid("critique_run_id"),
        _str("critique_issue_id"),
        _str("snapshot_slug"),
        _str("tp_id", nullable=True),
        _str("tp_occurrence_id", nullable=True),
        _str("fp_id", nullable=True),
        _str("fp_occurrence_id", nullable=True),
        sa.Column("credit", sa.Double, nullable=False),
        _text("rationale"),
        _uuid("grader_run_id"),
        _now("created_at"),
        sa.CheckConstraint("credit >= 0.0 AND credit <= 1.0", name="credit_range_edge"),
        sa.CheckConstraint(
            """
            tp_id IS NOT NULL AND tp_occurrence_id IS NOT NULL AND fp_id IS NULL AND fp_occurrence_id IS NULL
            OR fp_id IS NOT NULL AND fp_occurrence_id IS NOT NULL AND tp_id IS NULL AND tp_occurrence_id IS NULL
            """,
            name="exactly_one_target_edge",
        ),
        sa.UniqueConstraint(
            "critique_run_id", "critique_issue_id", "fp_id", "fp_occurrence_id", name="uq_grading_edges_fp"
        ),
        sa.UniqueConstraint(
            "critique_run_id", "critique_issue_id", "tp_id", "tp_occurrence_id", name="uq_grading_edges_tp"
        ),
        _cascade_fk(
            ["critique_run_id", "critique_issue_id"],
            "reported_issues",
            ["agent_run_id", "issue_id"],
            name="fk_grading_edges_critique",
        ),
        _cascade_fk(
            ["snapshot_slug", "fp_id", "fp_occurrence_id"],
            "false_positive_occurrences",
            ["snapshot_slug", "fp_id", "occurrence_id"],
            name="fk_grading_edges_fp",
        ),
        _cascade_fk(["grader_run_id"], "agent_runs", ["agent_run_id"], name="fk_grading_edges_grader"),
        _cascade_fk(
            ["snapshot_slug", "tp_id", "tp_occurrence_id"],
            "true_positive_occurrences",
            ["snapshot_slug", "tp_id", "occurrence_id"],
            name="fk_grading_edges_tp",
        ),
        comment="Bipartite graph edges from critique issues to GT occurrences. Each edge = grader judgment on whether a critique matches a GT occurrence. Exactly one of TP or FP target set. Credit 0.0-1.0 for TPs, 0.0 for FPs. Drift = missing edges (see grading_pending view).",
    )
    _trigger("enforce_edge_credit_sum", "grading_edges", "INSERT OR UPDATE", "check_edge_credit_sum")
    _trigger("enforce_edge_filter_scope", "grading_edges", "INSERT OR UPDATE", "check_edge_matches_filter_scope")
    _trigger(
        "trg_check_positive_edge_not_clustered",
        "grading_edges",
        "INSERT OR UPDATE",
        "check_positive_edge_not_clustered",
    )
    op.execute("""
        CREATE VIEW grading_edge_credit_sums AS
        SELECT critique_run_id, tp_id, tp_occurrence_id, fp_id, fp_occurrence_id, sum(credit) AS total_credit
        FROM grading_edges
        GROUP BY critique_run_id, tp_id, tp_occurrence_id, fp_id, fp_occurrence_id
    """)
    # One row per (critique issue, matchable occurrence) that no grader has judged yet.
    op.execute("""
        CREATE VIEW grading_pending AS
        WITH critique_issues AS (
            SELECT ri.agent_run_id AS critique_run_id,
                ri.issue_id AS critique_issue_id,
                ar.type_config -> 'example' ->> 'snapshot_slug' AS snapshot_slug,
                array_agg(DISTINCT loc.value ->> 'file') FILTER (WHERE (loc.value ->> 'file') IS NOT NULL)
                    AS reported_files
            FROM reported_issues ri
            JOIN agent_runs ar ON ar.agent_run_id = ri.agent_run_id
            LEFT JOIN reported_issue_occurrences rio
                ON rio.agent_run_id = ri.agent_run_id AND rio.reported_issue_id = ri.issue_id
            LEFT JOIN LATERAL jsonb_array_elements(rio.locations) loc(value) ON true
            WHERE ar.type_config ->> 'agent_type' = 'critic'
            GROUP BY ri.agent_run_id, ri.issue_id, ar.type_config
        )
        SELECT ci.critique_run_id, ci.critique_issue_id, ci.snapshot_slug, mo.tp_id, mo.tp_occurrence_id,
            NULL::character varying AS fp_id, NULL::character varying AS fp_occurrence_id
        FROM critique_issues ci
        CROSS JOIN LATERAL matchable_occurrences(ci.snapshot_slug::character varying, ci.reported_files::character varying[])
            mo(tp_id, tp_occurrence_id, fp_id, fp_occurrence_id)
        WHERE mo.tp_id IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM grading_edges ge
            WHERE ge.critique_run_id = ci.critique_run_id AND ge.critique_issue_id = ci.critique_issue_id
                AND ge.tp_id = mo.tp_id AND ge.tp_occurrence_id = mo.tp_occurrence_id
        )
        UNION ALL
        SELECT ci.critique_run_id, ci.critique_issue_id, ci.snapshot_slug,
            NULL::character varying AS tp_id, NULL::character varying AS tp_occurrence_id,
            mo.fp_id, mo.fp_occurrence_id
        FROM critique_issues ci
        CROSS JOIN LATERAL matchable_occurrences(ci.snapshot_slug::character varying, ci.reported_files::character varying[])
            mo(tp_id, tp_occurrence_id, fp_id, fp_occurrence_id)
        WHERE mo.fp_id IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM grading_edges ge
            WHERE ge.critique_run_id = ci.critique_run_id AND ge.critique_issue_id = ci.critique_issue_id
                AND ge.fp_id = mo.fp_id AND ge.fp_occurrence_id = mo.fp_occurrence_id
        )
    """)
    op.execute(r"""
COMMENT ON VIEW grading_pending IS 'Missing grading edges (drift detection). Includes all critic runs with
reported issues (including in_progress — grading can start before critic exits).
When this view returns no rows for a run, grading is complete for that run.
recall_by_run.missing_grading_edges is derived from this view.'
    """)


def _create_clustering() -> None:
    op.execute(r"""
CREATE FUNCTION check_cluster_member_no_positive_edges() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF EXISTS (
                SELECT 1 FROM grading_edges ge
                WHERE ge.critique_run_id = NEW.critique_run_id
                  AND ge.critique_issue_id = NEW.critique_issue_id
                  AND ge.credit > 0
            ) THEN
                RAISE EXCEPTION
                    'Cannot cluster issue (%, %) — it has grading edges with credit > 0',
                    NEW.critique_run_id, NEW.critique_issue_id;
            END IF;
            RETURN NEW;
        END;
        $$
    """)

    op.execute(r"""
CREATE FUNCTION check_cluster_not_empty() RETURNS trigger LANGUAGE plpgsql AS $$
        BEGIN
            IF NOT EXISTS (
                SELECT 1 FROM issue_cluster_members icm
                WHERE icm.snapshot_slug = OLD.snapshot_slug
                  AND icm.cluster_id = OLD.cluster_id
            ) THEN
                RAISE EXCEPTION
                    'Cluster (%, %) would become empty — delete the cluster instead',
                    OLD.snapshot_slug, OLD.cluster_id;
            END IF;
            RETURN OLD;
        END;
        $$
    """)
    op.create_table(
        "issue_clusters",
        _str("snapshot_slug", primary_key=True),
        _str("cluster_id", primary_key=True),
        _text("rationale"),
        _uuid("grader_run_id"),
        _now("created_at"),
        _cascade_fk(["grader_run_id"], "agent_runs", ["agent_run_id"]),
        _cascade_fk(["snapshot_slug"], "snapshots", ["slug"]),
        comment="Clusters of unmatched critique issues reporting the same novel finding.",
    )
    op.create_table(
        "issue_cluster_members",
        _str("snapshot_slug", primary_key=True),
        _str("cluster_id", primary_key=True),
        _uuid("critique_run_id", primary_key=True),
        _str("critique_issue_id", primary_key=True),
        _text("rationale"),
        _uuid("grader_run_id"),
        _now("created_at"),
        sa.UniqueConstraint("critique_run_id", "critique_issue_id", name="uq_issue_cluster_member_issue"),
        # PostgreSQL's generated name, cut to the identifier limit.
        _cascade_fk(
            ["critique_run_id", "critique_issue_id"],
            "reported_issues",
            ["agent_run_id", "issue_id"],
            name="issue_cluster_members_critique_run_id_critique_issue_id_fkey",
        ),
        _cascade_fk(["grader_run_id"], "agent_runs", ["agent_run_id"]),
        _cascade_fk(["snapshot_slug", "cluster_id"], "issue_clusters", ["snapshot_slug", "cluster_id"]),
        comment="Membership of critique issues in clusters. Each issue belongs to at most one cluster.",
    )
    _trigger(
        "trg_check_cluster_member_no_positive_edges",
        "issue_cluster_members",
        "INSERT OR UPDATE",
        "check_cluster_member_no_positive_edges",
    )
    op.execute(
        "CREATE CONSTRAINT TRIGGER trg_check_cluster_not_empty AFTER DELETE ON issue_cluster_members "
        "DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION check_cluster_not_empty()"
    )
    op.execute("""
        CREATE VIEW clustering_pending AS
        SELECT ri.agent_run_id AS critique_run_id,
            ri.issue_id AS critique_issue_id,
            ar.type_config -> 'example' ->> 'snapshot_slug' AS snapshot_slug
        FROM reported_issues ri
        JOIN agent_runs ar ON ar.agent_run_id = ri.agent_run_id
        WHERE ar.type_config ->> 'agent_type' = 'critic'
            AND NOT EXISTS (
                SELECT 1 FROM grading_pending gp
                WHERE gp.critique_run_id = ri.agent_run_id AND gp.critique_issue_id = ri.issue_id
            )
            AND NOT EXISTS (
                SELECT 1 FROM grading_edges ge
                WHERE ge.critique_run_id = ri.agent_run_id AND ge.critique_issue_id = ri.issue_id AND ge.credit > 0
            )
            AND NOT EXISTS (
                SELECT 1 FROM issue_cluster_members icm
                WHERE icm.critique_run_id = ri.agent_run_id AND icm.critique_issue_id = ri.issue_id
            )
    """)
    op.execute(
        "COMMENT ON VIEW clustering_pending IS 'Critique issues fully graded with no positive match and not yet "
        "clustered. When empty for a snapshot, all unmatched issues have been assigned to clusters.'"
    )


def _create_scores() -> None:
    op.execute(r"""
CREATE FUNCTION compute_stats_with_ci(vals double precision[]) RETURNS stats_with_ci LANGUAGE sql IMMUTABLE AS $$
            SELECT ROW(
                count(*)::integer,
                avg(v),
                min(v),
                max(v),
                CASE WHEN count(*) > 1 THEN avg(v) - 1.96 * stddev_samp(v) / sqrt(count(*)) ELSE NULL END,
                CASE WHEN count(*) > 1 THEN avg(v) + 1.96 * stddev_samp(v) / sqrt(count(*)) ELSE NULL END
            )::stats_with_ci
            FROM unnest(vals) AS v
        $$
    """)

    op.execute(r"""
CREATE FUNCTION scale_stats(s stats_with_ci, divisor double precision) RETURNS stats_with_ci LANGUAGE sql IMMUTABLE AS $$
            SELECT CASE WHEN divisor = 0 THEN
                ROW(s.n, 0.0, 0.0, 0.0, NULL, NULL)::stats_with_ci
            ELSE
                ROW(
                    s.n,
                    s.mean / divisor,
                    s.min / divisor,
                    s.max / divisor,
                    s.lcb95 / divisor,
                    s.ucb95 / divisor
                )::stats_with_ci
            END
        $$
    """)

    op.execute(r"""
CREATE FUNCTION agg_status_counts(statuses agent_run_status_enum[]) RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
            SELECT jsonb_object_agg(s, cnt)
            FROM (
                SELECT s, count(*) AS cnt
                FROM unnest(statuses) AS s
                GROUP BY s
            ) sub
        $$
    """)

    op.execute(r"""
CREATE FUNCTION agg_status_counts(counts jsonb[]) RETURNS jsonb LANGUAGE sql IMMUTABLE AS $$
            SELECT COALESCE(
                jsonb_object_agg(key, total),
                '{}'::jsonb
            )
            FROM (
                SELECT key, SUM(value::bigint) AS total
                FROM unnest(counts) AS c,
                     jsonb_each_text(c) AS kv(key, value)
                GROUP BY key
            ) sub
        $$
    """)

    op.execute(r"""
CREATE FUNCTION get_validation_full_snapshot_aggregates() RETURNS TABLE(snapshot_slug text, critic_image_digest text, critic_model text, critic_run_id uuid, status agent_run_status_enum, total_credit double precision, n_occurrences integer) LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path TO 'public' AS $$
        DECLARE
            config jsonb;
        BEGIN
            config := current_agent_type_config();

            IF config IS NULL OR config->>'target_metric' != 'whole-repo' THEN
                RAISE EXCEPTION 'Access denied: get_validation_full_snapshot_aggregates() requires whole-repo target_metric';
            END IF;

            RETURN QUERY
            SELECT
                toc.snapshot_slug,
                toc.critic_image_digest,
                toc.critic_model,
                toc.critic_run_id,
                cr.status,
                SUM(toc.found_credit)::double precision AS total_credit,
                CAST(COUNT(*) AS integer) AS n_occurrences
            FROM tp_occurrence_credits toc
            JOIN snapshots s ON toc.snapshot_slug = s.slug
            JOIN agent_runs cr ON toc.critic_run_id = cr.agent_run_id
            WHERE s.split = 'valid'::split_enum
              AND toc.example_kind = 'whole_snapshot'
              AND (cr.type_config->>'agent_type') = 'critic'
            GROUP BY toc.snapshot_slug, toc.critic_image_digest, toc.critic_model,
                     toc.critic_run_id, cr.status
            ORDER BY toc.snapshot_slug, toc.critic_image_digest, toc.critic_model,
                     toc.critic_run_id;
        END;
        $$
    """)

    op.execute(r"""
COMMENT ON FUNCTION get_validation_full_snapshot_aggregates() IS 'Black-box validation metrics for whole-repo mode.
Returns per-critic-run recall for VALID split, whole_snapshot example_kind only.
Requires caller to be a whole-repo mode agent (critic_dev_optimize or critic_dev_improve).'
    """)
    op.execute("""
        CREATE VIEW tp_occurrence_credits AS
        SELECT cr.type_config -> 'example' ->> 'snapshot_slug' AS snapshot_slug,
            s.split, ex.example_kind, ex.files_hash, tpo.tp_id, tpo.occurrence_id,
            cr.agent_run_id AS critic_run_id,
            cr.image_digest AS critic_image_digest,
            cr.model AS critic_model,
            COALESCE(sum(ge.credit), 0.0) AS found_credit
        FROM agent_runs cr
        JOIN snapshots s ON cr.type_config -> 'example' ->> 'snapshot_slug' = s.slug
        JOIN examples ex
            ON cr.type_config -> 'example' ->> 'snapshot_slug' = ex.snapshot_slug
            AND (cr.type_config -> 'example' ->> 'kind')::example_kind_enum = ex.example_kind
            AND COALESCE(cr.type_config -> 'example' ->> 'files_hash', '') = COALESCE(ex.files_hash, '')
        CROSS JOIN true_positive_occurrences tpo
        LEFT JOIN grading_edges ge
            ON ge.critique_run_id = cr.agent_run_id AND ge.snapshot_slug = tpo.snapshot_slug
            AND ge.tp_id = tpo.tp_id AND ge.tp_occurrence_id = tpo.occurrence_id
        WHERE cr.type_config ->> 'agent_type' = 'critic'
            AND cr.type_config -> 'example' ->> 'snapshot_slug' = tpo.snapshot_slug
            AND is_tp_in_expected_recall_scope(
                tpo.snapshot_slug, tpo.tp_id, tpo.occurrence_id, ex.example_kind, ex.files_hash)
        GROUP BY cr.agent_run_id, s.split, ex.example_kind, ex.files_hash, tpo.snapshot_slug, tpo.tp_id,
            tpo.occurrence_id, cr.image_digest, cr.model
    """)
    op.execute("""
        CREATE VIEW occurrence_statistics AS
        SELECT snapshot_slug, split, example_kind, files_hash, tp_id, occurrence_id, critic_image_digest, critic_model,
            compute_stats_with_ci(array_agg(found_credit)) AS credit_stats
        FROM tp_occurrence_credits
        GROUP BY snapshot_slug, split, example_kind, files_hash, tp_id, occurrence_id, critic_image_digest, critic_model
    """)
    op.execute("""
        CREATE VIEW recall_by_run AS
        WITH per_run AS (
            SELECT cr.type_config -> 'example' ->> 'snapshot_slug' AS snapshot_slug,
                e.example_kind, e.files_hash, s.split, e.recall_denominator,
                cr.agent_run_id AS critic_run_id,
                cr.image_digest AS critic_image_digest,
                cr.model AS critic_model,
                cr.status AS critic_status,
                COALESCE(
                    (SELECT sum(toc.found_credit) FROM tp_occurrence_credits toc WHERE toc.critic_run_id = cr.agent_run_id),
                    0.0
                ) AS total_credit,
                (SELECT count(*) FROM grading_pending gp WHERE gp.critique_run_id = cr.agent_run_id)
                    AS missing_grading_edges
            FROM agent_runs cr
            JOIN examples e
                ON cr.type_config -> 'example' ->> 'snapshot_slug' = e.snapshot_slug
                AND (cr.type_config -> 'example' ->> 'kind')::example_kind_enum = e.example_kind
                AND COALESCE(cr.type_config -> 'example' ->> 'files_hash', '') = COALESCE(e.files_hash, '')
            JOIN snapshots s ON cr.type_config -> 'example' ->> 'snapshot_slug' = s.slug
            WHERE cr.type_config ->> 'agent_type' = 'critic'
        )
        SELECT snapshot_slug, example_kind, files_hash, split, recall_denominator, critic_run_id, critic_image_digest,
            critic_model, critic_status, total_credit,
            CASE
                WHEN recall_denominator > 0 THEN total_credit / recall_denominator::double precision
                ELSE 0.0
            END AS recall,
            missing_grading_edges
        FROM per_run
    """)
    op.execute("""
        CREATE VIEW recall_by_definition_example AS
        WITH raw_stats AS (
            SELECT rbr.critic_image_digest, rbr.critic_model, rbr.snapshot_slug, rbr.example_kind, rbr.files_hash,
                rbr.split,
                max(rbr.recall_denominator) AS recall_denominator,
                count(*)::integer AS n_runs,
                agg_status_counts(array_agg(rbr.critic_status)) AS status_counts,
                compute_stats_with_ci(array_agg(rbr.total_credit)) AS credit_stats
            FROM recall_by_run rbr
            GROUP BY rbr.critic_image_digest, rbr.critic_model, rbr.snapshot_slug, rbr.example_kind, rbr.files_hash,
                rbr.split
        )
        SELECT critic_image_digest, critic_model, snapshot_slug, example_kind, files_hash, split, recall_denominator,
            n_runs, status_counts, credit_stats,
            scale_stats(credit_stats, recall_denominator::double precision) AS recall_stats
        FROM raw_stats
    """)
    op.execute("""
        CREATE VIEW pareto_frontier_by_example AS
        WITH best_scores AS (
            SELECT recall_by_definition_example.snapshot_slug, recall_by_definition_example.example_kind,
                recall_by_definition_example.files_hash, recall_by_definition_example.split,
                max(recall_by_definition_example.recall_denominator) AS recall_denominator,
                recall_by_definition_example.critic_model,
                max(COALESCE((recall_by_definition_example.credit_stats).mean, 0.0)) AS best_mean_credit
            FROM recall_by_definition_example
            GROUP BY recall_by_definition_example.snapshot_slug, recall_by_definition_example.example_kind,
                recall_by_definition_example.files_hash, recall_by_definition_example.split,
                recall_by_definition_example.critic_model
        ), ranked AS (
            SELECT rbde.critic_image_digest, rbde.critic_model, rbde.snapshot_slug, rbde.example_kind,
                rbde.files_hash, rbde.split, rbde.recall_denominator, rbde.n_runs, rbde.status_counts,
                rbde.credit_stats, rbde.recall_stats,
                (rbde.credit_stats).mean AS mean_credit,
                bs.best_mean_credit
            FROM recall_by_definition_example rbde
            JOIN best_scores bs USING (snapshot_slug, example_kind, files_hash, split, critic_model)
            WHERE COALESCE((rbde.credit_stats).mean, 0.0) = bs.best_mean_credit
        )
        SELECT snapshot_slug, example_kind, files_hash, split,
            max(recall_denominator) AS recall_denominator,
            critic_model,
            jsonb_agg(DISTINCT jsonb_build_object(
                'image_digest', critic_image_digest, 'credit_stats', credit_stats, 'n_runs', n_runs
            )) AS winning_definitions,
            best_mean_credit
        FROM ranked
        GROUP BY snapshot_slug, example_kind, files_hash, split, critic_model, best_mean_credit
    """)
    op.execute("""
        CREATE VIEW recall_by_definition_split_kind AS
        WITH example_counts AS (
            SELECT per_example.split, per_example.example_kind, per_example.critic_image_digest,
                per_example.critic_model,
                count(*)::integer AS n_examples,
                sum(per_example.recall_denominator)::integer AS recall_denominator
            FROM (
                SELECT DISTINCT recall_by_definition_example.split, recall_by_definition_example.example_kind,
                    recall_by_definition_example.files_hash, recall_by_definition_example.recall_denominator,
                    recall_by_definition_example.critic_image_digest, recall_by_definition_example.critic_model
                FROM recall_by_definition_example
            ) per_example
            GROUP BY per_example.split, per_example.example_kind, per_example.critic_image_digest,
                per_example.critic_model
        ), run_stats AS (
            SELECT recall_by_definition_example.split, recall_by_definition_example.example_kind,
                recall_by_definition_example.critic_image_digest, recall_by_definition_example.critic_model,
                count(*)::integer AS n_runs,
                agg_status_counts(array_agg(recall_by_definition_example.status_counts)) AS status_counts,
                compute_stats_with_ci(array_agg(COALESCE((recall_by_definition_example.credit_stats).mean, 0.0)))
                    AS credit_stats,
                count(*) FILTER (WHERE COALESCE((recall_by_definition_example.credit_stats).mean, 0.0) = 0.0)::integer
                    AS zero_count
            FROM recall_by_definition_example
            GROUP BY recall_by_definition_example.split, recall_by_definition_example.example_kind,
                recall_by_definition_example.critic_image_digest, recall_by_definition_example.critic_model
        )
        SELECT rs.split, rs.example_kind, rs.critic_image_digest, rs.critic_model, ec.n_examples, rs.n_runs,
            ec.recall_denominator, rs.status_counts, rs.credit_stats,
            scale_stats(rs.credit_stats, ec.recall_denominator::double precision) AS recall_stats,
            rs.zero_count
        FROM run_stats rs
        JOIN example_counts ec USING (split, example_kind, critic_image_digest, critic_model)
    """)
    op.execute("""
        CREATE VIEW recall_by_example AS
        WITH raw_stats AS (
            SELECT rbde.snapshot_slug, rbde.example_kind, rbde.files_hash, rbde.split,
                max(rbde.recall_denominator) AS recall_denominator,
                rbde.critic_model,
                sum(rbde.n_runs)::integer AS n_runs,
                agg_status_counts(array_agg(rbde.status_counts)) AS status_counts,
                compute_stats_with_ci(array_agg(COALESCE((rbde.credit_stats).mean, 0.0))) AS credit_stats
            FROM recall_by_definition_example rbde
            GROUP BY rbde.snapshot_slug, rbde.example_kind, rbde.files_hash, rbde.split, rbde.critic_model
        )
        SELECT snapshot_slug, example_kind, files_hash, split, recall_denominator, critic_model, n_runs, status_counts,
            credit_stats,
            scale_stats(credit_stats, recall_denominator::double precision) AS recall_stats
        FROM raw_stats
    """)
    op.execute("""
        CREATE VIEW validation_recall_by_definition AS
        SELECT critic_image_digest, critic_model,
            compute_stats_with_ci(array_agg(total_credit / NULLIF(n_occurrences, 0)::double precision)) AS recall_stats
        FROM get_validation_full_snapshot_aggregates()
        GROUP BY critic_image_digest, critic_model
    """)


def _policy(name: str, table: str, clause: str) -> None:
    op.execute(f"CREATE POLICY {name} ON {table} {clause}")


def _enable_row_level_security() -> None:
    for table in (
        "agent_definitions",
        "agent_runs",
        "llm_requests",
        "snapshots",
        "file_sets",
        "file_set_members",
        "true_positives",
        "true_positive_occurrences",
        "false_positives",
        "false_positive_occurrences",
        "fp_occurrence_relevant_files",
        "occurrence_ranges",
        "critic_scopes_expected_to_recall",
        "reported_issues",
        "reported_issue_occurrences",
        "grading_edges",
        "issue_clusters",
        "issue_cluster_members",
    ):
        op.execute(f"ALTER TABLE {table} ENABLE ROW LEVEL SECURITY")
        _policy("evaluator_select_all", table, "FOR SELECT TO evaluator USING (true)")

    _policy("agent_definitions_select", "agent_definitions", "FOR SELECT USING (true)")
    _policy("agent_definitions_insert", "agent_definitions", "FOR INSERT WITH CHECK (current_agent_run_id() IS NULL)")
    _policy(
        "agent_runs_agent_select",
        "agent_runs",
        """
        FOR SELECT USING (
            current_agent_type() = 'critic_dev_optimize' AND (
                type_config ->> 'agent_type' = 'critic'
                    AND is_train_snapshot(type_config -> 'example' ->> 'snapshot_slug')
                OR type_config ->> 'agent_type' = 'grader' AND is_train_snapshot(type_config ->> 'snapshot_slug')
            )
            OR agent_run_id = current_agent_run_id()
            OR current_agent_type() = 'grader' AND type_config ->> 'agent_type' = 'critic'
                AND type_config -> 'example' ->> 'snapshot_slug' = current_grader_snapshot_slug()
            OR current_agent_type() = 'critic_dev_improve' AND type_config ->> 'agent_type' IN ('critic', 'grader')
                AND is_improvement_example_allowed(
                    type_config -> 'example' ->> 'snapshot_slug',
                    (type_config -> 'example' ->> 'kind')::example_kind_enum,
                    type_config -> 'example' ->> 'files_hash'
                )
        )
        """,
    )
    _policy(
        "agent_runs_select_descendants",
        "agent_runs",
        "FOR SELECT USING (is_agent_ancestor(current_agent_run_id(), agent_run_id))",
    )
    _policy("agent_runs_select_own", "agent_runs", "FOR SELECT USING (agent_run_id = current_agent_run_id())")
    _policy("llm_requests_insert", "llm_requests", "FOR INSERT WITH CHECK (current_agent_run_id() IS NULL)")
    _policy(
        "llm_requests_select",
        "llm_requests",
        """
        FOR SELECT USING (
            current_agent_run_id() IS NULL
            OR is_agent_ancestor(current_agent_run_id(), agent_run_id)
            OR current_agent_type() = 'critic_dev_optimize' AND is_train_agent_run(agent_run_id)
            OR current_agent_type() = 'critic_dev_improve'
                AND agent_run_id IN (SELECT get_improvement_allowed_agent_run_ids())
        )
        """,
    )
    _policy("snapshots_agent_select", "snapshots", "FOR SELECT USING (current_agent_run_id() IS NOT NULL)")
    for table, scope in (
        ("file_sets", "AND files_hash = current_agent_type_config() -> 'example' ->> 'files_hash'"),
        ("file_set_members", ""),
    ):
        _policy(
            f"{table}_agent_select",
            table,
            f"""
            FOR SELECT USING (
                current_agent_type() = 'critic_dev_optimize' AND can_list_snapshot_examples(snapshot_slug)
                OR current_agent_type() = 'critic'
                    AND snapshot_slug = current_agent_type_config() -> 'example' ->> 'snapshot_slug' {scope}
                OR current_agent_type() = 'grader' AND snapshot_slug = current_grader_snapshot_slug()
                OR current_agent_type() = 'critic_dev_improve' AND is_improvement_snapshot_allowed(snapshot_slug)
            )
            """,
        )
    for table in (
        "true_positives",
        "true_positive_occurrences",
        "false_positives",
        "false_positive_occurrences",
        "fp_occurrence_relevant_files",
        "occurrence_ranges",
        "critic_scopes_expected_to_recall",
    ):
        _policy(f"{table}_agent_select", table, "FOR SELECT USING (can_access_snapshot_ground_truth(snapshot_slug))")
    # A critic writes its own critique; readers see the runs their role may inspect.
    for table in ("reported_issues", "reported_issue_occurrences"):
        own = "is_own_run_as(agent_run_id, 'critic')"
        _policy(f"{table}_agent_select", table, "FOR SELECT USING (can_read_agent_run_data(agent_run_id))")
        _policy(f"{table}_agent_insert", table, f"FOR INSERT WITH CHECK ({own})")
        _policy(f"{table}_agent_update", table, f"FOR UPDATE USING ({own})")
        _policy(f"{table}_agent_delete", table, f"FOR DELETE USING ({own})")
    for name, table in (
        ("grader_read_critiques", "reported_issues"),
        ("grader_read_critique_occs", "reported_issue_occurrences"),
    ):
        _policy(
            name,
            table,
            "FOR SELECT USING (current_agent_type() = 'grader' AND is_critique_on_grader_snapshot(agent_run_id))",
        )
    _policy(
        "grading_edges_agent_select",
        "grading_edges",
        """
        FOR SELECT USING (
            current_agent_type() = 'grader' AND is_critique_on_grader_snapshot(critique_run_id)
            OR current_agent_type() = 'critic_dev_optimize' AND is_train_agent_run(critique_run_id)
            OR current_agent_type() = 'critic_dev_improve'
                AND critique_run_id IN (SELECT get_improvement_allowed_agent_run_ids())
        )
        """,
    )
    own = "is_own_run_as(grader_run_id, 'grader')"
    _policy("grading_edges_agent_insert", "grading_edges", f"FOR INSERT WITH CHECK ({own})")
    _policy("grading_edges_agent_update", "grading_edges", f"FOR UPDATE USING ({own})")
    _policy("grading_edges_agent_delete", "grading_edges", f"FOR DELETE USING ({own})")
    # The grader's snapshot comes from a session setting.
    graded = "snapshot_slug = current_setting('props.grader_snapshot_slug', true)"
    for table, suffix in (("issue_clusters", "clusters"), ("issue_cluster_members", "cluster_members")):
        _policy(f"admin_all_{suffix}", table, "USING (true) WITH CHECK (true)")
        _policy(f"grader_read_{suffix}", table, f"FOR SELECT USING ({graded})")
        _policy(f"grader_write_{suffix}", table, f"USING ({graded}) WITH CHECK ({graded})")


def _grant() -> None:
    op.execute(f"GRANT USAGE ON SCHEMA public TO {_AGENT}, {_EVALUATOR}")
    op.execute(
        f"GRANT ALL ON FUNCTION matchable_occurrences(character varying, character varying[]) TO {_AGENT}, {_EVALUATOR}"
    )
    readable = (
        "agent_runs",
        "llm_requests",
        "llm_request_costs",
        "llm_run_costs",
        "agent_run_budget_status",
        "snapshots",
        "snapshot_files",
        "file_sets",
        "file_set_members",
        "true_positives",
        "true_positive_occurrences",
        "false_positives",
        "false_positive_occurrences",
        "fp_occurrence_relevant_files",
        "occurrence_ranges",
        "critic_scopes_expected_to_recall",
        "examples",
        "grading_pending",
        "clustering_pending",
        "grading_edge_credit_sums",
        "tp_occurrence_credits",
        "occurrence_statistics",
        "recall_by_run",
        "recall_by_definition_example",
        "recall_by_definition_split_kind",
        "recall_by_example",
        "pareto_frontier_by_example",
        "validation_recall_by_definition",
    )
    for relation in readable:
        op.execute(f"GRANT SELECT ON {relation} TO {_AGENT}, {_EVALUATOR}")
    op.execute(f"GRANT SELECT, INSERT ON agent_definitions TO {_AGENT}")
    for table in (
        "reported_issues",
        "reported_issue_occurrences",
        "grading_edges",
        "issue_clusters",
        "issue_cluster_members",
    ):
        op.execute(f"GRANT SELECT, INSERT, UPDATE, DELETE ON {table} TO {_AGENT}")
        op.execute(f"GRANT SELECT ON {table} TO {_EVALUATOR}")
    op.execute(f"GRANT SELECT ON agent_definitions, agent_role_salt TO {_EVALUATOR}")
    # One statement per grantee: PostgreSQL records them in this order.
    op.execute(f"GRANT SELECT ON model_metadata TO {_EVALUATOR}")
    op.execute(f"GRANT SELECT ON model_metadata TO {_AGENT}")
    for table in ("llm_requests", "grading_edges", "occurrence_ranges", "reported_issue_occurrences"):
        op.execute(f"GRANT USAGE ON SEQUENCE {table}_id_seq TO {_AGENT}")
    # Last, so that the tables above carry only their explicit grants.
    op.execute(f"ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT ON TABLES TO {_EVALUATOR}")
