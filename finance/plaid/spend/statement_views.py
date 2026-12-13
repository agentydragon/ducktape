"""Project one card's statement totals and transaction effects from the same ledger."""

from datetime import datetime
from decimal import Decimal
from zoneinfo import ZoneInfo

from babel.numbers import get_currency_precision

from finance.plaid.spend.allowance import (
    AccountingPolicy,
    CreditTreatment,
    Transaction,
    accounting_disposition,
    prepare_accounting,
)
from finance.plaid.spend.configuration import CardConfig
from finance.plaid.spend.models import (
    AlertState,
    CardPeriod,
    CardView,
    ProvisionalCardPeriod,
    StatementCycle,
    StatementReason,
    UnavailableCardPeriod,
)
from finance.plaid.spend.rules import Kind

type StatementDecisions = dict[tuple[str, str], tuple[StatementReason, int]]


def _totals(
    transactions: list[Transaction],
    period: StatementCycle | ProvisionalCardPeriod,
    currency: str,
    time_zone: ZoneInfo,
    decisions: StatementDecisions | None,
) -> tuple[int, int]:
    prepared = prepare_accounting(
        transactions, time_zone=time_zone, today=period.through, minor_unit_precision=get_currency_precision(currency)
    )
    policy = AccountingPolicy(
        currency=currency,
        counted_kinds=frozenset(Kind),
        credits=CreditTreatment.ALL,
        honor_reversals=False,
        exclude_card_payments=True,
    )
    posted = pending = 0
    for entry in prepared.entries:
        transaction = entry.transaction
        # Apply the posting window after resolving pending replacements across the full input.
        if period.start <= transaction.date <= period.through:
            reason = StatementReason(accounting_disposition(entry, policy))
        else:
            reason = StatementReason.OUTSIDE_CYCLE
        amount = entry.amount_minor_units if reason == StatementReason.COUNTED else 0
        if decisions is not None:
            decisions[transaction.account_id, transaction.transaction_id] = (reason, amount)
        if transaction.pending:
            pending += amount
        else:
            posted += amount
    return posted, pending


def _limit_status(config: CardConfig, spend: int) -> tuple[Decimal | None, AlertState]:
    if config.limit_minor_units is None:
        return None, AlertState.NORMAL
    percent = Decimal(spend) * 100 / config.limit_minor_units
    if percent >= 100:
        return percent, AlertState.EXCEEDED
    if config.alert_threshold_percent is not None and percent >= config.alert_threshold_percent:
        return percent, AlertState.WARNING
    return percent, AlertState.NORMAL


def card_view(
    config: CardConfig,
    *,
    account_name: str,
    institution_name: str | None,
    mask: str | None,
    currency: str,
    last_synced_at: datetime | None,
    period: CardPeriod,
    transactions: list[Transaction],
    time_zone: ZoneInfo,
    decisions: StatementDecisions | None,
) -> CardView:
    """Report observed totals for provisional cards but only alert on a known statement cycle."""
    posted = pending = spend = None
    percent = None
    alert = AlertState.UNAVAILABLE
    if not isinstance(period, UnavailableCardPeriod):
        posted, pending = _totals(transactions, period, currency, time_zone, decisions)
        spend = posted + pending
        if isinstance(period, StatementCycle):
            percent, alert = _limit_status(config, spend)

    return CardView(
        account_id=config.account_id,
        label=config.label,
        account_name=account_name,
        institution_name=institution_name,
        mask=mask,
        currency=currency,
        statement_period=period,
        spend_minor_units=spend,
        posted_minor_units=posted,
        pending_minor_units=pending,
        limit_minor_units=config.limit_minor_units,
        alert_threshold_percent=config.alert_threshold_percent,
        spend_percent=percent,
        alert_state=alert,
        last_synced_at=last_synced_at,
    )
