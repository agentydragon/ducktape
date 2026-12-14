"""Synthetic dashboard responses for Spend visual tests."""

from __future__ import annotations

from dataclasses import dataclass
from datetime import date
from zoneinfo import ZoneInfo

from finance.plaid.spend.allowance import (
    AllowancePolicy,
    AnalysisCategory,
    EstimatePeriodId,
    PeriodId,
    Transaction,
    TransactionDecision,
    calculate,
)
from finance.plaid.spend.configuration import CardConfig, SpendConfiguration, configuration_view
from finance.plaid.spend.models import (
    CompleteSpending,
    ProvisionalCardPeriod,
    RecentSpending,
    SpendConfigurationView,
    SpendView,
    StatementCycle,
)
from finance.plaid.spend.reconciliation_views import allowance_view
from finance.plaid.spend.rules import (
    AllOf,
    AmountExact,
    AmountSign,
    AnyOf,
    DateRange,
    FieldExact,
    Kind,
    NameContains,
    NamePrefix,
    ReversalPair,
    Rule,
    RuleScope,
)
from finance.plaid.spend.statement_views import StatementDecisions, card_view
from finance.plaid.spend.testing import ledger

RULES = [
    Rule(
        condition=AllOf(
            conditions=[
                NameContains(field="name", substring="EXAMPLE FUNDING"),
                DateRange(start=date(2026, 10, 3), end=date(2026, 10, 3)),
            ]
        ),
        kind=Kind.EXCLUDED,
        scope=RuleScope.ONE_OFF,
        id="example-funding-transfer",
        description="Own-account funding leg, confirmed by the owner 2026-10-04.",
    ),
    Rule(
        condition=AllOf(
            conditions=[
                NameContains(field="name", substring="EXAMPLE OWN ACCOUNT TRANSFER"),
                DateRange(start=date(2026, 10, 11), end=date(2026, 10, 11)),
            ]
        ),
        kind=Kind.EXCLUDED,
        scope=RuleScope.ONE_OFF,
        id="example-own-account-leg",
        analysis_category="own_transfers",
        description="Second leg of one own-account transfer, confirmed by the owner 2026-10-12.",
    ),
    Rule(
        condition=NamePrefix(field="name", prefix="EXAMPLE OWN ACCOUNT"),
        kind=Kind.REVIEW,
        analysis_category="own_transfers",
        description="Synthetic rule classification retained as context for the reversal.",
    ),
    Rule(
        condition=NamePrefix(field="name", prefix="EXAMPLE OWN TRANSFER"),
        kind=Kind.EXCLUDED,
        analysis_category="own_transfers",
        description="Synthetic own-account transfer excluded from the allowance.",
    ),
    Rule(
        condition=NamePrefix(field="name", prefix="EXAMPLE TAX"),
        kind=Kind.EXCLUDED,
        analysis_category="taxes",
        description="Synthetic tax payment accounted for separately.",
    ),
    Rule(
        condition=NamePrefix(field="name", prefix="UPS"),
        kind=Kind.FIXED,
        analysis_category="shipping",
        description="Required document shipping for a synthetic example.",
    ),
    Rule(
        condition=NamePrefix(field="name", prefix="EXAMPLE TRAVEL"),
        kind=Kind.FLEXIBLE,
        analysis_category="travel",
        description="Synthetic discretionary trip purchase.",
    ),
    Rule(condition=NamePrefix(field="name", prefix="EXAMPLE GROCERIES"), kind=Kind.FLEXIBLE),
    Rule(condition=NamePrefix(field="name", prefix="EXAMPLE PURCHASE"), kind=Kind.FLEXIBLE),
    Rule(
        condition=AllOf(
            conditions=[
                AmountSign(sign="negative"),
                AnyOf(
                    conditions=[
                        NamePrefix(field="name", prefix="EXAMPLE"),
                        FieldExact(field="merchant_category_code", value="5812"),
                    ]
                ),
            ]
        ),
        kind=Kind.REVIEW,
        analysis_category="refund_review",
        description="Unverified credit; inspect the earlier purchase before netting it.",
    ),
]


def full_reversal_pair() -> ReversalPair:
    return ReversalPair(
        id="example-full-reversal",
        description="Synthetic example of a fully reversed purchase.",
        original=AllOf(
            conditions=[
                NameContains(field="name", substring="EXAMPLE OWN ACCOUNT TRANSFER"),
                AmountExact(value="120.00"),
                DateRange(start=date(2026, 10, 11), end=date(2026, 10, 11)),
            ]
        ),
        reversal=AllOf(
            conditions=[
                NameContains(field="name", substring="EXAMPLE OWN ACCOUNT REVERSAL"),
                AmountExact(value="-120.00"),
                DateRange(start=date(2026, 10, 12), end=date(2026, 10, 12)),
            ]
        ),
    )


