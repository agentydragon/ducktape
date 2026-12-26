"""Synthetic desktop spend CLI display tests."""

import json
from datetime import UTC, date, datetime, timedelta, timezone
from decimal import Decimal
from pathlib import Path
from typing import cast
from zoneinfo import ZoneInfo

import pytest
import pytest_bazel
from syrupy.assertion import SnapshotAssertion

from dashboard.cache import spend as spend_cache
from dashboard.cli import spend
from dashboard.cli.spend import _format_money, _format_timestamp, _sparkline, format_details, summary_lines
from dashboard.dbus.session import SessionStatus, Snapshot, StreamState
from finance.plaid.spend.allowance import (
    AllowanceSpendPeriod,
    AllowanceView,
    ForecastView,
    PaceAlert,
    Period,
    PeriodId,
    RecordedPacePeriod,
    Status,
    UnmatchedCharges,
)
from finance.plaid.spend.models import (
    AlertState,
    CardView,
    CompleteSpending,
    PartialSpending,
    RecentSpending,
    SpendView,
    StatementCycle,
    TransactionCoverageIssue,
    TransactionCoverageReason,
    UnavailableSpending,
    UnconfiguredSpending,
)
from finance.plaid.spend.pace_history_models import PaceHistory, PaceHistoryPoint, PaceHistoryWindow

NOW = datetime(2026, 1, 31, 16, tzinfo=UTC)


def sample_card() -> CardView:
    return CardView(
        account_id="example-card",
        label="Sample card",
        account_name="Example card",
        institution_name="Example bank",
        mask="1234",
        currency="USD",
        statement_period=StatementCycle(start=date(2026, 1, 1), through=NOW.date()),
        spend_minor_units=1200,
        posted_minor_units=900,
        pending_minor_units=300,
        limit_minor_units=10000,
        alert_threshold_percent=80,
        spend_percent=Decimal("12.0"),
        alert_state=AlertState.NORMAL,
        last_synced_at=NOW,
    )


def sample_allowance() -> AllowanceView:
    return AllowanceView(
        time_zone="UTC",
        currency="USD",
        monthly_minor_units=10000,
        # Deliberately differs from the monthly-derived rate to prove the CLI displays the server field.
        daily_reference_minor_units=2345,
        activation_at=date(2026, 1, 31),
        available_minor_units=8800,
        next_credit_at=datetime(2026, 2, 28, tzinfo=UTC),
        posted_minor_units=900,
        pending_minor_units=300,
        review_minor_units=0,
        review_transaction_count=0,
        unmatched_refunds_minor_units=0,
        spend_periods=[
            AllowanceSpendPeriod(
                period=Period.for_id(PeriodId.CREDIT_CYCLE, NOW.date(), NOW.date()),
                counted_from=NOW.date(),
                spend_minor_units=1200,
            )
        ],
        recorded_pace_periods=[
            RecordedPacePeriod(
                period=Period.for_id(PeriodId.ROLLING_7D, NOW.date()),
                recorded_spend_minor_units=8_400,
                observed_daily_minor_units=1200,
                unmatched_charges=UnmatchedCharges(count=2, amount_minor_units=300),
            ),
            RecordedPacePeriod(
                period=Period.for_id(PeriodId.ROLLING_30D, NOW.date()),
                recorded_spend_minor_units=30_000,
                observed_daily_minor_units=1000,
            ),
        ],
        forecast=ForecastView(
            basis_period=Period.for_id(PeriodId.ROLLING_7D, NOW.date()),
            daily_pace_minor_units=1200,
            projected_cycle_end_minor_units=-200,
            estimated_exhaustion_at=datetime(2026, 2, 14, tzinfo=UTC),
            alert_state=PaceAlert.WARNING,
        ),
        spending_signal=PaceAlert.WARNING,
        last_synced_at=NOW,
    )


def sample_recent(allowance: AllowanceView) -> RecentSpending:
    return RecentSpending(currency=allowance.currency, last_synced_at=NOW, periods=allowance.recorded_pace_periods)


def active_spending(allowance: AllowanceView) -> CompleteSpending:
    return CompleteSpending(recent=sample_recent(allowance), allowance=allowance)


