"""Create the Plaid mirror schema as of revision 0011.

A database already at 0011 applies nothing. Alembic rejects an older one: first bring it to 0011 with the last
commit that holds revisions 0001 to 0011.
"""

import sqlalchemy as sa
from alembic import op
from sqlalchemy.dialects.postgresql import JSONB
from sqlalchemy.sql.elements import ColumnElement

revision: str = "0011_required_holding_capture"
down_revision: str | None = None
branch_labels: str | None = None
depends_on: str | None = None


def _comment_on(target: str, comment: str) -> None:
    escaped = comment.replace("'", "''")
    op.execute(f"COMMENT ON {target} IS '{escaped}'")


def _finite_values(*names: str) -> ColumnElement[bool]:
    return sa.and_(*(sa.column(name).not_in(("NaN", "Infinity", "-Infinity")) for name in names))


def upgrade() -> None:
    op.create_table(
        "links",
        sa.Column("item_id", sa.String(), nullable=False, comment="Plaid item_id for one institution login."),
        sa.Column(
            "institution_id",
            sa.String(),
            nullable=True,
            comment="Plaid institution_id reported by /item/get or Link metadata.",
        ),
        sa.Column(
            "institution_name", sa.String(), nullable=True, comment="Human-readable institution name reported by Plaid."
        ),
        sa.Column(
            "label",
            sa.String(),
            nullable=True,
            comment="Optional operator label from the Link UI, e.g. Chase personal.",
        ),
        sa.Column(
            "products_requested",
            JSONB(),
            nullable=False,
            comment="Plaid product strings requested by the Link UI profile.",
        ),
        sa.Column(
            "products_authorized",
            JSONB(),
            nullable=False,
            comment="Plaid products currently authorized on the Item per /item/get.",
        ),
        sa.Column(
            "products_billed",
            JSONB(),
            nullable=False,
            comment="Plaid products currently billed on the Item per /item/get.",
        ),
        sa.Column(
            "status",
            sa.String(),
            nullable=False,
            comment="active, login_required, pending_expiration, or revoked. Revoked links are not synced.",
        ),
        sa.Column(
            "access_token_secret",
            sa.String(),
            nullable=False,
            comment="Kubernetes Secret name in this namespace containing key access_token.",
        ),
        sa.Column(
            "transactions_cursor",
            sa.String(),
            nullable=True,
            comment="Persisted cursor for the Item's /transactions/sync delta stream.",
        ),
        sa.Column("created_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column(
            "last_synced_at",
            sa.DateTime(timezone=True),
            nullable=True,
            comment="Most recent successful state sync timestamp for this Item.",
        ),
        sa.Column(
            "transaction_days_requested",
            sa.Integer(),
            nullable=True,
            comment="Transactions days_requested value used when Transactions was initialized through Plaid Link.",
        ),
        sa.Column(
            "accounts_observed_at",
            sa.DateTime(timezone=True),
            nullable=True,
            comment="Last successful complete /accounts/get listing for this Item.",
        ),
        sa.PrimaryKeyConstraint("item_id"),
        comment="Plaid Items linked through the web UI. Access tokens live in Kubernetes Secrets, not this table.",
    )
    op.create_table(
        "plaid_api_events",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("sync_run_id", sa.Uuid(), nullable=True),
        sa.Column(
            "endpoint",
            sa.String(),
            nullable=False,
            comment="Plaid endpoint name such as transactions/get or investments/holdings/get.",
        ),
        sa.Column("item_id", sa.String(), nullable=True),
        sa.Column("account_id", sa.String(), nullable=True),
        sa.Column(
            "request_id",
            sa.String(),
            nullable=True,
            comment="Plaid request_id when available, useful for Plaid support/debugging.",
        ),
        sa.Column("status", sa.String(), nullable=False, comment="ok or error."),
        sa.Column(
            "duration_ms", sa.Integer(), nullable=True, comment="Wall-clock duration of the Plaid call in milliseconds."
        ),
        sa.Column("error_type", sa.String(), nullable=True),
        sa.Column("error_code", sa.String(), nullable=True),
        sa.Column(
            "request_json",
            JSONB(),
            nullable=False,
            comment="Redacted request JSON. access_token, public_token, client_id, and secret are removed.",
        ),
        sa.Column(
            "response_json", JSONB(), nullable=True, comment="Redacted response JSON when the Plaid call succeeded."
        ),
        sa.Column("created_at", sa.DateTime(timezone=True), nullable=False),
        sa.PrimaryKeyConstraint("id"),
        comment="Append-only redacted Plaid API request/response log for debugging and audit.",
    )
    op.create_table(
        "plaid_webhook_deliveries",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("received_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("raw_body", sa.Text(), nullable=False),
        sa.Column("webhook_type", sa.String(), nullable=True),
        sa.Column("webhook_code", sa.String(), nullable=True),
        sa.Column("item_id", sa.String(), nullable=True),
        sa.Column("disposition", sa.String(), nullable=False),
        sa.PrimaryKeyConstraint("id"),
        comment="Audit of authenticated Plaid webhook deliveries, including the complete request body.",
    )
    op.create_index("idx_plaid_webhook_deliveries_received_at", "plaid_webhook_deliveries", ["received_at"])
    op.create_table(
        "securities",
        sa.Column(
            "security_id",
            sa.String(),
            nullable=False,
            comment="Plaid security_id. Referenced by holdings and investment transactions when available.",
        ),
        sa.Column("name", sa.String(), nullable=True),
        sa.Column(
            "ticker_symbol", sa.String(), nullable=True, comment="Ticker symbol reported by Plaid, if one exists."
        ),
        sa.Column("type", sa.String(), nullable=True),
        sa.Column("iso_currency_code", sa.String(), nullable=True),
        sa.Column(
            "raw_json",
            JSONB(),
            nullable=False,
            comment="Full Plaid security object for fields not promoted to columns.",
        ),
        sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False),
        sa.PrimaryKeyConstraint("security_id"),
        comment="Plaid Security objects from /investments/holdings/get.",
    )
    op.create_table(
        "sync_runs",
        sa.Column("run_id", sa.Uuid(), nullable=False),
        sa.Column(
            "trigger",
            sa.String(),
            nullable=False,
            comment="cron, link, manual, or future trigger name that started the sync.",
        ),
        sa.Column(
            "mode", sa.String(), nullable=False, comment="Sync algorithm name; current mode is v1_cursor_transactions."
        ),
        sa.Column("item_id", sa.String(), nullable=True),
        sa.Column(
            "configured_windows",
            JSONB(),
            nullable=False,
            comment="JSON object recording cursor-based Transactions sync and the investment transaction day window.",
        ),
        sa.Column("status", sa.String(), nullable=False, comment="running, succeeded, or failed."),
        sa.Column("started_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("finished_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column(
            "error_summary",
            sa.Text(),
            nullable=True,
            comment="Short exception summary for failed runs; details live in plaid_api_events and pod logs.",
        ),
        sa.PrimaryKeyConstraint("run_id"),
        comment="Append-only sync run ledger correlating per-Item syncs with Plaid API audit events.",
    )
    op.create_table(
        "accounts",
        sa.Column(
            "account_id",
            sa.String(),
            nullable=False,
            comment="Plaid account_id. Join key for transactions, balances, holdings, and liabilities.",
        ),
        sa.Column("item_id", sa.String(), nullable=False, comment="Plaid Item that owns this account."),
        sa.Column("name", sa.String(), nullable=False, comment="Plaid account name, usually display-safe."),
        sa.Column("official_name", sa.String(), nullable=True, comment="Plaid official account name when available."),
        sa.Column("mask", sa.String(), nullable=True, comment="Plaid account mask, usually last two to four digits."),
        sa.Column(
            "type",
            sa.String(),
            nullable=False,
            comment="Plaid account type such as depository, credit, loan, or investment.",
        ),
        sa.Column(
            "subtype",
            sa.String(),
            nullable=True,
            comment="Plaid account subtype such as checking, credit card, ira, or brokerage.",
        ),
        sa.Column(
            "iso_currency_code",
            sa.String(),
            nullable=True,
            comment="ISO currency code from the account balance payload when available.",
        ),
        sa.Column(
            "raw_json",
            JSONB(),
            nullable=False,
            comment="Full redacted Plaid account object for fields not promoted to columns.",
        ),
        sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column(
            "detached_at",
            sa.DateTime(timezone=True),
            nullable=True,
            comment="First successful complete /accounts/get listing for this Item that omitted this account.",
        ),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("account_id"),
        sa.UniqueConstraint("account_id", "item_id", name="uq_accounts_account_item"),
        comment="Plaid Account objects from /accounts/get, stored close to Plaid field names.",
    )
    op.create_index("idx_accounts_item_id", "accounts", ["item_id"])
    op.create_table(
        "holding_captures",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("captured_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("api_event_id", sa.Integer(), nullable=False),
        sa.ForeignKeyConstraint(["api_event_id"], ["plaid_api_events.id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("api_event_id", name="uq_holding_captures_api_event"),
        sa.UniqueConstraint("id", "item_id", name="uq_holding_captures_id_item"),
        comment="Applied complete holdings observations, including responses with no positions.",
    )
    op.create_index("idx_holding_captures_item_latest", "holding_captures", ["item_id", "captured_at", "id"])
    op.create_table(
        "item_sync_queue",
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("generation", sa.Integer(), nullable=False),
        sa.Column("requested_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("claimed_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column("attempts", sa.Integer(), nullable=False),
        sa.Column("retry_after", sa.DateTime(timezone=True), nullable=True),
        sa.Column("full_sync", sa.Boolean(), nullable=False),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("item_id"),
        comment="Coalesced durable per-Item webhook work; full_sync selects the full product refresh path.",
    )
    op.create_index("idx_item_sync_queue_requested", "item_sync_queue", ["requested_at"])
    op.create_table(
        "balance_snapshots",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("account_id", sa.String(), nullable=False),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("captured_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column(
            "available",
            sa.Numeric(),
            nullable=True,
            comment="Plaid cached available balance; may be null by account type or institution.",
        ),
        sa.Column("current", sa.Numeric(), nullable=True, comment="Plaid cached current balance at captured_at."),
        sa.Column("limit", sa.Numeric(), nullable=True, comment="Plaid cached credit/overdraft limit when available."),
        sa.Column("iso_currency_code", sa.String(), nullable=True),
        sa.CheckConstraint(_finite_values("available", "current", "limit"), name="ck_balance_snapshots_finite_values"),
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"],
            ["accounts.account_id", "accounts.item_id"],
            name="fk_balance_snapshots_account_item",
        ),
        sa.ForeignKeyConstraint(["account_id"], ["accounts.account_id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("id"),
        comment="Timestamped cached balance snapshots copied from Plaid account payloads.",
    )
    op.create_index(
        "idx_balance_snapshots_account_latest",
        "balance_snapshots",
        ["account_id", sa.literal_column("captured_at DESC"), sa.literal_column("id DESC")],
    )
    op.create_table(
        "holding_capture_accounts",
        sa.Column("capture_id", sa.Integer(), nullable=False),
        sa.Column("account_id", sa.String(), nullable=False),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("current", sa.Numeric(), nullable=True),
        sa.Column("iso_currency_code", sa.String(), nullable=True),
        sa.CheckConstraint(_finite_values("current"), name="ck_holding_capture_accounts_finite_values"),
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"],
            ["accounts.account_id", "accounts.item_id"],
            name="fk_holding_capture_accounts_account_item",
        ),
        sa.ForeignKeyConstraint(
            ["capture_id", "item_id"],
            ["holding_captures.id", "holding_captures.item_id"],
            name="fk_holding_capture_accounts_capture_item",
        ),
        sa.PrimaryKeyConstraint("capture_id", "account_id"),
        comment="Accounts explicitly covered by each holdings response, with balances from that same response.",
    )
    op.create_table(
        "investment_transactions",
        sa.Column("investment_transaction_id", sa.String(), nullable=False),
        sa.Column("account_id", sa.String(), nullable=False),
        sa.Column("security_id", sa.String(), nullable=True),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("date", sa.Date(), nullable=False),
        sa.Column("amount", sa.Numeric(), nullable=True, comment="Plaid investment transaction amount."),
        sa.Column(
            "quantity",
            sa.Numeric(),
            nullable=True,
            comment="Security quantity for buy/sell/dividend/etc. when Plaid provides one.",
        ),
        sa.Column("price", sa.Numeric(), nullable=True, comment="Per-unit price when Plaid provides one."),
        sa.Column(
            "fees",
            sa.Numeric(),
            nullable=True,
            comment="Fees associated with the investment transaction when available.",
        ),
        sa.Column("type", sa.String(), nullable=True, comment="Plaid investment transaction type."),
        sa.Column("subtype", sa.String(), nullable=True, comment="Plaid investment transaction subtype."),
        sa.Column("iso_currency_code", sa.String(), nullable=True),
        sa.Column(
            "removed",
            sa.Boolean(),
            server_default=sa.text("false"),
            nullable=False,
            comment="Reserved for reconciliation within the refreshed investment transaction window.",
        ),
        sa.Column("removed_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column("raw_json", JSONB(), nullable=False),
        sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False),
        sa.CheckConstraint(
            _finite_values("amount", "quantity", "price", "fees"), name="ck_investment_transactions_finite_values"
        ),
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"],
            ["accounts.account_id", "accounts.item_id"],
            name="fk_investment_transactions_account_item",
        ),
        sa.ForeignKeyConstraint(["account_id"], ["accounts.account_id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("investment_transaction_id"),
        comment="Plaid InvestmentTransaction objects from /investments/transactions/get.",
    )
    op.create_index(
        "idx_investment_transactions_account_date",
        "investment_transactions",
        ["account_id", "date", "investment_transaction_id"],
        postgresql_where=sa.text("removed = false"),
    )
    op.create_index("idx_investment_transactions_item_date", "investment_transactions", ["item_id", "date"])
    op.create_table(
        "liability_credit_snapshots",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("account_id", sa.String(), nullable=False),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("captured_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("raw_json", JSONB(), nullable=False),
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"],
            ["accounts.account_id", "accounts.item_id"],
            name="fk_liability_credit_snapshots_account_item",
        ),
        sa.ForeignKeyConstraint(["account_id"], ["accounts.account_id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("id"),
        comment="Timestamped Plaid credit liability payloads from /liabilities/get.",
    )
    op.create_table(
        "liability_mortgage_snapshots",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("account_id", sa.String(), nullable=False),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("captured_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("raw_json", JSONB(), nullable=False),
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"],
            ["accounts.account_id", "accounts.item_id"],
            name="fk_liability_mortgage_snapshots_account_item",
        ),
        sa.ForeignKeyConstraint(["account_id"], ["accounts.account_id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("id"),
        comment="Timestamped Plaid mortgage liability payloads from /liabilities/get.",
    )
    op.create_table(
        "liability_student_snapshots",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("account_id", sa.String(), nullable=False),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("captured_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("raw_json", JSONB(), nullable=False),
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"],
            ["accounts.account_id", "accounts.item_id"],
            name="fk_liability_student_snapshots_account_item",
        ),
        sa.ForeignKeyConstraint(["account_id"], ["accounts.account_id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("id"),
        comment="Timestamped Plaid student liability payloads from /liabilities/get.",
    )
    op.create_table(
        "transactions",
        sa.Column("transaction_id", sa.String(), nullable=False),
        sa.Column("account_id", sa.String(), nullable=False),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("date", sa.Date(), nullable=False),
        sa.Column(
            "amount",
            sa.Numeric(),
            nullable=False,
            comment="Plaid amount semantics: positive is money out, negative is money in.",
        ),
        sa.Column("iso_currency_code", sa.String(), nullable=True),
        sa.Column("name", sa.String(), nullable=False),
        sa.Column("merchant_name", sa.String(), nullable=True),
        sa.Column(
            "pending",
            sa.Boolean(),
            nullable=False,
            comment="True for pending authorizations that may disappear or later be replaced by posted transactions.",
        ),
        sa.Column(
            "pending_transaction_id",
            sa.String(),
            nullable=True,
            comment="Posted transaction reference to the pending transaction it replaced, when Plaid provides one.",
        ),
        sa.Column("pfc_primary", sa.String(), nullable=True, comment="Plaid personal_finance_category.primary."),
        sa.Column("pfc_detailed", sa.String(), nullable=True, comment="Plaid personal_finance_category.detailed."),
        sa.Column(
            "removed",
            sa.Boolean(),
            server_default=sa.text("false"),
            nullable=False,
            comment="True when Plaid included this transaction in a /transactions/sync removed delta; retain as a tombstone.",
        ),
        sa.Column("removed_at", sa.DateTime(timezone=True), nullable=True),
        sa.Column(
            "raw_json",
            JSONB(),
            nullable=False,
            comment="Full redacted Plaid transaction object for fields not promoted to columns.",
        ),
        sa.Column("updated_at", sa.DateTime(timezone=True), nullable=False),
        sa.CheckConstraint(_finite_values("amount"), name="ck_transactions_finite_values"),
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"], ["accounts.account_id", "accounts.item_id"], name="fk_transactions_account_item"
        ),
        sa.ForeignKeyConstraint(["account_id"], ["accounts.account_id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.PrimaryKeyConstraint("transaction_id"),
        comment="Plaid Transaction objects maintained from cursor-based /transactions/sync deltas.",
    )
    op.create_index("idx_transactions_account_date", "transactions", ["account_id", "date"])
    op.create_index(
        "idx_transactions_active_item_date",
        "transactions",
        ["item_id", "date"],
        postgresql_where=sa.text("removed = false"),
    )
    op.create_index(
        "idx_transactions_budget_account_date_id",
        "transactions",
        ["account_id", "date", "transaction_id"],
        postgresql_where=sa.text("removed = false AND pending = false"),
    )
    op.create_index("idx_transactions_item_date", "transactions", ["item_id", "date"])
    op.create_table(
        "holding_snapshots",
        sa.Column("id", sa.Integer(), autoincrement=True, nullable=False),
        sa.Column("account_id", sa.String(), nullable=False),
        sa.Column("security_id", sa.String(), nullable=False),
        sa.Column("item_id", sa.String(), nullable=False),
        sa.Column("captured_at", sa.DateTime(timezone=True), nullable=False),
        sa.Column("quantity", sa.Numeric(), nullable=True, comment="Plaid holding quantity at captured_at."),
        sa.Column(
            "cost_basis", sa.Numeric(), nullable=True, comment="Plaid cost basis for the holding when available."
        ),
        sa.Column(
            "institution_price", sa.Numeric(), nullable=True, comment="Institution-reported price at captured_at."
        ),
        sa.Column(
            "institution_value",
            sa.Numeric(),
            nullable=True,
            comment="Institution-reported holding value at captured_at.",
        ),
        sa.Column("iso_currency_code", sa.String(), nullable=True),
        sa.Column("raw_json", JSONB(), nullable=False),
        sa.Column("capture_id", sa.Integer(), nullable=False),
        sa.CheckConstraint(
            _finite_values("quantity", "cost_basis", "institution_price", "institution_value"),
            name="ck_holding_snapshots_finite_values",
        ),
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"],
            ["accounts.account_id", "accounts.item_id"],
            name="fk_holding_snapshots_account_item",
        ),
        sa.ForeignKeyConstraint(["account_id"], ["accounts.account_id"]),
        sa.ForeignKeyConstraint(
            ["capture_id", "account_id"],
            ["holding_capture_accounts.capture_id", "holding_capture_accounts.account_id"],
            name="fk_holding_snapshots_capture_account",
        ),
        sa.ForeignKeyConstraint(
            ["capture_id", "item_id"],
            ["holding_captures.id", "holding_captures.item_id"],
            name="fk_holding_snapshots_capture_item",
        ),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.ForeignKeyConstraint(["security_id"], ["securities.security_id"]),
        sa.PrimaryKeyConstraint("id"),
        sa.UniqueConstraint("capture_id", "account_id", "security_id", name="uq_holding_snapshots_capture_position"),
        comment="Positions belonging to complete holdings captures.",
    )
    op.create_index(
        "idx_holding_snapshots_account_security_latest",
        "holding_snapshots",
        ["account_id", "security_id", sa.literal_column("captured_at DESC"), sa.literal_column("id DESC")],
    )
    op.execute(
        """
        CREATE VIEW current_transactions AS
        SELECT * FROM transactions WHERE removed = false
        """
    )
    op.execute(
        """
        CREATE VIEW account_product_status AS
        SELECT
          a.account_id,
          a.item_id,
          a.name,
          a.type,
          a.subtype,
          EXISTS (SELECT 1 FROM transactions t WHERE t.account_id = a.account_id AND t.removed = false) AS has_transactions,
          EXISTS (SELECT 1 FROM holding_snapshots h WHERE h.account_id = a.account_id) AS has_holdings,
          EXISTS (SELECT 1 FROM investment_transactions it WHERE it.account_id = a.account_id AND it.removed = false) AS has_investment_transactions,
          EXISTS (SELECT 1 FROM liability_credit_snapshots lc WHERE lc.account_id = a.account_id) AS has_credit_liability,
          EXISTS (SELECT 1 FROM liability_mortgage_snapshots lm WHERE lm.account_id = a.account_id) AS has_mortgage_liability,
          EXISTS (SELECT 1 FROM liability_student_snapshots ls WHERE ls.account_id = a.account_id) AS has_student_liability
        FROM accounts a
        """
    )

    _comment_on("VIEW current_transactions", "Convenience view excluding Plaid transactions marked removed.")
    _comment_on(
        "VIEW account_product_status", "Agent-friendly account capability view derived from Plaid-shaped base tables."
    )
    _comment_on(
        "COLUMN account_product_status.has_transactions", "True when this account has current non-removed transactions."
    )
    _comment_on(
        "COLUMN account_product_status.has_holdings", "True when this account has at least one holding snapshot."
    )
    _comment_on(
        "COLUMN account_product_status.has_investment_transactions",
        "True when this account has current non-removed investment transactions.",
    )
    _comment_on(
        "COLUMN account_product_status.has_credit_liability", "True when this account has credit liability snapshots."
    )
    _comment_on(
        "COLUMN account_product_status.has_mortgage_liability",
        "True when this account has mortgage liability snapshots.",
    )
    _comment_on(
        "COLUMN account_product_status.has_student_liability",
        "True when this account has student loan liability snapshots.",
    )
    # `cluster/k8s/agents/plaid-mcp/readonly-role.sql` grants the other tables.
    op.execute(
        """
        DO $$
        BEGIN
            IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'plaid_ro') THEN
                EXECUTE 'GRANT SELECT ON TABLE public.plaid_webhook_deliveries TO plaid_ro';
            END IF;
        END;
        $$;
        """
    )


def downgrade() -> None:
    raise NotImplementedError("0011_required_holding_capture is the baseline; there is no earlier revision")
