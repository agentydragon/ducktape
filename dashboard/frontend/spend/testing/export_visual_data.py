"""Write the API responses that the Spend visual suites mount or serve."""

import argparse
import json
from pathlib import Path

from dashboard.frontend.spend.testing import sustainability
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


def sustainability_scenarios() -> dict[str, object]:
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


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--sustainability", type=Path, required=True)
    args = parser.parse_args()
    args.sustainability.write_text(json.dumps(sustainability_scenarios(), indent=2) + "\n")


if __name__ == "__main__":
    main()