def test_formats_active_allowance_and_cards() -> None:
    output = format_details(
        SpendView(generated_at=NOW, cards=[sample_card()], spending=active_spending(sample_allowance()))
    )
    assert "Available: $88" in output
    assert "Monthly credit: $100" in output
    assert "Spent this credit cycle: $12" in output
    assert "Pending (included): $3" in output
    assert "Provisional leash signal: warning" in output
    assert "7-day recorded flexible pace: $12/day" in output
    assert "30-day recorded flexible pace: $10/day" in output
    assert "Provisional leash rate: ~$23/day" in output
    assert "7d unmatched: 2 ($3)" in output
    assert "Estimated balance before next credit:" in output
    assert "-$2" in output
    assert "Next credit:" in output
    assert "Projected exhaustion (no future credits):" in output
    assert "Oldest linked sync:" in output
    assert "Sample card" in output
    assert "$12 / $100 · 12.0%" in output


def test_compact_summary_preserves_pace_and_actionable_information() -> None:
    view = SpendView(generated_at=NOW, cards=[sample_card()], spending=active_spending(sample_allowance()))
    output = "\n".join(summary_lines(view, "7d", "history"))
    assert "Available: $88" in output
    assert "7d pace: $12/day · 51% of ~$23/day leash" in output
    assert "Unmatched: 2 ($3)" in output
    assert "Sample card" in output
    assert "history" in output
    assert "Monthly credit" not in output
    assert "Forecast basis" not in output


def test_compact_summary_does_not_hide_unknown_source_sync() -> None:
    card = sample_card().model_copy(update={"last_synced_at": None})
    view = SpendView(generated_at=NOW, cards=[card], spending=active_spending(sample_allowance()))
    assert "Oldest linked sync: unknown" in "\n".join(summary_lines(view, "7d", None))


def test_sparkline_scale_thresholds_gaps_and_history_span() -> None:
    values = [0, 100, 120, 121, None, 40, 50, 60]
    history = PaceHistory(
        generated_at=NOW,
        time_zone="UTC",
        currency="USD",
        status=Status.ACTIVE,
        last_synced_at=NOW,
        daily_reference_minor_units=100,
        windows=[
            PaceHistoryWindow(
                period_id=PeriodId.ROLLING_7D,
                points=[PaceHistoryPoint(date=NOW.date(), observed_daily_minor_units=v) for v in values],
            )
        ],
        issues=[],
    )
    graph = _sparkline(history, "7d", 7, "auto", True)
    assert "last 7 days" in graph
    assert "gaps: unknown" in graph
    assert "\x1b[32m" in graph
    assert "\x1b[33m" in graph
    assert "\x1b[31m" in graph
    assert _sparkline(history, "7d", 7, "zero", False) != _sparkline(history, "7d", 7, "auto", False)
    assert "\x1b[" not in _sparkline(history, "7d", 7, "zero", False)


@pytest.fixture
def history() -> PaceHistory:
    return PaceHistory(
        generated_at=NOW,
        time_zone="UTC",
        currency="USD",
        status=Status.ACTIVE,
        last_synced_at=NOW,
        daily_reference_minor_units=2345,
        windows=[
            PaceHistoryWindow(
                period_id=PeriodId.ROLLING_7D,
                points=[
                    PaceHistoryPoint(date=NOW.date() - timedelta(days=6 - i), observed_daily_minor_units=value)
                    for i, value in enumerate([900, 1200, 1600, None, 2200, 2500, 2800])
                ],
            )
        ],
        issues=[],
    )


async def test_compact_cli_snapshot(
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
    snapshot: SnapshotAssertion,
    history: PaceHistory,
) -> None:
    view = SpendView(generated_at=NOW, cards=[sample_card()], spending=active_spending(sample_allowance()))

    class Bus:
        async def connect(self) -> Bus:
            return self

        def disconnect(self) -> None:
            pass

    async def call(_bus: object, member: str) -> list[str]:
        return [history.model_dump_json() if member == "GetPaceHistory" else view.model_dump_json()]

    async def read(bus: object) -> Snapshot:
        state = StreamState(status="live", observed_at=NOW.timestamp())
        return Snapshot(
            SessionStatus(authentication="signed-in", quota=state, spend=state), "", (await call(bus, "GetSnapshot"))[0]
        )

    format_timestamp = spend._format_timestamp
    monkeypatch.setattr(spend, "MessageBus", Bus)
    monkeypatch.setattr(spend, "_call", call)
    monkeypatch.setattr(Snapshot, "read", read)
    monkeypatch.setattr(spend, "_format_timestamp", lambda value: format_timestamp(value, now=NOW, tz=UTC))
    await spend._run(False)
    assert capsys.readouterr().out.rstrip("\n") == snapshot