def unresolved_reversal_pair() -> ReversalPair:
    return ReversalPair(
        id="example-reversal-needs-review",
        description="Synthetic selector with no matching original transaction.",
        original=AllOf(
            conditions=[
                NameContains(field="name", substring="EXAMPLE MISSING ORIGINAL"),
                AmountExact(value="15.50"),
                DateRange(start=date(2026, 10, 7), end=date(2026, 10, 7)),
            ]
        ),
        reversal=AllOf(
            conditions=[
                NameContains(field="name", substring="EXAMPLE MISSING REVERSAL"),
                AmountExact(value="-15.50"),
                DateRange(start=date(2026, 10, 8), end=date(2026, 10, 8)),
            ]
        ),
    )


def policy(*, warmup: bool = False, monthly_minor_units: int = 70000) -> AllowancePolicy:
    return AllowancePolicy(
        monthly_minor_units=monthly_minor_units,
        activation_at=ledger.NOW.date() if warmup else date(2026, 9, 25),
        spending_account_ids={"warmup-checking"} if warmup else {ledger.CARD, ledger.CHECKING},
        currency="USD",
        max_sync_age_hours=72,
        forecast_basis_period_id=PeriodId.ROLLING_7D,
        rules=RULES,
        reversal_pairs=[] if warmup else [full_reversal_pair(), unresolved_reversal_pair()],
        analysis_categories={
            "unclassified": AnalysisCategory(label="Unclassified", color="#D97706"),
            "refund_review": AnalysisCategory(label="Refund review", color="#B45309"),
            "shipping": AnalysisCategory(label="Document shipping", color="#0F766E"),
            "travel": AnalysisCategory(label="Holiday travel", color="#7C3AED"),
            "own_transfers": AnalysisCategory(label="Own-account transfers", color="#64748B"),
            "taxes": AnalysisCategory(label="Taxes", color="#B45309"),
        },
    )


@dataclass(frozen=True)
class Scenario:
    configuration: SpendConfiguration
    transactions: list[Transaction]
    decisions: list[TransactionDecision]
    statement_decisions: StatementDecisions
    view: SpendView


def scenario(
    warmup: bool = False,
    estimate_period_id: EstimatePeriodId | None = None,
    *,
    monthly_minor_units: int = 70000,
    transaction_ids: set[str] | None = None,
) -> Scenario:
    configuration = spend_configuration(warmup=warmup, monthly_minor_units=monthly_minor_units)
    transactions = ledger.transactions()
    if transaction_ids is not None:
        transactions = [tx for tx in transactions if tx.transaction_id in transaction_ids]
    decisions: list[TransactionDecision] = []
    assert configuration.allowance is not None
    allowance = allowance_view(
        calculate(
            configuration.allowance,
            transactions,
            time_zone=configuration.time_zone,
            now=ledger.NOW,
            last_synced_at=ledger.LAST_SYNCED,
            estimate_period_id=estimate_period_id,
            decisions=decisions,
        )
    )
    statement_decisions: StatementDecisions = {}
    configured_cards = {card.account_id: card for card in configuration.cards}
    cards = [
        card_view(
            configured_cards[account_id],
            account_name=ledger.ACCOUNT_LABELS[account_id],
            institution_name=institution,
            mask=mask,
            currency="USD",
            last_synced_at=ledger.LAST_SYNCED,
            period=period,
            transactions=[tx for tx in transactions if tx.account_id == account_id],
            time_zone=configuration.time_zone,
            decisions=statement_decisions,
        )
        for account_id, institution, mask, period in (
            (ledger.CARD, "Sample Bank", "0000", StatementCycle(start=date(2026, 10, 1), through=ledger.NOW.date())),
            (
                ledger.NEW_CARD,
                "Sample Credit Union",
                "1111",
                ProvisionalCardPeriod(start=date(2026, 10, 10), through=ledger.NOW.date()),
            ),
        )
    ]
    return Scenario(
        configuration=configuration,
        transactions=transactions,
        decisions=decisions,
        statement_decisions=statement_decisions,
        view=SpendView(
            generated_at=ledger.NOW,
            spending=CompleteSpending(
                recent=RecentSpending(
                    currency=allowance.currency,
                    last_synced_at=allowance.last_synced_at,
                    periods=allowance.recorded_pace_periods,
                ),
                allowance=allowance,
            ),
            cards=cards,
        ),
    )


def spend_view(
    warmup: bool = False, estimate_period_id: EstimatePeriodId | None = None, *, monthly_minor_units: int = 70000
) -> SpendView:
    return scenario(warmup, estimate_period_id, monthly_minor_units=monthly_minor_units).view


def spend_configuration(*, warmup: bool = False, monthly_minor_units: int = 70000) -> SpendConfiguration:
    return SpendConfiguration(
        time_zone=ZoneInfo("UTC"),
        cards=[
            CardConfig(
                account_id=ledger.CARD, label=ledger.ACCOUNT_LABELS[ledger.CARD], enabled=True, limit_minor_units=100000
            ),
            CardConfig(
                account_id=ledger.NEW_CARD,
                label=ledger.ACCOUNT_LABELS[ledger.NEW_CARD],
                enabled=True,
                limit_minor_units=100000,
            ),
        ],
        allowance=policy(warmup=warmup, monthly_minor_units=monthly_minor_units),
        account_labels={} if warmup else {ledger.CHECKING: ledger.ACCOUNT_LABELS[ledger.CHECKING]},
    )


def configuration() -> SpendConfigurationView:
    return configuration_view(spend_configuration())
