"""Spend-service integration tests against a migrated PostgreSQL testcontainer."""

from __future__ import annotations

import asyncio
import json
from collections.abc import AsyncGenerator, Sequence
from contextlib import aclosing
from datetime import UTC, date, datetime, timedelta
from decimal import Decimal
from functools import partial
from typing import Any, cast
from unittest.mock import AsyncMock, patch
from zoneinfo import ZoneInfo

import asyncpg
import httpx
import pytest
import pytest_bazel
from fastapi import FastAPI, Request
from sqlalchemy.engine import Engine
from sqlalchemy.exc import SQLAlchemyError

from finance.plaid.spend import service
from finance.plaid.spend.account_history import AccountHistory, AccountOpening, DocumentedHistory
from finance.plaid.spend.account_mappings import AccountMapping, PriorTransactionSource
from finance.plaid.spend.allowance import (
    AllowancePolicy,
    AnalysisCategory,
    Disposition,
    PeriodId,
    Status,
    prepare_accounting,
)
from finance.plaid.spend.app import _event_stream, _spend_health, build_router
from finance.plaid.spend.configuration import CardConfig, SpendConfiguration
from finance.plaid.spend.models import (
    AlertState,
    AllowanceTransactionEffect,
    AnalysisCategoryView,
    CardStatementEffect,
    CompleteSpending,
    PartialSpending,
    PendingAllowance,
    RecentSpending,
    SpendTransaction,
    SpendTransactionRow,
    SpendTransactionsView,
    SpendView,
    StatementReason,
    TransactionCoverageIssue,
    TransactionCoverageReason,
    UnavailableSpending,
    UnconfiguredSpending,
)
from finance.plaid.spend.plaid_valuation import unavailable_source
from finance.plaid.spend.portfolio_models import (
    HoldingValueCorrection,
    PlaidSourcePolicy,
    PortfolioPolicy,
    PortfolioSources,
    PortfolioView,
    SourceValuation,
)
from finance.plaid.spend.rules import (
    AllOf,
    AmountExact,
    CategoryExact,
    DateRange,
    Kind,
    NameContains,
    ReversalPair,
    Rule,
    RuleScope,
)
from finance.plaid.spend.service import SpendService
from finance.plaid.spend.sustainability import SustainabilityDisplay, SustainabilityPolicy
from finance.plaid.spend.testing import portfolio_rows as rows
from finance.plaid.spend.transaction_views import summarize_excluded_flows


def excluded_row(
    amount: int,
    *,
    currency: str = "USD",
    pending: bool = False,
    disposition: Disposition | None = Disposition.EXCLUDED,
    category: str | None = "transfer",
) -> SpendTransactionRow:
    return SpendTransactionRow(
        transaction=SpendTransaction(
            date=date(2026, 1, 1),
            account_label="Example account",
            name="Synthetic flow",
            merchant_name=None,
            amount_minor_units=amount,
            currency=currency,
            pending=pending,
            pfc_primary=None,
            pfc_detailed=None,
            merchant_category_code=None,
        ),
        allowance=AllowanceTransactionEffect(
            in_scope=True,
            disposition=disposition,
            amount_minor_units=0,
            pace_effects=[],
            category=AnalysisCategoryView(id=category, label=category.title(), color="#64748B") if category else None,
        ),
        statement=CardStatementEffect(amount_minor_units=None, reason=None),
    )


def test_excluded_flows_keep_directions_and_currencies_separate() -> None:
    rows = [excluded_row(500), excluded_row(-500), excluded_row(0, pending=True), excluded_row(700, currency="EUR")]
    groups = summarize_excluded_flows(rows)
    assert [
        (g.currency, g.debit_minor_units, g.credit_minor_units, g.transaction_count, g.pending_count) for g in groups
    ] == [("EUR", 700, 0, 1, 0), ("USD", 500, 500, 3, 1)]
    assert groups[0].category.id == "transfer"


@pytest.mark.parametrize("disposition", [value for value in Disposition if value != Disposition.EXCLUDED] + [None])
def test_excluded_flows_ignore_other_dispositions(disposition: Disposition | None) -> None:
    assert summarize_excluded_flows([excluded_row(500, disposition=disposition)]) == []


def test_excluded_flows_keep_categories_and_uncategorized_rows() -> None:
    groups = summarize_excluded_flows(
        [excluded_row(100), excluded_row(200, category="tax"), excluded_row(-50, category=None)]
    )
    assert [(g.category.id, g.debit_minor_units, g.credit_minor_units) for g in groups] == [
        ("tax", 200, 0),
        ("transfer", 100, 0),
        ("uncategorized", 0, 50),
    ]
    assert summarize_excluded_flows([]) == []


@pytest.fixture
async def connection(postgres_url: str) -> AsyncGenerator[asyncpg.Connection]:
    conn = await asyncpg.connect(postgres_url)
    try:
        yield conn
    finally:
        await conn.close()


async def add_link(connection: asyncpg.Connection, item_id: str, *, synced: datetime) -> None:
    await connection.execute(
        """INSERT INTO public.links
           (item_id, institution_name, products_requested, products_authorized, products_billed,
            status, access_token_secret, last_synced_at, created_at, updated_at)
           VALUES ($1, 'Example Bank', '[]'::json, '[]'::json, '[]'::json, 'active', 'example-secret', $2, $2, $2)""",
        item_id,
        synced,
    )


async def add_account(connection: asyncpg.Connection, account_id: str, item_id: str, *, type: str) -> None:
    await connection.execute(
        """INSERT INTO public.accounts (account_id, item_id, name, mask, type, iso_currency_code, raw_json, updated_at)
           VALUES ($1, $2, $3, '1234', $4, 'USD', '{}'::json, NOW())""",
        account_id,
        item_id,
        f"Example {account_id}",
        type,
    )


async def add_liability(connection: asyncpg.Connection, account_id: str, item_id: str, issue: date) -> None:
    await connection.execute(
        """INSERT INTO public.liability_credit_snapshots (account_id, item_id, captured_at, raw_json)
           VALUES ($1, $2, $3, $4::json)""",
        account_id,
        item_id,
        datetime.now(UTC),
        json.dumps({"last_statement_issue_date": issue.isoformat()}),
    )


async def add_transaction(
    connection: asyncpg.Connection,
    account_id: str,
    item_id: str,
    transaction_id: str,
    on_date: date,
    amount: Decimal,
    *,
    pending: bool = False,
    pending_transaction_id: str | None = None,
    category: str | None = None,
    currency: str = "USD",
    raw_json: dict[str, object] | None = None,
) -> None:
    await connection.execute(
        """INSERT INTO public.transactions
           (transaction_id, account_id, item_id, date, amount, name, merchant_name, pending,
            pending_transaction_id, pfc_primary, pfc_detailed, iso_currency_code, removed, raw_json, updated_at)
           VALUES ($1, $2, $3, $4, $5, 'EXAMPLE SHOP', NULL, $6, $7, 'SHOPPING', $8, $9, false, $10::json, NOW())""",
        transaction_id,
        account_id,
        item_id,
        on_date,
        amount,
        pending,
        pending_transaction_id,
        category,
        currency,
        json.dumps(raw_json or {}),
    )


_UTC_ZONE = ZoneInfo("UTC")
# Every row `add_transaction` inserts has `pfc_primary` SHOPPING, so this rule counts it as flexible spend.
_SHOPPING_RULE = Rule(condition=CategoryExact(field="pfc_primary", value="SHOPPING"), kind=Kind.FLEXIBLE)


def _allowance_configuration(
    *,
    activation_at: date,
    spending_account_ids: set[str],
    time_zone: ZoneInfo = _UTC_ZONE,
    monthly_minor_units: int = 10_000,
    rules: Sequence[Rule] = (_SHOPPING_RULE,),
    cards: Sequence[CardConfig] = (),
    reversal_pairs: Sequence[ReversalPair] = (),
) -> SpendConfiguration:
    return SpendConfiguration(
        time_zone=time_zone,
        cards=list(cards),
        allowance=AllowancePolicy(
            monthly_minor_units=monthly_minor_units,
            activation_at=activation_at,
            spending_account_ids=spending_account_ids,
            analysis_categories={"unclassified": AnalysisCategory(label="Unclassified", color="#D97706")},
            rules=list(rules),
            reversal_pairs=list(reversal_pairs),
        ),
    )