@pytest.mark.parametrize("daemon_available", [True, False])
async def test_offline_cli_retains_allowance_and_history(
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
    tmp_path: Path,
    history: PaceHistory,
    daemon_available: bool,
) -> None:
    generated = NOW + timedelta(days=1)
    view = SpendView(generated_at=generated, cards=[], spending=active_spending(sample_allowance())).model_dump(
        mode="json"
    )
    path = tmp_path / "view.json"
    monkeypatch.setattr(spend_cache, "view_cache_path", lambda: path)
    if not daemon_available:
        spend_cache.write_cached_snapshot(path, view, pace_history=history)

    class Bus:
        async def connect(self) -> Bus:
            if not daemon_available:
                raise OSError("no session bus")
            return self

        def disconnect(self) -> None:
            pass

    async def call(_bus: object, member: str) -> list[str]:
        if member == "GetPaceHistory":
            return [json.dumps({**history.model_dump(mode="json"), "cached": True})]
        assert member == "GetSnapshot"
        return [json.dumps(view)]

    async def read(bus: object) -> Snapshot:
        state = StreamState(
            status="offline",
            error="network down",
            observed_at=NOW.timestamp(),
            generated_at=generated.timestamp(),
            freshness="cached",
        )
        return Snapshot(SessionStatus(authentication="signed-in", quota=state, spend=state), "", json.dumps(view))

    monkeypatch.setattr(spend, "MessageBus", Bus)
    monkeypatch.setattr(spend, "_call", call)
    monkeypatch.setattr(Snapshot, "read", read)
    await spend._run(False)
    output = capsys.readouterr().out
    assert "offline · cached" in output.splitlines()[0]
    assert output.count("oldest reading") == 1
    assert output.count(f"View generated: {_format_timestamp(generated)}") == 1
    assert "Available: $88" in output
    assert "7d pace · last 7 days" in output
    assert "Pace history cached from" in output
    assert "\x1b[" not in output
    assert ("network down" if daemon_available else "no session bus") in output
    await spend._run(False, details=True, color=True)
    output = capsys.readouterr().out
    assert "\x1b[90m● offline" in output
    assert output.count("oldest reading") == 1
    assert output.count(f"View generated: {_format_timestamp(generated)}") == 1
    assert "Available: $88" in output
    await spend._run(True)
    result = capsys.readouterr()
    assert json.loads(result.out) == view
    assert "cached " in result.err
    if not daemon_available:
        unknown = SpendView(generated_at=generated, cards=[], spending=UnconfiguredSpending())
        spend_cache.write_cached_snapshot(path, unknown.model_dump(mode="json"), pace_history=None)
        await spend._run(False)
        output = capsys.readouterr().out
        assert "observation time unknown" in output
        assert "oldest reading" not in output
        assert output.count(f"View generated: {_format_timestamp(generated)}") == 1

        path.write_text("not JSON")
        with pytest.raises(RuntimeError, match="no session bus"):
            await spend._run(False)


