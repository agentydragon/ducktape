"""Drop the per-Agent auto-approval policy that access profiles replaced."""

from alembic import op

revision: str = "0140"
down_revision: str | None = "0139"
branch_labels: str | None = None
depends_on: str | None = None


def upgrade() -> None:
    op.drop_column("agents", "auto_approval_policy")
    op.drop_column("enrollment_interactions", "auto_approval_policy")


def downgrade() -> None:
    raise RuntimeError("0140 deletes data and cannot be reversed; restore a backup taken before it")
