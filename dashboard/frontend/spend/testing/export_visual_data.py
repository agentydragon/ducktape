"""Write the API responses that the Spend visual suites mount or serve."""

import argparse
import json
from pathlib import Path

from dashboard.frontend.spend.testing import sustainability, transactions
from finance.plaid.spend.allowance import PeriodId, TransactionPeriodId
from finance.plaid.spend.models import (
    CompleteSpending,
    PartialSpending,
    SpendTransactionsView,
    TransactionCoverageIssue,
    TransactionCoverageReason,
)
from finance.plaid.spend.reconciliation import ReportStatus
from finance.plaid.spend.sustainability import SustainabilityView


def _provisional() -> SustainabilityView:
    view = sustainability.view("provisional")
    return sustainability.with_history(view, view.history[-1:])


def _provisional_history_point() -> SustainabilityView:
    """A ready estimate whose only history point is provisional."""
    view = sustainability.view()
    return sustainability.with_history(
        view,
        [view.history[-1].model_copy(update={"status": ReportStatus.PROVISIONAL})],
        issues=[
            "Historical chart: Review the unverified reversal and confirm its classification before relying on this point."
        ],
    )


def sustainability_scenarios() -> dict[str, dict[str, object]]:
    windows = {
        "all_windows": [sustainability.window(days) for days in (30, 90, 365)],
        "ready": [sustainability.view()],
        "low_draw": [sustainability.view("low_draw")],
        "stale": [sustainability.view("stale")],
        "tax_unmodeled": [sustainability.view("tax_unmodeled")],
        "unavailable": [sustainability.view("unavailable")],
        "provisional": [_provisional()],
        "provisional_history_point": [_provisional_history_point()],
        "single_point": sustainability.single_point_windows(),
        "missing_yearly_history": [
            sustainability.window(30),
            sustainability.view(),
            sustainability.with_history(sustainability.view(window_days=365), []),
        ],
        "partial_window": [sustainability.partial_window()],
        "partial_account_history": [sustainability.with_partial_account_history()],
        "historical_coverage_gap": [sustainability.with_historical_coverage_gap()],
    }
    return {name: sustainability.dashboard(*views).model_dump(mode="json") for name, views in windows.items()}


def _incomplete_coverage() -> SpendTransactionsView:
    view = transactions.view()
    assert isinstance(view.spending, CompleteSpending)
    return view.model_copy(
        update={
            "spending": PartialSpending(
                account_issues=[
                    TransactionCoverageIssue(
                        account_label="Example Checking", reason=TransactionCoverageReason.DETACHED
                    )
                ],
                recent=view.spending.recent,
            )
        }
    )


def transaction_scenarios() -> dict[str, dict[str, object]]:
    def ledger(
        *periods: TransactionPeriodId, transaction_ids: set[str] | None = None
    ) -> dict[TransactionPeriodId, SpendTransactionsView]:
        return {period: transactions.project_ledger(period, transaction_ids=transaction_ids) for period in periods}

    ledgers: dict[str, dict[TransactionPeriodId, SpendTransactionsView]] = {
        "all": ledger(PeriodId.ROLLING_7D, PeriodId.ROLLING_30D, PeriodId.CREDIT_CYCLE),
        "incomplete_coverage": {PeriodId.ROLLING_30D: _incomplete_coverage()},
        "shipping_and_cafe": ledger(PeriodId.ROLLING_30D, PeriodId.CREDIT_CYCLE, transaction_ids={"shipping", "cafe"}),
        "full_reversal": ledger(PeriodId.ROLLING_30D, transaction_ids={"reversed-original", "reversal"}),
    }
    return {
        name: {period: view.model_dump(mode="json") for period, view in views.items()}
        for name, views in ledgers.items()
    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sustainability", type=Path, required=True)
    parser.add_argument("--transactions", type=Path, required=True)
    args = parser.parse_args()
    for path, scenarios in (
        (args.sustainability, sustainability_scenarios()),
        (args.transactions, transaction_scenarios()),
    ):
        path.write_text(json.dumps(scenarios, indent=2) + "\n")


if __name__ == "__main__":
    main()