async def test_partial_cli_marks_incomplete_history_without_color(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    view = SpendView(
        generated_at=NOW,
        cards=[],
        spending=PartialSpending(
            account_issues=[
                TransactionCoverageIssue(account_label="Example Checking", reason=TransactionCoverageReason.DETACHED)
            ],
            recent=sample_recent(sample_allowance()),
        ),
    )
    history = PaceHistory(
        generated_at=NOW,
        time_zone="UTC",
        currency="USD",
        status=Status.ACTIVE,
        last_synced_at=NOW,
        daily_reference_minor_units=2345,
        issues=[],
        windows=[
            PaceHistoryWindow(
                period_id=PeriodId.ROLLING_7D,
                points=[
                    PaceHistoryPoint(
                        date=NOW.date() - timedelta(days=2 - index),
                        observed_daily_minor_units=amount,
                        coverage_complete=index < 1,
                    )
                    for index, amount in enumerate((800, 1200, 1600))
                ],
            )
        ],
    )

    class Bus:
        async def connect(self) -> Bus:
            return self

        def disconnect(self) -> None:
            pass

    async def call(_bus: object, member: str) -> list[str]:
        return [history.model_dump_json() if member == "GetPaceHistory" else view.model_dump_json()]

    async def read(bus: object) -> Snapshot:
        state = StreamState(status="live", observed_at=NOW.timestamp())
        return Snapshot(
            SessionStatus(authentication="signed-in", quota=state, spend=state), "", (await call(bus, "GetSnapshot"))[0]
        )

    monkeypatch.setattr(spend, "MessageBus", Bus)
    monkeypatch.setattr(spend, "_call", call)
    monkeypatch.setattr(Snapshot, "read", read)
    await spend._run(False, color=False)
    output = capsys.readouterr().out
    assert "7d pace · last 3 days" in output
    assert "!!  (! incomplete coverage)" in output
    assert "Example Checking" in output
    assert "\x1b[" not in output


async def test_cli_history_failure_does_not_hide_current_view(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    view = SpendView(generated_at=NOW, cards=[sample_card()], spending=active_spending(sample_allowance())).model_dump(
        mode="json"
    )
    calls: list[str] = []

    class Bus:
        async def connect(self) -> Bus:
            return self

        def disconnect(self) -> None:
            pass

    async def call(_bus: object, member: str) -> list[str]:
        calls.append(member)
        if member == "GetPaceHistory":
            raise RuntimeError("offline")
        return [json.dumps(view)]

    async def read(bus: object) -> Snapshot:
        state = StreamState(status="live", observed_at=NOW.timestamp())
        return Snapshot(
            SessionStatus(authentication="signed-in", quota=state, spend=state), "", (await call(bus, "GetSnapshot"))[0]
        )

    monkeypatch.setattr(spend, "MessageBus", Bus)
    monkeypatch.setattr(spend, "_call", call)
    monkeypatch.setattr(Snapshot, "read", read)
    await spend._run(False)
    output = capsys.readouterr().out
    assert "Available: $88" in output
    assert "Pace history unavailable" in output
    assert calls == ["GetSnapshot", "GetPaceHistory"]
    calls.clear()
    await spend._run(True)
    assert json.loads(capsys.readouterr().out) == view
    assert calls == ["GetSnapshot"]


async def test_history_response_uses_shared_wire_model(monkeypatch: pytest.MonkeyPatch) -> None:
    payload = {
        "generated_at": NOW.isoformat(),
        "time_zone": "UTC",
        "currency": "USD",
        "status": "active",
        "last_synced_at": NOW.isoformat(),
        "daily_reference_minor_units": 100,
        "windows": [
            {
                "period_id": "rolling_7d",
                "points": [
                    {"date": NOW.date().isoformat(), "observed_daily_minor_units": 100},
                    {"date": NOW.date().isoformat(), "observed_daily_minor_units": 120},
                ],
            }
        ],
        "issues": [],
    }

    async def call(_bus: object, _member: str) -> list[str]:
        return [json.dumps(payload)]

    monkeypatch.setattr(spend, "_call", call)
    bus = cast(spend.MessageBus, object())
    assert "last 2 days" in await spend._history_line(bus, "7d", 30, "zero", False)
    del payload["generated_at"]
    assert await spend._history_line(bus, "7d", 30, "zero", False) == "Pace history unavailable"


def test_cli_distinguishes_unknown_and_zero_pace_forecasts() -> None:
    allowance = sample_allowance()
    warming_forecast = allowance.forecast.model_copy(
        update={
            "daily_pace_minor_units": None,
            "projected_cycle_end_minor_units": None,
            "estimated_exhaustion_at": None,
            "alert_state": PaceAlert.UNAVAILABLE,
        }
    )
    warming = allowance.model_copy(update={"forecast": warming_forecast, "spending_signal": PaceAlert.UNAVAILABLE})
    warming_output = format_details(SpendView(generated_at=NOW, cards=[], spending=active_spending(warming)))
    assert "Projected exhaustion (no future credits): unknown (pace warming up)" in warming_output
    assert "no recent spend" not in warming_output

    zero_forecast = allowance.forecast.model_copy(
        update={
            "daily_pace_minor_units": 0,
            "projected_cycle_end_minor_units": allowance.available_minor_units,
            "estimated_exhaustion_at": None,
            "alert_state": PaceAlert.NORMAL,
        }
    )
    zero_pace = allowance.model_copy(update={"forecast": zero_forecast, "spending_signal": PaceAlert.NORMAL})
    zero_output = format_details(SpendView(generated_at=NOW, cards=[], spending=active_spending(zero_pace)))
    assert "Projected exhaustion (no future credits): not projected (zero pace)" in zero_output

    missing_projection = zero_forecast.model_copy(update={"daily_pace_minor_units": 1})
    inconsistent = allowance.model_copy(update={"forecast": missing_projection})
    inconsistent_output = format_details(SpendView(generated_at=NOW, cards=[], spending=active_spending(inconsistent)))
    assert "Projected exhaustion (no future credits): unknown (forecast unavailable)" in inconsistent_output

    exhausted = allowance.model_copy(update={"available_minor_units": 0})
    exhausted_output = format_details(SpendView(generated_at=NOW, cards=[], spending=active_spending(exhausted)))
    assert "Projected exhaustion (no future credits): already exhausted" in exhausted_output


def test_formats_partial_spending_in_both_cli_views() -> None:
    view = SpendView(
        generated_at=NOW,
        cards=[sample_card()],
        spending=PartialSpending(
            account_issues=[
                TransactionCoverageIssue(account_label="Example Checking", reason=TransactionCoverageReason.DETACHED)
            ],
            recent=sample_recent(sample_allowance()),
        ),
    )
    for output in (format_details(view), "\n".join(summary_lines(view, "7d", None))):
        assert "Recorded flexible spending · partial coverage" in output
        assert "Example Checking is missing from the latest Plaid account list." in output
        assert "7d recorded: $84 · $12/day · 2 unmatched ($3)" in output
        assert "30d recorded: $300 · $10/day" in output
        assert "Available:" not in output
        assert "Sample card" in output


def test_formats_unavailable_spending_without_inventing_balance() -> None:
    view = SpendView(
        generated_at=NOW, cards=[], spending=UnavailableSpending(reason="no_usable_data", account_issues=[])
    )
    output = format_details(view)
    assert "No recent spending data is available." in output
    assert "Available:" not in output
    assert "No card data is available." in output


def test_without_allowance_keeps_existing_card_output() -> None:
    output = format_details(SpendView(generated_at=NOW, cards=[sample_card()], spending=UnconfiguredSpending()))
    assert "Sample card" in output
    assert "Spend: $12" in output
    assert "Flexible allowance" not in output


def test_card_percent_uses_decimal_json_string() -> None:
    payload = sample_card().model_dump(mode="json")

    assert payload["spend_percent"] == "12.0"
    assert CardView.model_validate(payload).spend_percent == Decimal("12.0")


@pytest.mark.parametrize(
    ("minor_units", "expected"),
    [
        (0, "$0"),
        (1, "$0.01"),
        (-1, "-$0.01"),
        (49, "$0.49"),
        (50, "$0.50"),
        (300, "$3"),
        (999, "$9.99"),
        (1000, "$10"),
        (1250, "$13"),
        (1299, "$13"),
        (-1299, "-$13"),
    ],
)
def test_compact_money_preserves_nonzero_sign(minor_units: int, expected: str) -> None:
    assert _format_money(minor_units, "USD") == expected


def test_summary_timestamps_use_viewer_zone_and_conditional_precision() -> None:
    zone = timezone(timedelta(hours=-8))
    now = datetime(2026, 12, 20, 20, tzinfo=UTC)
    assert _format_timestamp(now + timedelta(days=14), now=now, tz=zone) == "Jan 3, 2027, 12:00"
    assert _format_timestamp(now + timedelta(days=14, seconds=1), now=now, tz=zone) == "Jan 3, 2027"
    assert _format_timestamp(now - timedelta(days=1), now=now, tz=zone) == "Dec 19, 12:00"
    assert _format_timestamp(None, now=now, tz=zone) == "unknown"


def test_compact_money_uses_currency_precision() -> None:
    assert _format_money(9, "JPY") == "¥9"
    assert _format_money(1, "KWD") == "KWD0.001"


def test_timestamp_cutoff_is_elapsed_time_across_dst() -> None:
    zone = ZoneInfo("America/Los_Angeles")
    now = datetime(2026, 3, 1, 20, tzinfo=UTC)
    assert _format_timestamp(now + timedelta(days=14), now=now, tz=zone) == "Mar 15, 13:00"
    assert _format_timestamp(now + timedelta(days=14, seconds=1), now=now, tz=zone) == "Mar 15"


if __name__ == "__main__":
    pytest_bazel.main()
