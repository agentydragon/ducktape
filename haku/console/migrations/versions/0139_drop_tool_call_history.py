"""Drop the retired tool-call and Kubernetes grant history.

Deletes every row in these tables. Nothing else references them: the drops omit CASCADE, so an
unexpected dependent object fails the migration.
"""

from alembic import op

revision: str = "0139"
down_revision: str | None = "0138"
branch_labels: str | None = None
depends_on: str | None = None


def upgrade() -> None:
    op.drop_table("kubernetes_grants")
    op.drop_table("mcp_tool_call_principals")
    op.drop_table("mcp_tool_calls")
    for function in (
        "haku_0113_kubernetes_grant_source_invariants()",
        "haku_0119_kubernetes_grant_source_invariants()",
        "haku_0009_check_principal_from_call()",
        "haku_0009_check_principal_from_principal()",
        "haku_0009_tool_call_principal_immutable()",
        "haku_0009_assert_tool_call_principal(text)",
    ):
        op.execute(f"DROP FUNCTION public.{function}")
    op.execute("DROP TYPE public.tool_call_status")


def downgrade() -> None:
    raise RuntimeError("0139 deletes data and cannot be reversed; restore a backup taken before it")
