"""Synthetic responses for the Spending page."""

from datetime import date, timedelta

from finance.plaid.spend.account_history import AccountHistory, CoverageGap, DocumentedHistory
from finance.plaid.spend.models import (
    CompleteSpending,
    PartialSpending,
    SpendingView,
    SpendView,
    TransactionCoverageIssue,
    TransactionCoverageReason,
)
from finance.plaid.spend.pace_history import pace_history
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.testing import dashboard, ledger


def with_detached_account(spending: SpendingView) -> PartialSpending:
    assert isinstance(spending, CompleteSpending)
    return PartialSpending(
        account_issues=[
            TransactionCoverageIssue(account_label="Example Checking", reason=TransactionCoverageReason.DETACHED)
        ],
        recent=spending.recent,
    )


def partial_view() -> SpendView:
    view = dashboard.spend_view()
    return view.model_copy(update={"spending": with_detached_account(view.spending)})


def history(days: int, *, partial: bool = False) -> PaceHistory:
    scenario = dashboard.scenario()
    assert scenario.configuration.allowance is not None
    return pace_history(
        scenario.configuration.allowance,
        scenario.transactions,
        time_zone=scenario.configuration.time_zone,
        now=ledger.NOW,
        last_synced_at=ledger.LAST_SYNCED,
        account_history={
            account: AccountHistory(
                coverage=DocumentedHistory(
                    complete_from=date(2025, 1, 1), source="Synthetic fixture", as_of=ledger.NOW.date()
                )
            )
            for account in scenario.configuration.allowance.spending_account_ids
        },
        history_days=days,
        coverage_gaps={ledger.CARD: [CoverageGap(ledger.NOW.date() - timedelta(days=4))]} if partial else None,
    )
