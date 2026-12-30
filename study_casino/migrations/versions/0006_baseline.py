"""Create the Study Casino schema as of revision 0006.

A database already at 0006 applies nothing. Alembic rejects an older one: first bring it to 0006 with the last
commit that holds revisions 0001 to 0006.
"""

import sqlalchemy as sa
from alembic import op

revision: str = "0006"
down_revision: str | None = None
branch_labels: str | None = None
depends_on: str | None = None


def upgrade() -> None:
    op.create_table(
        "balance",
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("credits", sa.Integer(), nullable=False),
        sa.Column("tokens", sa.Integer(), nullable=False),
        sa.CheckConstraint("credits >= 0", name="balance_credits_nonneg"),
        sa.CheckConstraint("tokens >= 0", name="balance_tokens_nonneg"),
        sa.PrimaryKeyConstraint("user_id"),
    )
    op.create_table(
        "blackjack_hands",
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("id", sa.String(length=64), nullable=False),
        sa.Column("created_at_ms", sa.BigInteger(), nullable=False),
        sa.Column("updated_at_ms", sa.BigInteger(), nullable=False),
        sa.Column("status", sa.String(length=32), nullable=False),
        sa.Column("wager_credits", sa.Integer(), nullable=False),
        sa.Column("current_wager_credits", sa.Integer(), nullable=False),
        sa.Column("credits_before", sa.Integer(), nullable=False),
        sa.Column("tokens_before", sa.Integer(), nullable=False),
        sa.Column("shoe_json", sa.Text(), nullable=False),
        sa.Column("player_json", sa.Text(), nullable=False),
        sa.Column("dealer_json", sa.Text(), nullable=False),
        sa.Column("result_json", sa.Text(), nullable=True),
        sa.PrimaryKeyConstraint("user_id", "id"),
    )
    op.create_index("idx_blackjack_hands_user_status", "blackjack_hands", ["user_id", "status"])
    op.create_table(
        "changelog_acks",
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("last_acked_id", sa.Integer(), server_default=sa.text("0"), nullable=False),
        sa.PrimaryKeyConstraint("user_id"),
    )
    op.create_table(
        "credit_state",
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("streak_days", sa.Integer(), server_default=sa.text("0"), nullable=False),
        sa.Column("last_qualifying_date", sa.String(length=10), nullable=True),
        sa.Column("rest_days_used", sa.Integer(), server_default=sa.text("0"), nullable=False),
        sa.Column("last_first_bonus_date", sa.String(length=10), nullable=True),
        sa.PrimaryKeyConstraint("user_id"),
    )
    op.create_table(
        "game_events",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("client_event_id", sa.String(length=128), nullable=False),
        sa.Column("server_at_ms", sa.BigInteger(), nullable=False),
        sa.Column("occurred_at_ms", sa.BigInteger(), nullable=False),
        sa.Column("game", sa.String(length=32), nullable=False),
        sa.Column("event_type", sa.String(length=32), nullable=False),
        sa.Column("source", sa.String(length=32), nullable=False),
        sa.Column("wager_credits", sa.Integer(), nullable=False),
        sa.Column("payout_tokens", sa.Integer(), nullable=False),
        sa.Column("credits_before", sa.Integer(), nullable=False),
        sa.Column("credits_after", sa.Integer(), nullable=False),
        sa.Column("tokens_before", sa.Integer(), nullable=False),
        sa.Column("tokens_after", sa.Integer(), nullable=False),
        sa.Column("server_credits", sa.Integer(), nullable=False),
        sa.Column("server_tokens", sa.Integer(), nullable=False),
        sa.Column("outcome_json", sa.Text(), nullable=False),
        sa.Column("rules_version", sa.String(length=32), nullable=True),
        sa.Column("rng_version", sa.String(length=32), nullable=True),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("user_id", "client_event_id", name="game_events_user_client_event_id_unique"),
    )
    op.create_index("idx_game_events_user_id", "game_events", ["user_id", "id"])
    op.create_table(
        "ledger_events",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("client_action_id", sa.String(length=128), nullable=False),
        sa.Column("server_at_ms", sa.BigInteger(), nullable=False),
        sa.Column("action_type", sa.String(length=64), nullable=False),
        sa.Column("source", sa.String(length=32), nullable=False),
        sa.Column("rules_version", sa.String(length=32), nullable=False),
        sa.Column("rng_version", sa.String(length=32), nullable=True),
        sa.Column("credits_before", sa.Integer(), nullable=False),
        sa.Column("credits_after", sa.Integer(), nullable=False),
        sa.Column("tokens_before", sa.Integer(), nullable=False),
        sa.Column("tokens_after", sa.Integer(), nullable=False),
        sa.Column("details_json", sa.Text(), nullable=False),
        sa.Column("result_json", sa.Text(), nullable=False),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("user_id", "client_action_id", name="ledger_events_user_client_action_id_unique"),
    )
    op.create_index("idx_ledger_events_user_id", "ledger_events", ["user_id", "id"])
    op.create_table(
        "prize_log",
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("id", sa.String(length=128), nullable=False),
        sa.Column("name", sa.String(length=120), nullable=False),
        sa.Column("cost", sa.Integer(), nullable=False),
        sa.Column("at_ms", sa.BigInteger(), nullable=False),
        sa.CheckConstraint("cost >= 0", name="prize_log_cost_nonneg"),
        sa.PrimaryKeyConstraint("user_id", "id"),
    )
    op.create_index("idx_prize_log_user_at_ms", "prize_log", ["user_id", "at_ms"])
    op.create_table(
        "prizes",
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("id", sa.String(length=128), nullable=False),
        sa.Column("name", sa.String(length=120), nullable=False),
        sa.Column("cost", sa.Integer(), nullable=False),
        sa.CheckConstraint("cost > 0", name="prizes_cost_positive"),
        sa.CheckConstraint("length(name) > 0", name="prizes_name_nonempty"),
        sa.PrimaryKeyConstraint("user_id", "id"),
    )
    op.create_table(
        "sessions",
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("id", sa.String(length=128), nullable=False),
        sa.Column("subject", sa.String(length=120), nullable=False),
        sa.Column("seconds", sa.Integer(), nullable=False),
        sa.Column("ended_at_ms", sa.BigInteger(), nullable=False),
        sa.CheckConstraint("length(subject) > 0", name="sessions_subject_nonempty"),
        sa.CheckConstraint("seconds >= 0", name="sessions_seconds_nonneg"),
        sa.PrimaryKeyConstraint("user_id", "id"),
    )
    op.create_index("idx_sessions_user_ended_at", "sessions", ["user_id", "ended_at_ms"])
    op.create_table(
        "state_snapshots",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("server_at_ms", sa.BigInteger(), nullable=False),
        sa.Column("reason", sa.String(length=64), nullable=False),
        sa.Column("decoded_json", sa.Text(), nullable=False),
        sa.Column("note", sa.Text(), nullable=True),
        sa.PrimaryKeyConstraint("id"),
    )
    op.create_index("idx_state_snapshots_user_id", "state_snapshots", ["user_id", "id"])
    op.create_table(
        "rng_action_audits",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("client_action_id", sa.String(length=128), nullable=False),
        sa.Column("ledger_event_id", sa.Integer(), nullable=False),
        sa.Column("game_event_id", sa.Integer(), nullable=True),
        sa.Column("server_at_ms", sa.BigInteger(), nullable=False),
        sa.Column("rng_version", sa.String(length=32), nullable=False),
        sa.Column("rng_key_id", sa.String(length=64), nullable=False),
        sa.Column("seed_material_json", sa.Text(), nullable=False),
        sa.Column("seed_digest_hex", sa.String(length=64), nullable=False),
        sa.ForeignKeyConstraint(["game_event_id"], ["game_events.id"]),
        sa.ForeignKeyConstraint(["ledger_event_id"], ["ledger_events.id"]),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("user_id", "client_action_id", name="rng_action_audits_user_client_action_id_unique"),
    )
    op.create_index("idx_rng_action_audits_ledger_event_id", "rng_action_audits", ["ledger_event_id"])
    op.create_index("idx_rng_action_audits_user_id", "rng_action_audits", ["user_id", "id"])
    op.create_table(
        "rng_call_audits",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("action_audit_id", sa.Integer(), nullable=False),
        sa.Column("user_id", sa.String(length=64), nullable=False),
        sa.Column("client_action_id", sa.String(length=128), nullable=False),
        sa.Column("call_index", sa.Integer(), nullable=False),
        sa.Column("purpose", sa.String(length=128), nullable=False),
        sa.Column("method", sa.String(length=32), nullable=False),
        sa.Column("parameters_json", sa.Text(), nullable=False),
        sa.Column("result_json", sa.Text(), nullable=False),
        sa.ForeignKeyConstraint(["action_audit_id"], ["rng_action_audits.id"]),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("action_audit_id", "call_index", name="rng_call_audits_action_call_unique"),
    )
    op.create_index("idx_rng_call_audits_action_id", "rng_call_audits", ["action_audit_id", "call_index"])
    op.create_index("idx_rng_call_audits_user_action", "rng_call_audits", ["user_id", "client_action_id", "call_index"])


def downgrade() -> None:
    raise NotImplementedError("0006 is the baseline; there is no earlier revision")
