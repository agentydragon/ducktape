"""Drop the progress markers of the finished Codex title backfill."""

from alembic import op

revision = "0008_drop_codex_title_backfill"
down_revision = "0007_drop_unchanged_codex_titles"
branch_labels = None
depends_on = None


def upgrade() -> None:
    op.drop_table("codex_title_backfill")


def downgrade() -> None:
    raise NotImplementedError("the backfill has finished; nothing reads its markers")