async def test_view_and_history_share_exact_accounting_and_refresh_on_ledger_change(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    now = datetime.now(UTC)
    await add_link(connection, "item-cache", synced=now)
    await add_account(connection, "account-cache", "item-cache", type="depository")
    await add_transaction(connection, "account-cache", "item-cache", "transaction-cache", now.date(), Decimal(7))
    config = _allowance_configuration(
        activation_at=now.date(),
        spending_account_ids={"account-cache"},
        rules=[Rule(condition=NameContains(field="name", substring="OTHER"), kind=Kind.FIXED)],
    )
    spend_service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")
    with patch("finance.plaid.spend.allowance.prepare_accounting", wraps=prepare_accounting) as prepare:
        async with spend_service.lifespan():
            await spend_service.read_view()
            before = await spend_service.read_pace_history(history_days=30)
            assert prepare.call_count == 1
            await connection.execute(
                "UPDATE public.transactions SET amount = $1 WHERE transaction_id = $2", Decimal(14), "transaction-cache"
            )
            after = await spend_service.read_pace_history(history_days=30)
            assert prepare.call_count == 2
    assert before is not None
    assert after is not None
    assert before.daily[-1].categories == {"unclassified": 700}
    assert after.daily[-1].categories == {"unclassified": 1400}


async def test_purchase_days_match_allowance_and_list_without_changing_statement_dates(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    now = datetime.now(UTC)
    zone = ZoneInfo("America/Los_Angeles")
    today = now.astimezone(zone).date()
    activation = today - timedelta(days=10)
    await add_link(connection, "item-time", synced=now)
    await add_account(connection, "card-time", "item-time", type="credit")
    await add_liability(connection, "card-time", "item-time", activation - timedelta(days=1))
    add = partial(add_transaction, connection, "card-time", "item-time")
    # A future posting date must not hide a purchase already authorized locally.
    await add(
        "late-post",
        today + timedelta(days=2),
        Decimal("7.00"),
        raw_json={
            "authorized_datetime": now.isoformat(),
            "unlisted_source_field": "omit this",
            "location": {"city": "Example City", "unlisted_location_field": "omit this"},
            "counterparties": [
                {
                    "name": "Example Merchant",
                    "unlisted_counterparty_field": "omit this",
                    "account_numbers": {"bacs": {"sort_code": "00-00-00", "unlisted_bacs_field": "omit this"}},
                }
            ],
        },
    )
    # A posted charge authorized before activation informs pace but not allowance debt.
    await add(
        "prior-purchase",
        today,
        Decimal("11.00"),
        raw_json={"authorized_date": (activation - timedelta(days=1)).isoformat()},
    )
    await add("date-only", today, Decimal("9.00"))
    await add("pending-time", today, Decimal("5.00"), pending=True, raw_json={"authorized_datetime": now.isoformat()})
    await add(
        "replacement-time",
        today,
        Decimal("6.00"),
        pending_transaction_id="pending-time",
        raw_json={"authorized_datetime": now.isoformat()},
    )
    config = _allowance_configuration(
        time_zone=zone,
        activation_at=activation,
        spending_account_ids={"card-time"},
        cards=[CardConfig(account_id="card-time", label="Example card", enabled=True)],
    )
    service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")
    async with service.lifespan():
        view = await service.read_view()
        history = await service.read_pace_history(history_days=30)
        transactions = await service.read_transactions(period=PeriodId.CREDIT_CYCLE)
        rolling = await service.read_transactions(period=PeriodId.ROLLING_30D)
    assert view.spending.status == "complete"
    assert view.spending.allowance.status == "active"
    assert history is not None
    assert history.status == Status.ACTIVE
    history_7d = next(window for window in history.windows if window.period_id == PeriodId.ROLLING_7D)
    view_7d = next(period for period in view.spending.recent.periods if period.period.id == PeriodId.ROLLING_7D)
    assert history_7d.points[-1].observed_daily_minor_units == view_7d.observed_daily_minor_units
    point_30d = history.windows[1].points[-1]
    assert point_30d.observed_daily_minor_units == 3_300 // 30
    assert not point_30d.coverage_complete
    assert view.spending.allowance.posted_minor_units == 2_200
    assert view.spending.allowance.pending_minor_units == 0
    assert view.cards[0].posted_minor_units == 2_600  # original posting dates: 11 + 9 + 6
    assert view.cards[0].pending_minor_units == 0  # posted replacement supersedes pending
    assert transactions.summary.net_allowance_spend_minor_units == 2_200
    assert all(row.transaction.date == today for row in transactions.rows)
    late_post = next(row for row in transactions.rows if row.transaction.amount_minor_units == 700)
    assert late_post.transaction.plaid_date == today + timedelta(days=2)
    late_post_json = late_post.model_dump(mode="json")
    assert set(late_post_json) == {"transaction", "allowance", "statement"}
    assert set(late_post_json["transaction"]) == {
        "date",
        "plaid_date",
        "account_label",
        "name",
        "merchant_name",
        "amount_minor_units",
        "currency",
        "pending",
        "pfc_primary",
        "pfc_detailed",
        "merchant_category_code",
        "counterparties",
        "details",
    }
    transaction = late_post.transaction.model_dump(mode="json", exclude_none=True)
    assert transaction["details"] == {
        "authorized_datetime": now.isoformat().replace("+00:00", "Z"),
        "location": {"city": "Example City"},
    }
    assert transaction["counterparties"] == [
        {"name": "Example Merchant", "account_numbers": {"bacs": {"sort_code": "00-00-00"}}}
    ]
    assert set(late_post_json["allowance"]) == {
        "in_scope",
        "disposition",
        "rule_number",
        "rule",
        "reversal_pair",
        "effective_kind",
        "amount_minor_units",
        "pace_effects",
        "category",
    }
    assert set(late_post_json["statement"]) == {"amount_minor_units", "reason"}
    assert late_post_json["allowance"]["in_scope"] is True
    assert late_post_json["statement"] == {"amount_minor_units": 0, "reason": StatementReason.OUTSIDE_CYCLE}
    assert rolling.summary.net_allowance_spend_minor_units == 2_200
    assert len(rolling.rows) == 5
    assert min(row.transaction.date for row in rolling.rows) == activation - timedelta(days=1)


async def test_read_view_uses_statement_cycle_and_normalizes_transactions(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    today = datetime.now(UTC).date()
    early_cycle_start = today - timedelta(days=10)
    late_cycle_start = today - timedelta(days=3)
    await add_link(connection, "item-1", synced=datetime.now(UTC))
    for account_id, start in (("card-early", early_cycle_start), ("card-late", late_cycle_start)):
        await add_account(connection, account_id, "item-1", type="credit")
        await add_liability(connection, account_id, "item-1", start - timedelta(days=1))
    # The SQL query uses the earliest selected cycle. Python still applies the later card boundary.
    for transaction_id, on_date, amount in (
        ("before-cycle", late_cycle_start - timedelta(days=1), Decimal("90.00")),
        ("cycle-start", late_cycle_start, Decimal("12.34")),
        ("refund", today, Decimal("-3.00")),
        ("pending-only", today, Decimal("7.50")),
        ("pending-old", today, Decimal("20.00")),
        ("posted-replacement", today, Decimal("22.00")),
        ("card-payment", today, Decimal("100.00")),
        ("other-currency", today, Decimal("40.00")),
        ("future", today + timedelta(days=1), Decimal("60.00")),
    ):
        await add_transaction(
            connection,
            "card-late",
            "item-1",
            transaction_id,
            on_date,
            amount,
            pending=transaction_id in ("pending-only", "pending-old"),
            pending_transaction_id="pending-old" if transaction_id == "posted-replacement" else None,
            category="LOAN_PAYMENTS_CREDIT_CARD_PAYMENT" if transaction_id == "card-payment" else None,
            currency="CAD" if transaction_id == "other-currency" else "USD",
        )
    configuration = SpendConfiguration(
        time_zone=_UTC_ZONE,
        cards=[
            CardConfig(account_id=aid, label=aid, limit_minor_units=100_000, enabled=True)
            for aid in ("card-early", "card-late")
        ],
    )
    service = SpendService(postgres_url, configuration, dashboard_url="https://spend.example.test")
    async with service.lifespan():
        view = await service.read_view()
    early_card, late_card = view.cards
    assert early_card.statement_period.kind == "statement"
    assert early_card.statement_period.start == early_cycle_start
    assert early_card.spend_minor_units == 0
    assert late_card.statement_period.kind == "statement"
    assert late_card.statement_period.start == late_cycle_start
    assert late_card.posted_minor_units == 3_134
    assert late_card.pending_minor_units == 750
    assert late_card.spend_minor_units == 3_884
    assert late_card.spend_percent == Decimal("3.884")
    assert late_card.model_dump(mode="json")["spend_percent"] == "3.884"


async def test_relinked_card_alerts_require_a_complete_cycle(connection: asyncpg.Connection, postgres_url: str) -> None:
    now = datetime.now(UTC)
    today = now.date()
    cutoff = today - timedelta(days=3)
    await add_link(connection, "relinked", synced=now)
    await add_account(connection, "current", "relinked", type="credit")
    await add_transaction(connection, "current", "relinked", "purchase", cutoff, Decimal(80))
    config = SpendConfiguration(
        time_zone=_UTC_ZONE,
        cards=[
            CardConfig(
                account_id="card", label="Card", limit_minor_units=10_000, alert_threshold_percent=80, enabled=True
            )
        ],
        account_mappings={
            "card": AccountMapping(
                current_plaid_account_id="current",
                prior_transaction_sources=[
                    PriorTransactionSource(plaid_account_id="missing", transactions_before=cutoff)
                ],
            )
        },
    )
    service = SpendService(postgres_url, config, dashboard_url="https://spend.test")
    async with service.lifespan():
        # One day of the current statement belongs to the missing prior source.
        await add_liability(connection, "current", "relinked", cutoff - timedelta(days=2))
        (incomplete,) = (await service.read_view()).cards
        assert incomplete.statement_period.kind == "unavailable"
        assert incomplete.spend_minor_units is None
        assert incomplete.alert_state == AlertState.UNAVAILABLE

        # At the exact cutoff the whole cycle belongs to the current source.
        await add_liability(connection, "current", "relinked", cutoff - timedelta(days=1))
        (warning,) = (await service.read_view()).cards
        assert warning.spend_percent == 80
        assert warning.alert_state == AlertState.WARNING

        await add_transaction(connection, "current", "relinked", "pending", today, Decimal(20), pending=True)
        (at_limit,) = (await service.read_view()).cards
        assert at_limit.spend_percent == 100
        assert at_limit.alert_state == AlertState.EXCEEDED


async def test_card_without_statement_reports_observed_spend_not_a_statement_cycle(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    today = datetime.now(UTC).date()
    start = today - timedelta(days=32)
    await add_link(connection, "item-new", synced=datetime.now(UTC))
    for account_id in ("card-first", "card-empty"):
        await add_account(connection, account_id, "item-new", type="credit")
    add = partial(add_transaction, connection, "card-first", "item-new")
    await add("first", start, Decimal("10.00"))
    await add("pending", today, Decimal("15.00"), pending=True)
    await add("posted", today, Decimal("17.00"), pending_transaction_id="pending")
    await add("new", today, Decimal("12.00"))
    await add("repayment", today, Decimal("30.00"), category="LOAN_PAYMENTS_CREDIT_CARD_PAYMENT")
    service = SpendService(
        postgres_url,
        SpendConfiguration(
            time_zone=_UTC_ZONE,
            cards=[
                CardConfig(account_id=aid, label=aid, limit_minor_units=10_000, enabled=True)
                for aid in ("card-first", "card-empty")
            ],
        ),
        dashboard_url="https://spend.example.test",
    )
    async with service.lifespan():
        view = await service.read_view()
        transactions = await service.read_transactions(period=PeriodId.ROLLING_30D)
    cards = {card.account_id: card for card in view.cards}
    first, empty = cards["card-first"], cards["card-empty"]
    assert first.statement_period.kind == "provisional"
    assert first.statement_period.start == start  # first observed transaction, not a statement boundary
    assert first.posted_minor_units == 3_900
    assert first.pending_minor_units == 0  # superseded by posted
    assert first.spend_minor_units == 3_900
    assert first.spend_percent is None
    assert first.alert_state == AlertState.UNAVAILABLE
    assert empty.statement_period.kind == "unavailable"
    assert empty.spend_minor_units is None
    new_transaction = next(row for row in transactions.rows if row.transaction.amount_minor_units == 1_200).model_dump(
        mode="json"
    )
    assert set(new_transaction) == {"transaction", "allowance", "statement"}
    assert new_transaction["allowance"]["in_scope"] is False
    assert new_transaction["allowance"]["disposition"] is None
    assert new_transaction["statement"] == {"amount_minor_units": 1_200, "reason": StatementReason.COUNTED}


def test_report_day_uses_configured_zone_for_card_and_allowance_dates() -> None:
    config = _allowance_configuration(
        time_zone=ZoneInfo("America/Los_Angeles"),
        activation_at=date(2026, 10, 5),
        spending_account_ids={"example-card"},
    )
    service = SpendService("unused", config, dashboard_url="https://spend.example.test")
    assert service.report_day(datetime(2026, 10, 9, 6, 59, tzinfo=UTC)) == date(2026, 10, 8)
    assert service.report_day(datetime(2026, 10, 9, 7, tzinfo=UTC)) == date(2026, 10, 9)


async def test_report_day_and_disabled_sustainability_use_zone_without_allowance() -> None:
    zone = ZoneInfo("America/Los_Angeles")
    service = SpendService(
        "unused", SpendConfiguration(time_zone=zone, cards=[]), dashboard_url="https://spend.example.test"
    )

    assert service.report_day(datetime(2026, 10, 9, 6, 59, tzinfo=UTC)) == date(2026, 10, 8)
    disabled = await service.read_sustainability()

    assert disabled.status == "disabled"
    assert disabled.time_zone == zone.key
    dashboard = await service.read_sustainability_dashboard()
    assert dashboard.windows[0].status == "disabled"
    assert dashboard.windows[0].time_zone == zone.key


def test_configuration_view_lists_one_off_rules_without_account_ids() -> None:
    config = _allowance_configuration(
        time_zone=ZoneInfo("America/Los_Angeles"),
        activation_at=date(2026, 10, 5),
        spending_account_ids={"example-card"},
        rules=[
            Rule(
                condition=AllOf(
                    conditions=[
                        NameContains(field="name", substring="EXAMPLE FUND"),
                        DateRange(start=date(2026, 9, 1), end=date(2026, 9, 2)),
                    ]
                ),
                kind=Kind.EXCLUDED,
                scope=RuleScope.ONE_OFF,
                id="example-transfer-leg",
                description="Own-account transfer leg; confirmed by the owner 2026-10-09.",
            ),
            _SHOPPING_RULE,
        ],
    )
    service = SpendService("unused", config, dashboard_url="https://spend.example.test")
    view = service.read_configuration()
    assert view.time_zone == "America/Los_Angeles"
    allowance = view.allowance
    assert allowance is not None
    assert allowance.spending_account_count == 1
    assert [rule.id for rule in allowance.rules] == ["example-transfer-leg", None]
    assert allowance.rules[0].scope == RuleScope.ONE_OFF


async def test_allowance_account_coverage_and_freshness_gate(connection: asyncpg.Connection, postgres_url: str) -> None:
    now = datetime.now(UTC)
    midnight = datetime.combine(now.date(), datetime.min.time(), tzinfo=UTC)
    for account_id, item_id, type in (("card-1", "item-card", "credit"), ("checking-1", "item-checking", "depository")):
        await add_link(connection, item_id, synced=now)
        await add_account(connection, account_id, item_id, type=type)
    await add_transaction(connection, "card-1", "item-card", "purchase", now.date(), Decimal("12.00"))
    config = _allowance_configuration(activation_at=midnight.date(), spending_account_ids={"card-1", "checking-1"})
    service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")
    async with service.lifespan():
        result = await service.read_view()
        assert result.spending.status == "complete"
        assert result.spending.allowance.status == "active"
        assert result.spending.allowance.available_minor_units == 8_800
        assert result.spending.allowance.daily_reference_minor_units == 329
        history = await service.read_pace_history(history_days=30)
        assert history is not None
        assert history.status == Status.ACTIVE
        assert all(window.points[-1].observed_daily_minor_units is not None for window in history.windows)
        assert all(not window.points[-1].coverage_complete for window in history.windows)
        await connection.execute("UPDATE public.links SET status = 'removed' WHERE item_id = 'item-checking'")
        partial_view = (await service.read_view()).spending
        assert partial_view.status == "partial"
        assert partial_view.recent.periods[0].recorded_spend_minor_units == 1_200
        history = await service.read_pace_history(history_days=30)
        assert history is not None
        assert history.status == Status.ACTIVE
        assert all(window.points[-1].observed_daily_minor_units is not None for window in history.windows)
        assert not history.daily[-1].coverage_complete
        await connection.execute(
            "UPDATE public.links SET status = 'active', last_synced_at = $1 WHERE item_id = 'item-checking'",
            now - timedelta(days=4),
        )
        partial_view = (await service.read_view()).spending
        assert partial_view.status == "partial"
        assert partial_view.recent.periods[0].recorded_spend_minor_units == 1_200
        history = await service.read_pace_history(history_days=30)
        assert history is not None
        assert history.status == Status.ACTIVE
        assert all(window.points[-1].observed_daily_minor_units is not None for window in history.windows)
        assert not history.daily[-1].coverage_complete

        await connection.execute("UPDATE public.links SET status = 'revoked' WHERE item_id = 'item-card'")
        unavailable = (await service.read_view()).spending
        assert unavailable.status == "unavailable"
        assert unavailable.reason == "no_usable_data"
        assert "recent" not in unavailable.model_dump()


async def test_prior_purchases_are_queried_for_pace_but_not_balance(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    now = datetime.now(UTC)
    await add_link(connection, "item-card", synced=now)
    await add_account(connection, "card-1", "item-card", type="credit")
    await add_transaction(connection, "card-1", "item-card", "prior", now.date() - timedelta(days=1), Decimal("70.00"))
    await add_transaction(connection, "card-1", "item-card", "older", now.date() - timedelta(days=20), Decimal("30.00"))
    config = _allowance_configuration(activation_at=now.date(), spending_account_ids={"card-1"})

    service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")
    async with service.lifespan():
        spending = (await service.read_view()).spending
        transactions = await service.read_transactions(period=PeriodId.ROLLING_30D)
    assert spending.status == "complete"
    allowance = spending.allowance
    assert allowance.status == "active"
    assert transactions.rows
    assert all(row.statement.amount_minor_units is None and row.statement.reason is None for row in transactions.rows)
    assert allowance.available_minor_units == 10_000
    observed = {report.period.id: report.observed_daily_minor_units for report in spending.recent.periods}
    assert observed[PeriodId.ROLLING_7D] == 1_000
    assert observed[PeriodId.ROLLING_30D] == 10_000 // 30
    assert allowance.forecast.daily_pace_minor_units == 1_000
    assert (
        next(report.spend_minor_units for report in allowance.spend_periods if report.period.id == PeriodId.ROLLING_7D)
        == 0
    )


async def test_scheduled_allowance_still_reports_recorded_spending(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    now = datetime.now(UTC)
    await add_link(connection, "item-card", synced=now)
    await add_account(connection, "card-1", "item-card", type="credit")
    await add_transaction(connection, "card-1", "item-card", "purchase", now.date(), Decimal("70.00"))
    activation = now.date() + timedelta(days=2)
    config = _allowance_configuration(activation_at=activation, spending_account_ids={"card-1"})
    service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")
    async with service.lifespan():
        snapshot = await service.read_view()
    assert snapshot.spending.status == "complete"
    assert snapshot.spending.allowance.status == "pending_activation"
    assert snapshot.spending.allowance.activation_at == activation
    assert snapshot.spending.recent.periods[0].recorded_spend_minor_units == 7_000


async def test_reversal_uses_old_retained_original_and_preserves_card_statement(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    now = datetime.now(UTC)
    today = now.date()
    original_day = today - timedelta(days=60)
    reversal_day = today - timedelta(days=2)
    await add_link(connection, "item-reversal", synced=now)
    await add_account(connection, "card-reversal", "item-reversal", type="credit")
    await add_liability(connection, "card-reversal", "item-reversal", today - timedelta(days=10))
    await add_transaction(connection, "card-reversal", "item-reversal", "original", original_day, Decimal("80.00"))
    await add_transaction(connection, "card-reversal", "item-reversal", "return", reversal_day, Decimal("-80.00"))
    await add_transaction(connection, "card-reversal", "item-reversal", "replacement", reversal_day, Decimal("90.00"))
    pair = ReversalPair(
        id="example-return",
        description="Synthetic full return with a separately counted replacement.",
        original=AllOf(conditions=[DateRange(start=original_day, end=original_day), AmountExact(value="80")]),
        reversal=AllOf(conditions=[DateRange(start=reversal_day, end=reversal_day), AmountExact(value="-80")]),
    )
    config = _allowance_configuration(
        activation_at=today - timedelta(days=20),
        spending_account_ids={"card-reversal"},
        monthly_minor_units=100_000,
        cards=[CardConfig(account_id="card-reversal", label="Example card", enabled=True)],
        reversal_pairs=[pair],
    )
    spend_service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")
    async with spend_service.lifespan():
        view = await spend_service.read_view()
        transactions = await spend_service.read_transactions(period=PeriodId.ROLLING_30D)
    assert view.spending.status == "complete"
    assert view.spending.allowance.status == "active"
    assert view.spending.allowance.posted_minor_units == 9_000
    assert view.spending.allowance.unmatched_refunds_minor_units == 0
    assert view.spending.allowance.note is None
    assert view.cards[0].posted_minor_units == 1_000  # Statement still sees the actual -80 credit and +90 debit.
    assert len(transactions.rows) == 2  # Original is outside the displayed period, but still reconciled.
    credit = next(row for row in transactions.rows if row.transaction.amount_minor_units < 0)
    assert credit.allowance.disposition == Disposition.REVERSED
    assert credit.allowance.reversal_pair == pair
    assert credit.allowance.effective_kind == Kind.EXCLUDED
    assert credit.allowance.rule is not None
    assert credit.allowance.rule.kind == Kind.FLEXIBLE
    assert credit.statement.amount_minor_units == -8_000
    assert credit.allowance.amount_minor_units == 0
    configuration = spend_service.read_configuration()
    assert configuration.allowance is not None
    assert configuration.allowance.reversal_pairs == [pair]
    assert "card-reversal" not in configuration.model_dump_json()


def _sustainability_configuration(today: date, spending_account_id: str) -> SpendConfiguration:
    zone = ZoneInfo("America/Los_Angeles")
    return SpendConfiguration(
        time_zone=zone,
        cards=[],
        allowance=AllowancePolicy(
            monthly_minor_units=10_000,
            activation_at=today - timedelta(days=730),
            spending_account_ids={spending_account_id},
            analysis_categories={
                "unclassified": AnalysisCategory(label="Unclassified", color="#D97706"),
                "fixed": AnalysisCategory(label="Required", color="#0F766E"),
                "flexible": AnalysisCategory(label="Flexible", color="#7C3AED"),
            },
            rules=[
                Rule(
                    condition=CategoryExact(field="pfc_detailed", value="FIXED"),
                    kind=Kind.FIXED,
                    analysis_category="fixed",
                ),
                Rule(
                    condition=CategoryExact(field="pfc_detailed", value="FLEXIBLE"),
                    kind=Kind.FLEXIBLE,
                    analysis_category="flexible",
                ),
            ],
        ),
        sustainability=SustainabilityPolicy(
            display=SustainabilityDisplay(windows_days=[30, 90], default_window_days=90),
            portfolio=PortfolioPolicy(
                sources=PortfolioSources(
                    plaid=PlaidSourcePolicy(asset_account_ids=["synthetic-private-portfolio-source-id"])
                )
            ),
        ),
    )


def _synthetic_portfolio() -> PortfolioView:
    observed_at = datetime.now(UTC)
    return PortfolioView(
        status="ready",
        net_minor_units=50_000_000,
        assets_minor_units=55_000_000,
        liabilities_minor_units=5_000_000,
        excluded_minor_units=0,
        sources=[
            SourceValuation(
                name="Synthetic portfolio source",
                status="ready",
                amount_minor_units=55_000_000,
                as_of=observed_at,
                issues=[],
            )
        ],
    )


@pytest.mark.parametrize("failure_mode", ["postgres_error", "unavailable_result"])
async def test_portfolio_read_retries_failure_and_caches_ready_result(
    monkeypatch: pytest.MonkeyPatch, failure_mode: str
) -> None:
    now = datetime.now(UTC)
    spend_service = SpendService(
        "unused",
        _sustainability_configuration(now.date(), "synthetic-spending-account"),
        dashboard_url="https://spend.example.test",
    )
    monkeypatch.setattr(spend_service, "_require_read_sessions", object)
    attempts = 0

    async def read_portfolio(
        _session_factory: object, _policy: PortfolioPolicy, *, now: datetime, coinbase_client: object | None
    ) -> PortfolioView:
        nonlocal attempts
        attempts += 1
        if attempts == 1:
            if failure_mode == "postgres_error":
                raise SQLAlchemyError("synthetic transient database failure")
            return PortfolioView.unavailable(
                [unavailable_source("coinbase", "Coinbase could not provide a current valuation.")]
            )
        return _synthetic_portfolio()

    monkeypatch.setattr(service, "read_portfolio", read_portfolio)

    unavailable = await spend_service._read_current_portfolio(now)
    recovered = await spend_service._read_current_portfolio(now)
    cached = await spend_service._read_current_portfolio(now)

    assert unavailable.status == "unavailable"
    assert len(unavailable.sources) == 1
    assert unavailable.sources[0].name == ("plaid" if failure_mode == "postgres_error" else "coinbase")
    assert unavailable.sources[0].status == "unavailable"
    assert unavailable.sources[0].issues
    assert recovered.status == "ready"
    assert cached.status == "ready"
    assert attempts == 2


async def test_net_worth_aligns_linked_balances_and_leaves_gaps(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    # UTC midnight falls on the prior Pacific report date.
    start = datetime(2026, 1, 2, 0, 10, tzinfo=UTC)
    await add_link(connection, "wealth-item", synced=start)
    for account, kind in (("bank", "depository"), ("broker", "investment"), ("card", "credit"), ("old", "loan")):
        await add_account(connection, account, "wealth-item", type=kind)
    await connection.execute("UPDATE public.accounts SET detached_at = NOW() WHERE account_id = 'old'")

    await connection.executemany(
        """INSERT INTO public.balance_snapshots (account_id, item_id, captured_at, current, iso_currency_code)
           VALUES ($1, 'wealth-item', $2, $3, $4)""",
        [
            # The earliest observation lacks the card and brokerage.
            ("bank", start - timedelta(days=1), 50, "USD"),
            ("bank", start, 100, "USD"),
            ("broker", start + timedelta(minutes=15), 900, "USD"),
            ("card", start + timedelta(hours=1), 80, "USD"),
            ("bank", start + timedelta(hours=4), 999, "USD"),
            ("old", start, 998, "USD"),
            # A foreign-currency observation can't substitute for the card.
            ("bank", start + timedelta(days=1), 110, "USD"),
            ("broker", start + timedelta(days=1), 950, "USD"),
            ("card", start + timedelta(days=1), 90, "CAD"),
            # The card has a credit balance.
            ("bank", start + timedelta(days=2), 120, "USD"),
            ("broker", start + timedelta(days=2), 920, "USD"),
            ("card", start + timedelta(days=2), -10, "USD"),
            ("bank", start + timedelta(days=3), 125, "USD"),
            ("broker", start + timedelta(days=3), 900, "USD"),
            ("card", start + timedelta(days=3), 20, "USD"),
        ],
    )
    configuration = SpendConfiguration(time_zone=ZoneInfo("America/Los_Angeles"), cards=[])
    reader = SpendService(postgres_url, configuration, dashboard_url="https://spend.test")
    async with reader.lifespan():
        history = await reader.read_net_worth()

    assert [day.date for day in history.days] == [date(2026, 1, day) for day in (1, 2, 3, 4)]
    assert history.account_labels == [
        "Example Bank · Example bank",
        "Example Bank · Example broker",
        "Example Bank · Example card",
    ]
    assert [day.account_changes_minor_units for day in history.days] == [None, None, None, [500, -2000, -3000]]
    first, gap, last, next_day = (day.totals for day in history.days)
    assert first is not None
    assert (first.assets_minor_units, first.debt_minor_units, first.net_minor_units) == (100_000, 8_000, 92_000)
    assert first.observed_from == start
    assert first.observed_through == start + timedelta(hours=1)
    assert gap is None
    assert last is not None
    assert (last.assets_minor_units, last.debt_minor_units, last.net_minor_units) == (104_000, -1_000, 105_000)
    assert next_day is not None
    assert next_day.net_minor_units == 100_500


@pytest.mark.parametrize("complete_from_opening", [True, False])
async def test_net_worth_uses_dated_account_history(
    connection: asyncpg.Connection, postgres_url: str, complete_from_opening: bool
) -> None:
    first_day = date(2026, 1, 1)
    start = datetime(2026, 1, 2, 0, 10, tzinfo=UTC)
    opening = first_day + timedelta(days=1)
    authorization_day = first_day + timedelta(days=2)
    posting_day = first_day + timedelta(days=3)
    first_card_snapshot = first_day + timedelta(days=4)
    await add_link(connection, "history-item", synced=start)
    await add_account(connection, "history-bank", "history-item", type="depository")
    await add_account(connection, "history-card", "history-item", type="credit")
    await add_transaction(
        connection,
        "history-card",
        "history-item",
        "first-activity",
        posting_day,
        Decimal(5),
        raw_json={"authorized_date": authorization_day.isoformat()},
    )
    await connection.executemany(
        """INSERT INTO public.balance_snapshots (account_id, item_id, captured_at, current, iso_currency_code)
           VALUES ($1, 'history-item', $2, $3, 'USD')""",
        [("history-bank", start + timedelta(days=offset), 100) for offset in range(5)]
        + [("history-card", start + timedelta(days=4), 5)],
    )
    source = "Synthetic card statement"
    evidence = AccountHistory(
        opening=AccountOpening(earliest=opening, latest=authorization_day, source=source, as_of=first_card_snapshot),
        coverage=(
            DocumentedHistory(complete_from=opening, as_of=first_card_snapshot, source=source)
            if complete_from_opening
            else None
        ),
    )
    config = SpendConfiguration(
        time_zone=ZoneInfo("America/Los_Angeles"), cards=[], account_history={"history-card": evidence}
    )
    reader = SpendService(postgres_url, config, dashboard_url="https://spend.test")
    async with reader.lifespan():
        history = await reader.read_net_worth()

    assert [day.date for day in history.days] == [
        first_day,
        opening,
        authorization_day,
        posting_day,
        first_card_snapshot,
    ]
    before_opening, after_opening, authorized, posted, observed = (day.totals for day in history.days)
    assert before_opening is not None
    assert before_opening.net_minor_units == 10_000
    assert before_opening.inferred_zero_account_count == 1
    if complete_from_opening:
        assert after_opening is not None
        assert after_opening.net_minor_units == 10_000
        assert after_opening.inferred_zero_account_count == 1
        assert history.days[1].account_changes_minor_units == [0, 0]
    else:
        assert after_opening is None
    assert authorized is None
    assert posted is None
    assert observed is not None
    assert observed.net_minor_units == 9_500
    assert observed.inferred_zero_account_count == 0


async def test_portfolio_reads_complete_snapshots_through_sqlalchemy(
    postgres_engine: Engine, postgres_url: str
) -> None:
    now = datetime.now(UTC)
    captured_at = now - timedelta(minutes=2)
    item = "portfolio-item"
    account = "portfolio-brokerage"
    with postgres_engine.begin() as connection:
        rows.add_link(connection, item)
        rows.add_account(connection, item, account)
        rows.add_balance(connection, item, account, captured_at=captured_at - timedelta(minutes=1), current=900)
        rows.add_balance(connection, item, account, captured_at=captured_at + timedelta(minutes=1), current=1100)
        for security_id in ("portfolio-sold", "portfolio-held", "portfolio-zero"):
            rows.add_security(connection, security_id)
        rows.add_capture(
            connection,
            item,
            captured_at=captured_at - timedelta(hours=1),
            balances={account: 1500},
            holdings=[(account, "portfolio-sold", 500)],
        )
        rows.add_capture(
            connection,
            item,
            captured_at=captured_at,
            balances={account: 1000},
            holdings=[(account, "portfolio-held", 1000), (account, "portfolio-zero", 0)],
        )
        rows.add_link(connection, "revoked-portfolio-item", status="revoked")
        rows.add_account(connection, "revoked-portfolio-item", "revoked-portfolio-account")
        rows.add_balance(
            connection, "revoked-portfolio-item", "revoked-portfolio-account", captured_at=captured_at, current=500
        )

    policy = PortfolioPolicy(
        sources=PortfolioSources(
            plaid=PlaidSourcePolicy(
                asset_account_ids=[account],
                holding_value_corrections=[
                    HoldingValueCorrection(
                        account_id=account,
                        security_ids=["portfolio-held", "portfolio-zero"],
                        value_multiplier=Decimal(1),
                    )
                ],
            )
        )
    )
    config = _sustainability_configuration(now.date(), "synthetic-spending-account")
    sustainability = config.sustainability
    assert sustainability is not None
    config = config.model_copy(update={"sustainability": sustainability.model_copy(update={"portfolio": policy})})
    spend_service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")
    async with spend_service.lifespan():
        view = await spend_service._read_current_portfolio(now)
        revoked_view = await service.read_portfolio(
            spend_service._require_read_sessions(),
            PortfolioPolicy(
                sources=PortfolioSources(plaid=PlaidSourcePolicy(asset_account_ids=["revoked-portfolio-account"]))
            ),
            now=now,
        )

    assert view.status == "ready"
    assert view.assets_minor_units == 100_000
    assert view.excluded_minor_units == 0
    assert view.sources[0].as_of == captured_at
    assert revoked_view.status == "unavailable"
    assert "missing or inactive" in revoked_view.sources[0].issues[0]
    assert not spend_service.is_running


@pytest.mark.parametrize("label_source", ["institution", "private", "card"])
async def test_read_sustainability_uses_postgres_transactions_for_each_window(
    connection: asyncpg.Connection, postgres_url: str, monkeypatch: pytest.MonkeyPatch, label_source: str
) -> None:
    now = datetime.now(UTC)
    zone = ZoneInfo("America/Los_Angeles")
    today = now.astimezone(zone).date()
    yesterday = today - timedelta(days=1)
    spending_account_id = "synthetic-private-spending-account-id"
    item_id = "synthetic-spending-item"
    await add_link(connection, item_id, synced=now)
    await add_account(connection, spending_account_id, item_id, type="credit")
    add = partial(add_transaction, connection, spending_account_id, item_id)
    # One old source record establishes that this account has transaction history.
    await add("synthetic-history-start", date(today.year - 1, 1, 1), Decimal("999.00"), category="FIXED")
    await add("synthetic-90-day", today - timedelta(days=40), Decimal("20.00"), category="FIXED")
    await add("synthetic-outside-30", today - timedelta(days=31), Decimal("7.00"), category="FLEXIBLE")
    await add("synthetic-window-boundary", today - timedelta(days=30), Decimal("3.00"), category="FIXED")
    await add("synthetic-pending", yesterday, Decimal("100.00"), pending=True, category="FLEXIBLE")
    await add(
        "synthetic-posted-replacement",
        yesterday,
        Decimal("12.00"),
        pending_transaction_id="synthetic-pending",
        category="FLEXIBLE",
    )
    await add("synthetic-flexible", yesterday, Decimal("10.00"), category="FLEXIBLE")
    await add("synthetic-provisional", yesterday, Decimal("5.00"))
    await add("synthetic-current-day", today, Decimal("999.00"), category="FIXED")
    config = _sustainability_configuration(today, spending_account_id)
    expected_label = "Example Bank credit"
    if label_source == "private":
        expected_label = "Synthetic selected spending account"
        config = config.model_copy(update={"account_labels": {spending_account_id: expected_label}})
    elif label_source == "card":
        expected_label = "Synthetic configured card"
        config = config.model_copy(
            update={"cards": [CardConfig(account_id=spending_account_id, label=expected_label, enabled=False)]}
        )
    service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")

    portfolio_reads = 0

    async def read_portfolio(_now: datetime) -> PortfolioView:
        nonlocal portfolio_reads
        portfolio_reads += 1
        return _synthetic_portfolio()

    monkeypatch.setattr(service, "_read_current_portfolio", read_portfolio)
    async with service.lifespan():
        default = await service.read_sustainability()
        alternative = await service.read_sustainability(30)
        portfolio_reads = 0
        dashboard = await service.read_sustainability_dashboard()
        assert portfolio_reads == 1

    assert default.status == "ready"
    assert default.window_days == 90
    assert default.covered_days == 90
    assert default.period_start == today - timedelta(days=90)
    assert default.period_end == yesterday
    assert default.mandatory_minor_units == 2_300
    assert default.flexible_minor_units == 2_900
    assert default.provisional_minor_units == 500
    assert default.spending_minor_units == 5_700
    assert default.history[-1].date == yesterday
    assert default.history[-1].covered_days == 90
    assert len(default.account_coverage) == 1
    assert default.account_coverage[0].account_label == expected_label
    assert default.account_coverage[0].first_recorded_on == date(today.year - 1, 1, 1)
    assert default.account_coverage[0].unknown_days_in_window == 0

    assert alternative.status == "ready"
    assert alternative.window_days == 30
    assert alternative.covered_days == 30
    assert alternative.period_start == today - timedelta(days=30)
    assert alternative.period_end == yesterday
    assert alternative.mandatory_minor_units == 300
    assert alternative.flexible_minor_units == 2_200
    assert alternative.provisional_minor_units == 500
    assert alternative.spending_minor_units == 3_000
    assert alternative.history[-1].covered_days == 30
    assert dashboard.default_window_days == 90
    assert [window.window_days for window in dashboard.windows] == [30, 90]
    assert {window.generated_at for window in dashboard.windows} == {dashboard.windows[0].generated_at}
    assert dashboard.windows[0].portfolio == dashboard.windows[1].portfolio
    assert dashboard.windows[0].spending_minor_units == alternative.spending_minor_units
    assert dashboard.windows[1].spending_minor_units == default.spending_minor_units
    assert dashboard.windows[0].history == alternative.history
    assert dashboard.windows[1].history == default.history
    serialized = dashboard.model_dump_json()
    assert spending_account_id not in serialized
    assert "synthetic-private-portfolio-source-id" not in serialized


@pytest.mark.parametrize("source_state", ["stale", "inactive"])
async def test_read_sustainability_fails_closed_for_unusable_spending_source(
    connection: asyncpg.Connection, postgres_url: str, monkeypatch: pytest.MonkeyPatch, source_state: str
) -> None:
    now = datetime.now(UTC)
    zone = ZoneInfo("America/Los_Angeles")
    today = now.astimezone(zone).date()
    account_id = "synthetic-unusable-spending-account-id"
    item_id = f"synthetic-{source_state}-spending-item"
    synced = now - timedelta(days=4) if source_state == "stale" else now
    await add_link(connection, item_id, synced=synced)
    await add_account(connection, account_id, item_id, type="credit")
    add = partial(add_transaction, connection, account_id, item_id)
    await add("synthetic-source-history", date(today.year - 1, 1, 1), Decimal("25.00"), category="FIXED")
    await add("synthetic-recent-charge", today - timedelta(days=1), Decimal("10.00"), category="FLEXIBLE")
    if source_state == "inactive":
        await connection.execute("UPDATE public.links SET status = 'removed' WHERE item_id = $1", item_id)
    config = _sustainability_configuration(today, account_id)
    service = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")

    async def read_portfolio(_now: datetime) -> PortfolioView:
        return _synthetic_portfolio()

    monkeypatch.setattr(service, "_read_current_portfolio", read_portfolio)
    async with service.lifespan():
        result = await service.read_sustainability()

    assert result.status == "unavailable"
    assert result.annualized_spending_minor_units is None
    assert result.spending_draw_rate is None
    assert "Spending account coverage or sync freshness is unavailable." in result.issues
    if source_state == "stale":
        assert result.spending_minor_units == 1_000
    else:
        assert result.covered_days == 0
        assert result.spending_minor_units == 0


async def test_detached_spending_account_makes_allowance_and_sustainability_unavailable(
    connection: asyncpg.Connection, postgres_url: str, monkeypatch: pytest.MonkeyPatch
) -> None:
    now = datetime.now(UTC)
    zone = ZoneInfo("America/Los_Angeles")
    today = now.astimezone(zone).date()
    account_id = "synthetic-detached-spending-account"
    item_id = "synthetic-detached-spending-item"
    transaction_id = "synthetic-retained-detached-purchase"
    await add_link(connection, item_id, synced=now)
    await add_account(connection, account_id, item_id, type="credit")
    await add_account(connection, "synthetic-current-sibling-account", item_id, type="depository")
    await add_transaction(
        connection, account_id, item_id, transaction_id, today - timedelta(days=1), Decimal("25.00"), category="FIXED"
    )
    await connection.execute("UPDATE public.accounts SET detached_at = $2 WHERE account_id = $1", account_id, now)
    await connection.execute("UPDATE public.links SET accounts_observed_at = $2 WHERE item_id = $1", item_id, now)
    service = SpendService(
        postgres_url, _sustainability_configuration(today, account_id), dashboard_url="https://spend.example.test"
    )

    async def read_portfolio(_now: datetime) -> PortfolioView:
        return _synthetic_portfolio()

    monkeypatch.setattr(service, "_read_current_portfolio", read_portfolio)
    async with service.lifespan():
        spending = (await service.read_view()).spending
        sustainability = await service.read_sustainability()

    retained = await connection.fetchrow(
        "SELECT amount, removed FROM public.transactions WHERE transaction_id = $1", transaction_id
    )
    assert spending.status == "partial"
    assert spending.account_issues[0].reason == "detached"
    assert all(period.recorded_spend_minor_units == 0 for period in spending.recent.periods)
    assert sustainability.status == "unavailable"
    assert sustainability.annualized_spending_minor_units is None
    assert sustainability.spending_minor_units == 0
    assert "Spending account coverage or sync freshness is unavailable." in sustainability.issues
    assert retained is not None
    assert retained["amount"] == Decimal("25.00")
    assert retained["removed"] is False


@pytest.mark.parametrize("account_state", ["detached", "stale", "inactive", "revoked", "missing"])
async def test_transactions_api_classifies_retained_rows_with_incomplete_coverage(
    connection: asyncpg.Connection, postgres_url: str, account_state: str
) -> None:
    now = datetime.now(UTC)
    today = now.date()
    await add_link(connection, "healthy-item", synced=now)
    await add_account(connection, "healthy-card", "healthy-item", type="credit")
    await add_liability(connection, "healthy-card", "healthy-item", today - timedelta(days=1))
    healthy = partial(add_transaction, connection, "healthy-card", "healthy-item")
    await healthy("pending-purchase", today, Decimal(11), pending=True, raw_json={"transaction_id": "pending-purchase"})
    await healthy(
        "posted-purchase",
        today,
        Decimal(10),
        pending_transaction_id="pending-purchase",
        raw_json={"transaction_id": "posted-purchase"},
    )
    await healthy("removed-purchase", today, Decimal(75), raw_json={"transaction_id": "removed-purchase"})
    await connection.execute("UPDATE public.transactions SET removed = true WHERE transaction_id = 'removed-purchase'")

    other_account_id = "synthetic-opaque-account-id"
    if account_state != "missing":
        synced = now - timedelta(days=4) if account_state == "stale" else now
        await add_link(connection, "other-item", synced=synced)
        await add_account(connection, other_account_id, "other-item", type="depository")
        other = partial(add_transaction, connection, other_account_id, "other-item")
        await other("retained-purchase", today, Decimal(25), raw_json={"transaction_id": "retained-purchase"})
        if account_state == "detached":
            await connection.execute(
                "UPDATE public.accounts SET detached_at = $2 WHERE account_id = $1", other_account_id, now
            )
        elif account_state in ("inactive", "revoked"):
            status = "login_required" if account_state == "inactive" else "revoked"
            await connection.execute("UPDATE public.links SET status = $1 WHERE item_id = 'other-item'", status)

    config = _allowance_configuration(
        activation_at=today - timedelta(days=5),
        spending_account_ids={"healthy-card", other_account_id},
        cards=[CardConfig(account_id="healthy-card", label="Everyday card", enabled=True)],
    ).model_copy(update={"account_labels": {other_account_id: "Checking"}})
    reader = SpendService(postgres_url, config, dashboard_url="https://spend.example.test")

    async def authorize(_request: Request) -> None:
        pass

    app = FastAPI()
    app.include_router(build_router(authorize=authorize, authorize_summary=authorize))
    app.state.spend_service = reader
    async with (
        reader.lifespan(),
        httpx.AsyncClient(transport=httpx.ASGITransport(app=app), base_url="http://spend.test") as client,
    ):
        response = await client.get("/api/spend/v2/transactions", params={"period": "credit_cycle"})
        assert response.status_code == 200
        result = SpendTransactionsView.model_validate(response.json())
        current = (await client.get("/api/spend/v2/view")).json()["spending"]
        assert current["status"] == "partial"
        assert set(current) == {"status", "account_issues", "recent"}
        assert current == response.json()["spending"]
        pace = (await client.get("/api/spend/v1/pace-history")).json()
        assert pace["daily"][-1]["coverage_complete"] is False
        assert all(window["points"][-1]["coverage_complete"] is False for window in pace["windows"])
        assert (
            pace["windows"][0]["points"][-1]["observed_daily_minor_units"]
            == current["recent"]["periods"][0]["observed_daily_minor_units"]
        )
        if account_state == "detached":
            await connection.execute(
                "UPDATE public.accounts SET detached_at = NULL WHERE account_id = $1", other_account_id
            )
            restored = (await client.get("/api/spend/v2/view")).json()["spending"]
            assert restored["status"] == "complete"
            assert restored["allowance"]["available_minor_units"] == 6_500
            assert restored["recent"] == current["recent"]

    assert other_account_id not in response.text
    assert result.period.id == PeriodId.ROLLING_30D
    assert result.spending.status == "partial"
    assert [issue.model_dump() for issue in result.spending.account_issues] == [
        {"account_label": "Checking", "reason": "missing" if account_state == "revoked" else account_state}
    ]

    rows = {row.transaction.details.transaction_id: row for row in result.rows}
    retained = account_state in ("detached", "stale", "inactive")
    expected_ids = {"pending-purchase", "posted-purchase"} | ({"retained-purchase"} if retained else set())
    assert set(rows) == expected_ids
    assert len(result.rows) == result.summary.transaction_count == len(expected_ids)
    assert rows["pending-purchase"].allowance.disposition == Disposition.SUPERSEDED_PENDING
    posted = rows["posted-purchase"]
    assert posted.allowance.rule == _SHOPPING_RULE
    assert posted.allowance.effective_kind == Kind.FLEXIBLE
    assert posted.statement.amount_minor_units == 1_000
    if retained:
        purchase = rows["retained-purchase"]
        assert purchase.transaction.account_label == "Checking"
        assert purchase.allowance.disposition == Disposition.COUNTED
        assert purchase.allowance.rule_number == 1
        assert purchase.allowance.rule == _SHOPPING_RULE
    expected_spend = 3_500 if retained else 1_000
    assert result.summary.net_allowance_spend_minor_units == expected_spend
    for report in result.spending.recent.periods:
        assert report.recorded_spend_minor_units == expected_spend
        assert report.period.id.rolling_days is not None
        assert report.observed_daily_minor_units == expected_spend // report.period.id.rolling_days


@pytest.mark.parametrize("account_type", ["depository", "credit"])
async def test_relinked_account_uses_one_transaction_source_and_the_current_balance(
    connection: asyncpg.Connection, postgres_url: str, account_type: str
) -> None:
    now = datetime.now(UTC)
    today = now.date()
    cutoff = today - timedelta(days=2)
    await add_link(connection, "original-link", synced=now - timedelta(days=60))
    await add_link(connection, "replacement-link", synced=now)
    await add_account(connection, "plaid-before", "original-link", type=account_type)
    await add_account(connection, "plaid-after", "replacement-link", type=account_type)
    if account_type == "credit":
        await add_liability(connection, "plaid-before", "original-link", today)
        await add_liability(connection, "plaid-after", "replacement-link", cutoff - timedelta(days=2))
        await connection.execute("UPDATE public.accounts SET detached_at = NOW() WHERE account_id = 'plaid-before'")
    await connection.executemany(
        """INSERT INTO public.balance_snapshots (account_id, item_id, captured_at, current, iso_currency_code)
           VALUES ($1, $2, $3, $4, 'USD')""",
        [
            # The old ID supplied live balances beyond its transaction backfill cutoff.
            ("plaid-before", "original-link", now - timedelta(days=1), Decimal(100)),
            ("plaid-after", "replacement-link", now, Decimal(120)),
            ("plaid-before", "original-link", now, Decimal(900)),
        ],
    )
    old = partial(add_transaction, connection, "plaid-before", "original-link")
    new = partial(add_transaction, connection, "plaid-after", "replacement-link")
    prior_day = cutoff - timedelta(days=1)
    await old("kept-old", prior_day, Decimal(11), raw_json={"transaction_id": "kept-old"})
    await new("overlap-new", prior_day, Decimal(11), raw_json={"transaction_id": "overlap-new"})
    await old("overlap-old", cutoff, Decimal(23), raw_json={"transaction_id": "overlap-old"})
    await new("kept-new", cutoff, Decimal(23), raw_json={"transaction_id": "kept-new"})
    await old("past-pending", prior_day, Decimal(99), pending=True, raw_json={"transaction_id": "past-pending"})

    configuration = _allowance_configuration(
        activation_at=today - timedelta(days=10),
        spending_account_ids={"everyday"},
        cards=[CardConfig(account_id="everyday", label="Everyday", enabled=True)] if account_type == "credit" else [],
    )
    data = configuration.model_dump()
    data["account_mappings"] = {
        "everyday": {
            "current_plaid_account_id": "plaid-after",
            "label": "Everyday",
            "prior_transaction_sources": [{"plaid_account_id": "plaid-before", "transactions_before": cutoff}],
        }
    }
    portfolio_selectors = "asset_account_ids" if account_type == "depository" else "liability_account_ids"
    data["sustainability"] = {"portfolio": {"sources": {"plaid": {portfolio_selectors: ["everyday"]}}}}
    reader = SpendService(postgres_url, SpendConfiguration.model_validate(data), dashboard_url="https://spend.test")
    async with reader.lifespan():
        view = await reader.read_view()
        transactions = await reader.read_transactions()
        portfolio = await reader._read_current_portfolio(now)
        net_worth = await reader.read_net_worth()

    assert view.spending.status == "complete"
    assert view.spending.recent.last_synced_at == now
    assert view.spending.recent.periods[0].recorded_spend_minor_units == 3_400
    assert {row.transaction.details.transaction_id for row in transactions.rows} == {"kept-old", "kept-new"}
    assert {row.transaction.account_label for row in transactions.rows} == {"Everyday"}
    if account_type == "credit":
        assert view.cards[0].posted_minor_units == 3_400
    else:
        assert not view.cards
    assert portfolio.status == "ready"
    expected_net = 12_000 if account_type == "depository" else -12_000
    assert portfolio.net_minor_units == expected_net
    assert len(net_worth.account_labels) == 1
    assert [day.date for day in net_worth.days] == [today - timedelta(days=1), today]
    before, after = (day.totals for day in net_worth.days)
    assert before is not None
    assert before.net_minor_units == (10_000 if account_type == "depository" else -10_000)
    assert after is not None
    assert after.net_minor_units == expected_net


@pytest.mark.parametrize("activation_lookback", [2, 6])
async def test_missing_prior_source_marks_only_its_own_date_range(
    connection: asyncpg.Connection, postgres_url: str, activation_lookback: int
) -> None:
    now = datetime.now(UTC)
    today = now.date()
    first_cutoff = today - timedelta(days=6)
    second_cutoff = today - timedelta(days=3)
    await add_link(connection, "linked", synced=now)
    await add_account(connection, "first-id", "linked", type="depository")
    await add_account(connection, "current-id", "linked", type="depository")
    await add_transaction(
        connection, "first-id", "linked", "first-posting", first_cutoff - timedelta(days=2), Decimal(4)
    )
    await add_transaction(connection, "current-id", "linked", "current-posting", second_cutoff, Decimal(6))
    config = _allowance_configuration(
        activation_at=today - timedelta(days=activation_lookback), spending_account_ids={"everyday"}
    ).model_copy(
        update={
            "account_mappings": {
                "everyday": AccountMapping(
                    current_plaid_account_id="current-id",
                    prior_transaction_sources=[
                        PriorTransactionSource(plaid_account_id="gone-id", transactions_before=second_cutoff),
                        PriorTransactionSource(plaid_account_id="first-id", transactions_before=first_cutoff),
                    ],
                )
            }
        }
    )
    reader = SpendService(postgres_url, config, dashboard_url="https://spend.test")
    async with reader.lifespan():
        view = await reader.read_view()
        pace = await reader.read_pace_history(history_days=30)
    assert pace is not None
    coverage = {point.date: point.coverage_complete for point in pace.daily}
    assert coverage[first_cutoff - timedelta(days=1)]
    assert not coverage[first_cutoff]
    assert not coverage[second_cutoff - timedelta(days=1)]
    assert coverage[second_cutoff]
    assert coverage[today]
    assert view.spending.status in ("complete", "partial")
    assert view.spending.recent.last_synced_at == now
    if activation_lookback == 2:
        assert view.spending.status == "complete"
    else:
        assert view.spending.status == "partial"
        assert [issue.reason for issue in view.spending.account_issues] == ["history_missing"]


def test_mapping_rejects_duplicate_cutoff_and_direct_selection_of_mapped_id() -> None:
    cutoff = date(2025, 1, 1)
    first = PriorTransactionSource(plaid_account_id="first-id", transactions_before=cutoff)
    with pytest.raises(ValueError, match="distinct"):
        AccountMapping(
            current_plaid_account_id="current-id",
            prior_transaction_sources=[
                first,
                PriorTransactionSource(plaid_account_id="second-id", transactions_before=cutoff),
            ],
        )
    data = _allowance_configuration(activation_at=cutoff, spending_account_ids={"current-id"}).model_dump()
    data["account_mappings"] = {
        "everyday": AccountMapping(current_plaid_account_id="current-id", prior_transaction_sources=[first])
    }
    with pytest.raises(ValueError, match="logical account IDs"):
        SpendConfiguration.model_validate(data)
    data["account_mappings"]["a-second-account"] = AccountMapping(current_plaid_account_id="current-id")
    with pytest.raises(ValueError, match="source IDs must be unique"):
        SpendConfiguration.model_validate(data)


class _ConnectedRequest:
    async def is_disconnected(self) -> bool:
        return False


def test_quiet_stream_rechecks_coverage_when_a_sync_expires() -> None:
    now = datetime(2026, 12, 25, 8, tzinfo=UTC)
    config = _allowance_configuration(activation_at=now.date(), spending_account_ids={"checking"})
    assert config.allowance is not None
    service = SpendService("postgresql://unused", config, dashboard_url="https://spend.example.test")
    deadline = now + timedelta(minutes=5)
    synced = deadline - timedelta(hours=config.allowance.max_sync_age_hours)
    view = SpendView(
        generated_at=now,
        cards=[],
        spending=CompleteSpending(
            recent=RecentSpending(currency="USD", last_synced_at=synced, periods=[]),
            allowance=PendingAllowance(activation_at=now.date()),
        ),
    )
    assert not service.view_expired(view, deadline)
    assert service.view_expired(view, deadline + timedelta(seconds=1))


def test_spend_health_uses_source_coverage_not_view_age() -> None:
    service = SpendService(
        "postgresql://unused",
        SpendConfiguration(time_zone=_UTC_ZONE, cards=[]),
        dashboard_url="https://spend.example.test",
    )
    service.listening.set()
    observed_at = datetime(2020, 1, 1, tzinfo=UTC)
    current = SpendView(
        generated_at=datetime.now(UTC),
        cards=[],
        spending=CompleteSpending(
            recent=RecentSpending(currency="USD", last_synced_at=observed_at, periods=[]),
            allowance=PendingAllowance(activation_at=date(2026, 1, 1)),
        ),
    )
    health = _spend_health(current, service)
    assert health.status == "healthy"
    assert health.freshness == "current"
    assert health.observed_at == observed_at

    partial = current.model_copy(
        update={
            "spending": PartialSpending(
                account_issues=[
                    TransactionCoverageIssue(account_label="Checking", reason=TransactionCoverageReason.STALE)
                ],
                recent=RecentSpending(currency="USD", last_synced_at=None, periods=[]),
            )
        }
    )
    health = _spend_health(partial, service)
    assert health.status == "degraded"
    assert health.freshness == "stale"


async def test_event_stream_keeps_last_view_when_allowance_source_read_fails(monkeypatch: pytest.MonkeyPatch) -> None:
    service = SpendService(
        "postgresql://unused",
        SpendConfiguration(time_zone=_UTC_ZONE, cards=[]),
        dashboard_url="https://spend.example.test",
    )
    service.listening.set()
    now = datetime.now(UTC)
    failed = SpendView(
        generated_at=now, cards=[], spending=UnavailableSpending(reason="source_unavailable", account_issues=[])
    )
    recovered = SpendView(generated_at=now, cards=[], spending=UnconfiguredSpending())
    monkeypatch.setattr(service, "read_view", AsyncMock(side_effect=[failed, recovered]))
    async with aclosing(_event_stream(cast(Any, _ConnectedRequest()), service)) as stream:
        unavailable = await asyncio.wait_for(anext(stream), timeout=1)
        assert unavailable.startswith("event: health\n")
        assert json.loads(unavailable.partition("data: ")[2])["status"] == "unavailable"

        service._wake_subscribers()
        view_event = await asyncio.wait_for(anext(stream), timeout=1)
        assert view_event.startswith("event: view\n")
        healthy_event = await asyncio.wait_for(anext(stream), timeout=1)
        assert healthy_event.startswith("event: health\n")
        assert json.loads(healthy_event.partition("data: ")[2])["status"] == "healthy"
    assert not service._subscribers


async def test_event_stream_sends_initial_view_and_notification_update(
    connection: asyncpg.Connection, postgres_url: str
) -> None:
    today = datetime.now(UTC).date()
    await add_link(connection, "item-1", synced=datetime.now(UTC))
    await add_account(connection, "card-1", "item-1", type="credit")
    await add_liability(connection, "card-1", "item-1", today - timedelta(days=1))
    await add_transaction(connection, "card-1", "item-1", "purchase", today, Decimal("10.00"))
    service = SpendService(
        postgres_url,
        SpendConfiguration(time_zone=_UTC_ZONE, cards=[CardConfig(account_id="card-1", label="Test", enabled=True)]),
        dashboard_url="https://spend.example.test",
    )
    async with service.lifespan():
        await asyncio.wait_for(service.listening.wait(), timeout=10)
        async with aclosing(_event_stream(cast(Any, _ConnectedRequest()), service)) as stream:
            initial_event = await asyncio.wait_for(anext(stream), timeout=10)
            assert initial_event.startswith("event: view\n")
            initial = json.loads(initial_event.partition("data: ")[2])
            assert initial["cards"][0]["spend_minor_units"] == 1_000

            initial_health_event = await asyncio.wait_for(anext(stream), timeout=10)
            assert initial_health_event.startswith("event: health\n")
            initial_health = json.loads(initial_health_event.partition("data: ")[2])
            assert initial_health["source"] == "spend"
            assert initial_health["status"] == "healthy"

            service.listening.clear()
            service._wake_subscribers()
            disconnected = await asyncio.wait_for(anext(stream), timeout=10)
            assert disconnected.startswith("event: health\n")
            disconnected_health = json.loads(disconnected.partition("data: ")[2])
            assert disconnected_health["status"] == "unavailable"
            assert disconnected_health["freshness"] == "stale"

            service.listening.set()
            service._wake_subscribers()
            recovered = await asyncio.wait_for(anext(stream), timeout=10)
            assert recovered.startswith("event: view\n")
            recovered_health_event = await asyncio.wait_for(anext(stream), timeout=10)
            assert recovered_health_event.startswith("event: health\n")
            recovered_health = json.loads(recovered_health_event.partition("data: ")[2])
            assert recovered_health["status"] == "healthy"

            await connection.execute("UPDATE public.transactions SET amount = 25 WHERE transaction_id = 'purchase'")
            await connection.execute("SELECT pg_notify('plaid_spend_changed', '')")
            updated = json.loads((await asyncio.wait_for(anext(stream), timeout=10)).partition("data: ")[2])
            assert updated["cards"][0]["spend_minor_units"] == 2_500
    assert not service._subscribers


if __name__ == "__main__":
    pytest_bazel.main()
