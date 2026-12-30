"""Create the Plaid mirror schema as of revision 0011.

A database already at 0011 applies nothing. Alembic rejects an older one: first bring it to 0011 with the last
commit that holds revisions 0001 to 0011.
"""

import sqlalchemy as sa
from alembic import op
from sqlalchemy.dialects.postgresql import JSONB

revision: str = "0011_required_holding_capture"
down_revision: str | None = None
branch_labels: str | None = None
depends_on: str | None = None


def _id() -> sa.Column[int]:
    return sa.Column("id", sa.Integer, primary_key=True)


def _str(name: str, comment: str | None = None, *, nullable: bool = True) -> sa.Column[str]:
    return sa.Column(name, sa.String, nullable=nullable, comment=comment)


def _numeric(name: str, comment: str | None = None, *, nullable: bool = True) -> sa.Column[sa.Numeric]:
    return sa.Column(name, sa.Numeric, nullable=nullable, comment=comment)


def _timestamptz(name: str, comment: str | None = None, *, nullable: bool = False) -> sa.Column[sa.DateTime]:
    return sa.Column(name, sa.DateTime(timezone=True), nullable=nullable, comment=comment)


def _jsonb(name: str, comment: str | None = None, *, nullable: bool = False) -> sa.Column[JSONB]:
    return sa.Column(name, JSONB, nullable=nullable, comment=comment)


def _finite_values(table: str, *names: str) -> sa.CheckConstraint:
    """`numeric` admits NaN and the infinities; no Plaid amount may."""
    return sa.CheckConstraint(
        sa.and_(*(sa.column(name).not_in(("NaN", "Infinity", "-Infinity")) for name in names)),
        name=f"ck_{table}_finite_values",
    )


