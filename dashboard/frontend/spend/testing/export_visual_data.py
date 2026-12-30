"""Write the API responses that the Spend visual suites mount or serve."""

import argparse
import json
from datetime import UTC, datetime
from pathlib import Path

from dashboard.aiquota.models import AllQuotas, FetchSuccess, ProviderFetch, ProviderQuota, QuotaWindow
from dashboard.aiquota.render.view_model import AllQuotasView, to_view
from dashboard.frontend.spend.testing import net_worth, spending, sustainability, transactions
from finance.plaid.spend.allowance import PeriodId, TransactionPeriodId
from finance.plaid.spend.models import SpendTransactionsView, SpendView
from finance.plaid.spend.pace_history_models import PaceHistory
from finance.plaid.spend.reconciliation import ReportStatus
from finance.plaid.spend.sustainability import SustainabilityView
from finance.plaid.spend.testing import dashboard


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
    return view.model_copy(update={"spending": spending.with_detached_account(view.spending)})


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


def spending_scenarios() -> dict[str, dict[str, object]]:
    """What the page shows together: a view, when it was observed, and the chart history by number of days."""

    def scenario(view: SpendView, histories: dict[int, PaceHistory]) -> dict[str, object]:
        return {
            "view": view.model_dump(mode="json"),
            "observed_at": view.observed_at.isoformat() if view.observed_at else None,
            "history": {days: history.model_dump(mode="json") for days, history in histories.items()},
        }

    histories = {days: spending.history(days) for days in (7, 30, 90, 365)}
    return {
        "ready": scenario(dashboard.spend_view(), histories),
        "warmup": scenario(dashboard.spend_view(warmup=True), histories),
        "partial": scenario(spending.partial_view(), {30: spending.history(30, partial=True)}),
    }


def quota_view() -> AllQuotasView:
    """The AI quotas beside the Spend view on the overview, fetched when the suites' clock stands."""
    now = datetime(2026, 10, 15, tzinfo=UTC)
    window = QuotaWindow(used_percent=30, reset_seconds=9000, window_seconds=18000)
    codex = ProviderFetch(fetched_at=now, result=FetchSuccess(windows=[window]))
    return to_view(AllQuotas(fetched_at=now, providers=[ProviderQuota(provider="codex", last_output=codex)]), now)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    directory = parser.parse_args().directory
    for name, data in {
        "configuration": dashboard.configuration().model_dump(mode="json"),
        "net_worth": net_worth.history().model_dump(mode="json"),
        "quota": quota_view().model_dump(mode="json"),
        "spending": spending_scenarios(),
        "sustainability": sustainability_scenarios(),
        "transactions": transaction_scenarios(),
    }.items():
        (directory / f"{name}.json").write_text(json.dumps(data, indent=2) + "\n")


if __name__ == "__main__":
    main()