def _account_keys(table: str) -> list[sa.ForeignKeyConstraint]:
    """Keys of a row about one account: the composite one keeps `item_id` the account's own Item."""
    return [
        sa.ForeignKeyConstraint(
            ["account_id", "item_id"], ["accounts.account_id", "accounts.item_id"], name=f"fk_{table}_account_item"
        ),
        sa.ForeignKeyConstraint(["account_id"], ["accounts.account_id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
    ]


def _create_links_and_sync() -> None:
    op.create_table(
        "links",
        sa.Column("item_id", sa.String, primary_key=True, comment="Plaid item_id for one institution login."),
        _str("institution_id", "Plaid institution_id reported by /item/get or Link metadata."),
        _str("institution_name", "Human-readable institution name reported by Plaid."),
        _str("label", "Optional operator label from the Link UI, e.g. Chase personal."),
        _jsonb("products_requested", "Plaid product strings requested by the Link UI profile."),
        _jsonb("products_authorized", "Plaid products currently authorized on the Item per /item/get."),
        _jsonb("products_billed", "Plaid products currently billed on the Item per /item/get."),
        _str(
            "status",
            "active, login_required, pending_expiration, or revoked. Revoked links are not synced.",
            nullable=False,
        ),
        _str(
            "access_token_secret",
            "Kubernetes Secret name in this namespace containing key access_token.",
            nullable=False,
        ),
        _str("transactions_cursor", "Persisted cursor for the Item's /transactions/sync delta stream."),
        _timestamptz("created_at"),
        _timestamptz("updated_at"),
        _timestamptz("last_synced_at", "Most recent successful state sync timestamp for this Item.", nullable=True),
        sa.Column(
            "transaction_days_requested",
            sa.Integer,
            comment="Transactions days_requested value used when Transactions was initialized through Plaid Link.",
        ),
        _timestamptz(
            "accounts_observed_at", "Last successful complete /accounts/get listing for this Item.", nullable=True
        ),
        comment="Plaid Items linked through the web UI. Access tokens live in Kubernetes Secrets, not this table.",
    )
    op.create_table(
        "sync_runs",
        sa.Column("run_id", sa.Uuid, primary_key=True),
        _str("trigger", "cron, link, manual, or future trigger name that started the sync.", nullable=False),
        _str("mode", "Sync algorithm name; current mode is v1_cursor_transactions.", nullable=False),
        _str("item_id"),
        _jsonb(
            "configured_windows",
            "JSON object recording cursor-based Transactions sync and the investment transaction day window.",
        ),
        _str("status", "running, succeeded, or failed.", nullable=False),
        _timestamptz("started_at"),
        _timestamptz("finished_at", nullable=True),
        sa.Column(
            "error_summary",
            sa.Text,
            comment="Short exception summary for failed runs; details live in plaid_api_events and pod logs.",
        ),
        comment="Append-only sync run ledger correlating per-Item syncs with Plaid API audit events.",
    )
    op.create_table(
        "item_sync_queue",
        sa.Column("item_id", sa.String, primary_key=True),
        sa.Column("generation", sa.Integer, nullable=False),
        _timestamptz("requested_at"),
        _timestamptz("claimed_at", nullable=True),
        sa.Column("attempts", sa.Integer, nullable=False),
        _timestamptz("retry_after", nullable=True),
        sa.Column("full_sync", sa.Boolean, nullable=False),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        comment="Coalesced durable per-Item webhook work; full_sync selects the full product refresh path.",
    )
    op.create_index("idx_item_sync_queue_requested", "item_sync_queue", ["requested_at"])
    op.create_table(
        "plaid_api_events",
        _id(),
        sa.Column("sync_run_id", sa.Uuid),
        _str("endpoint", "Plaid endpoint name such as transactions/get or investments/holdings/get.", nullable=False),
        _str("item_id"),
        _str("account_id"),
        _str("request_id", "Plaid request_id when available, useful for Plaid support/debugging."),
        _str("status", "ok or error.", nullable=False),
        sa.Column("duration_ms", sa.Integer, comment="Wall-clock duration of the Plaid call in milliseconds."),
        _str("error_type"),
        _str("error_code"),
        _jsonb("request_json", "Redacted request JSON. access_token, public_token, client_id, and secret are removed."),
        _jsonb("response_json", "Redacted response JSON when the Plaid call succeeded.", nullable=True),
        _timestamptz("created_at"),
        comment="Append-only redacted Plaid API request/response log for debugging and audit.",
    )
    op.create_table(
        "plaid_webhook_deliveries",
        _id(),
        _timestamptz("received_at"),
        sa.Column("raw_body", sa.Text, nullable=False),
        _str("webhook_type"),
        _str("webhook_code"),
        _str("item_id"),
        _str("disposition", nullable=False),
        comment="Audit of authenticated Plaid webhook deliveries, including the complete request body.",
    )
    op.create_index("idx_plaid_webhook_deliveries_received_at", "plaid_webhook_deliveries", ["received_at"])


def _create_accounts() -> None:
    op.create_table(
        "accounts",
        sa.Column(
            "account_id",
            sa.String,
            primary_key=True,
            comment="Plaid account_id. Join key for transactions, balances, holdings, and liabilities.",
        ),
        _str("item_id", "Plaid Item that owns this account.", nullable=False),
        _str("name", "Plaid account name, usually display-safe.", nullable=False),
        _str("official_name", "Plaid official account name when available."),
        _str("mask", "Plaid account mask, usually last two to four digits."),
        _str("type", "Plaid account type such as depository, credit, loan, or investment.", nullable=False),
        _str("subtype", "Plaid account subtype such as checking, credit card, ira, or brokerage."),
        _str("iso_currency_code", "ISO currency code from the account balance payload when available."),
        _jsonb("raw_json", "Full redacted Plaid account object for fields not promoted to columns."),
        _timestamptz("updated_at"),
        _timestamptz(
            "detached_at",
            "First successful complete /accounts/get listing for this Item that omitted this account.",
            nullable=True,
        ),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.UniqueConstraint("account_id", "item_id", name="uq_accounts_account_item"),
        comment="Plaid Account objects from /accounts/get, stored close to Plaid field names.",
    )
    op.create_index("idx_accounts_item_id", "accounts", ["item_id"])
    op.create_table(
        "balance_snapshots",
        _id(),
        _str("account_id", nullable=False),
        _str("item_id", nullable=False),
        _timestamptz("captured_at"),
        _numeric("available", "Plaid cached available balance; may be null by account type or institution."),
        _numeric("current", "Plaid cached current balance at captured_at."),
        _numeric("limit", "Plaid cached credit/overdraft limit when available."),
        _str("iso_currency_code"),
        _finite_values("balance_snapshots", "available", "current", "limit"),
        *_account_keys("balance_snapshots"),
        comment="Timestamped cached balance snapshots copied from Plaid account payloads.",
    )
    op.create_index(
        "idx_balance_snapshots_account_latest",
        "balance_snapshots",
        ["account_id", sa.literal_column("captured_at DESC"), sa.literal_column("id DESC")],
    )


def _create_transactions() -> None:
    op.create_table(
        "transactions",
        sa.Column("transaction_id", sa.String, primary_key=True),
        _str("account_id", nullable=False),
        _str("item_id", nullable=False),
        sa.Column("date", sa.Date, nullable=False),
        _numeric("amount", "Plaid amount semantics: positive is money out, negative is money in.", nullable=False),
        _str("iso_currency_code"),
        _str("name", nullable=False),
        _str("merchant_name"),
        sa.Column(
            "pending",
            sa.Boolean,
            nullable=False,
            comment="True for pending authorizations that may disappear or later be replaced by posted transactions.",
        ),
        _str(
            "pending_transaction_id",
            "Posted transaction reference to the pending transaction it replaced, when Plaid provides one.",
        ),
        _str("pfc_primary", "Plaid personal_finance_category.primary."),
        _str("pfc_detailed", "Plaid personal_finance_category.detailed."),
        sa.Column(
            "removed",
            sa.Boolean,
            nullable=False,
            server_default=sa.text("false"),
            comment="True when Plaid included this transaction in a /transactions/sync removed delta; retain as a tombstone.",
        ),
        _timestamptz("removed_at", nullable=True),
        _jsonb("raw_json", "Full redacted Plaid transaction object for fields not promoted to columns."),
        _timestamptz("updated_at"),
        _finite_values("transactions", "amount"),
        *_account_keys("transactions"),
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


def _create_investments() -> None:
    op.create_table(
        "securities",
        sa.Column(
            "security_id",
            sa.String,
            primary_key=True,
            comment="Plaid security_id. Referenced by holdings and investment transactions when available.",
        ),
        _str("name"),
        _str("ticker_symbol", "Ticker symbol reported by Plaid, if one exists."),
        _str("type"),
        _str("iso_currency_code"),
        _jsonb("raw_json", "Full Plaid security object for fields not promoted to columns."),
        _timestamptz("updated_at"),
        comment="Plaid Security objects from /investments/holdings/get.",
    )
    op.create_table(
        "holding_captures",
        _id(),
        _str("item_id", nullable=False),
        _timestamptz("captured_at"),
        sa.Column("api_event_id", sa.Integer, nullable=False),
        sa.ForeignKeyConstraint(["api_event_id"], ["plaid_api_events.id"]),
        sa.ForeignKeyConstraint(["item_id"], ["links.item_id"]),
        sa.UniqueConstraint("api_event_id", name="uq_holding_captures_api_event"),
        sa.UniqueConstraint("id", "item_id", name="uq_holding_captures_id_item"),
        comment="Applied complete holdings observations, including responses with no positions.",
    )
    op.create_index("idx_holding_captures_item_latest", "holding_captures", ["item_id", "captured_at", "id"])
    op.create_table(
        "holding_capture_accounts",
        sa.Column("capture_id", sa.Integer, primary_key=True),
        sa.Column("account_id", sa.String, primary_key=True),
        _str("item_id", nullable=False),
        _numeric("current"),
        _str("iso_currency_code"),
        _finite_values("holding_capture_accounts", "current"),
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
        comment="Accounts explicitly covered by each holdings response, with balances from that same response.",
    )
    op.create_table(
        "holding_snapshots",
        _id(),
        _str("account_id", nullable=False),
        _str("security_id", nullable=False),
        _str("item_id", nullable=False),
        _timestamptz("captured_at"),
        _numeric("quantity", "Plaid holding quantity at captured_at."),
        _numeric("cost_basis", "Plaid cost basis for the holding when available."),
        _numeric("institution_price", "Institution-reported price at captured_at."),
        _numeric("institution_value", "Institution-reported holding value at captured_at."),
        _str("iso_currency_code"),
        _jsonb("raw_json"),
        sa.Column("capture_id", sa.Integer, nullable=False),
        _finite_values("holding_snapshots", "quantity", "cost_basis", "institution_price", "institution_value"),
        *_account_keys("holding_snapshots"),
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
        sa.ForeignKeyConstraint(["security_id"], ["securities.security_id"]),
        sa.UniqueConstraint("capture_id", "account_id", "security_id", name="uq_holding_snapshots_capture_position"),
        comment="Positions belonging to complete holdings captures.",
    )
    op.create_index(
        "idx_holding_snapshots_account_security_latest",
        "holding_snapshots",
        ["account_id", "security_id", sa.literal_column("captured_at DESC"), sa.literal_column("id DESC")],
    )
    op.create_table(
        "investment_transactions",
        sa.Column("investment_transaction_id", sa.String, primary_key=True),
        _str("account_id", nullable=False),
        _str("security_id"),
        _str("item_id", nullable=False),
        sa.Column("date", sa.Date, nullable=False),
        _numeric("amount", "Plaid investment transaction amount."),
        _numeric("quantity", "Security quantity for buy/sell/dividend/etc. when Plaid provides one."),
        _numeric("price", "Per-unit price when Plaid provides one."),
        _numeric("fees", "Fees associated with the investment transaction when available."),
        _str("type", "Plaid investment transaction type."),
        _str("subtype", "Plaid investment transaction subtype."),
        _str("iso_currency_code"),
        sa.Column(
            "removed",
            sa.Boolean,
            nullable=False,
            server_default=sa.text("false"),
            comment="Reserved for reconciliation within the refreshed investment transaction window.",
        ),
        _timestamptz("removed_at", nullable=True),
        _jsonb("raw_json"),
        _timestamptz("updated_at"),
        _finite_values("investment_transactions", "amount", "quantity", "price", "fees"),
        *_account_keys("investment_transactions"),
        comment="Plaid InvestmentTransaction objects from /investments/transactions/get.",
    )
    op.create_index(
        "idx_investment_transactions_account_date",
        "investment_transactions",
        ["account_id", "date", "investment_transaction_id"],
        postgresql_where=sa.text("removed = false"),
    )
    op.create_index("idx_investment_transactions_item_date", "investment_transactions", ["item_id", "date"])


def _create_liabilities() -> None:
    for kind in ("credit", "mortgage", "student"):
        table = f"liability_{kind}_snapshots"
        op.create_table(
            table,
            _id(),
            _str("account_id", nullable=False),
            _str("item_id", nullable=False),
            _timestamptz("captured_at"),
            _jsonb("raw_json"),
            *_account_keys(table),
            comment=f"Timestamped Plaid {kind} liability payloads from /liabilities/get.",
        )


def _create_views() -> None:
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
    for column, meaning in (
        ("has_transactions", "current non-removed transactions"),
        ("has_holdings", "at least one holding snapshot"),
        ("has_investment_transactions", "current non-removed investment transactions"),
        ("has_credit_liability", "credit liability snapshots"),
        ("has_mortgage_liability", "mortgage liability snapshots"),
        ("has_student_liability", "student loan liability snapshots"),
    ):
        _comment_on(f"COLUMN account_product_status.{column}", f"True when this account has {meaning}.")


def _comment_on(target: str, comment: str) -> None:
    escaped = comment.replace("'", "''")
    op.execute(f"COMMENT ON {target} IS '{escaped}'")


def upgrade() -> None:
    _create_links_and_sync()
    _create_accounts()
    _create_transactions()
    _create_investments()
    _create_liabilities()
    _create_views()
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
