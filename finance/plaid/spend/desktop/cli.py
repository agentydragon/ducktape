"""Command-line client for the current Plaid Spend view."""

from __future__ import annotations

import argparse
import asyncio
import json
import os
import sys
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta, tzinfo
from decimal import ROUND_HALF_UP, Decimal
from typing import Any

import httpx
from babel.numbers import format_currency, get_currency_precision
from dbus_fast.aio import MessageBus
from dbus_fast.errors import DBusError
from sparklines import sparklines

from dashboard.desktop.bus import API_URL, BUS_ERRORS, SPEND, StreamState, machine_token, require_desktop
from finance.plaid.spend.allowance import ActiveAllowance
from finance.plaid.spend.desktop import cache
from finance.plaid.spend.models import CardView, RecentSpending, SpendingView, SpendView
from finance.plaid.spend.pace_history_models import PaceHistory

_call = SPEND.call
_state = SPEND.state


def _parser(prog: str | None = None) -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        prog=prog, description="Read your current Plaid card spend and flexible allowance."
    )
    parser.add_argument(
        "command",
        nargs="?",
        choices=("show", "status", "login"),
        default="show",
        help="show the current view (default), check the desktop client, or start sign-in",
    )
    parser.add_argument("--json", action="store_true", help="print the view as JSON")
    parser.add_argument("--details", action="store_true", help="show the full allowance and card details")
    parser.add_argument("--pace-window", choices=("7d", "30d"), default="7d", help="rolling average (default: 7d)")
    parser.add_argument(
        "--history-days", type=int, choices=(7, 14, 30), default=30, help="sparkline span (default: 30)"
    )
    parser.add_argument(
        "--scale", choices=("zero", "auto"), default="zero", help="sparkline lower bound (default: zero)"
    )
    parser.add_argument("--no-sparkline", action="store_true", help="omit the pace history")
    parser.add_argument(
        "--color", choices=("auto", "always", "never"), default="auto", help="status and sparkline colors"
    )
    return parser


def _format_money(minor_units: int | None, currency: str | None) -> str:
    if minor_units is None:
        return "Unavailable"
    if not isinstance(currency, str) or len(currency) != 3:
        return f"{minor_units} minor units"

    code = currency.upper()
    precision = get_currency_precision(code)
    amount = Decimal(minor_units).scaleb(-precision)
    digits = precision if amount and abs(amount) < 10 and amount != amount.to_integral_value() else 0
    pattern = "¤#,##0" + ("." + "0" * digits if digits else "")
    rounded = amount.quantize(Decimal(1).scaleb(-digits), rounding=ROUND_HALF_UP)
    return format_currency(rounded, code, pattern, locale="en_US", currency_digits=False)


def _card_title(card: CardView) -> str:
    title = card.label or card.account_name or "Card"
    if mask := card.mask:
        title += f" ···· {mask}"
    if institution := card.institution_name:
        title += f" ({institution})"
    return title


def _format_timestamp(value: datetime | None, *, now: datetime | None = None, tz: tzinfo | None = None) -> str:
    if value is None:
        return "unknown"
    current = (now or datetime.now().astimezone()).astimezone(tz)
    local = value.astimezone(tz)
    label = local.strftime("%b %-d")
    if local.year != current.year:
        label += local.strftime(", %Y")
    if abs(local.astimezone(UTC) - current.astimezone(UTC)) <= timedelta(days=14):
        label += local.strftime(", %H:%M")
    return label


def _format_allowance(allowance: ActiveAllowance, recent: RecentSpending) -> str:
    lines = ["", "Flexible allowance · advisory, not a bank limit"]
    currency = allowance.currency
    lines.append(f"  Available: {_format_money(allowance.available_minor_units, currency)}")
    lines.append(f"  Monthly credit: {_format_money(allowance.monthly_minor_units, currency)}")
    spent = next(
        (report.spend_minor_units for report in allowance.spend_periods if report.period.id == "credit_cycle"), None
    )
    lines.append(f"  Spent this credit cycle: {_format_money(spent, currency)}")
    lines.append(f"  Pending (included): {_format_money(allowance.pending_minor_units, currency)}")
    lines.append(f"  Provisional leash signal: {allowance.spending_signal.replace('_', ' ')}")
    for period_id, label, short_label in (("rolling_7d", "7-day", "7d"), ("rolling_30d", "30-day", "30d")):
        report = next((report for report in recent.periods if report.period.id == period_id), None)
        lines.append(
            f"  {label} recorded flexible pace: "
            f"{_format_money(report.observed_daily_minor_units if report else None, currency)}/day"
        )
        unmatched = report.unmatched_charges if report else None
        if unmatched and unmatched.count:
            lines.append(
                f"  {short_label} unmatched: {unmatched.count} ({_format_money(unmatched.amount_minor_units, currency)})"
            )
    lines.append(f"  Provisional leash rate: ~{_format_money(allowance.daily_reference_minor_units, currency)}/day")
    lines.append("  Leash capacity is not a sustainability target; unmatched purchases count as flexible.")
    lines.append("  History before activation informs pace but not the available balance.")
    lines.append(f"  Forecast basis: {allowance.forecast.basis_period.id.replace('_', ' ')}")
    lines.append(f"  Forecast signal: {allowance.forecast.alert_state.replace('_', ' ')}")
    lines.append(
        f"  Estimated balance before next credit: {_format_money(allowance.forecast.projected_cycle_end_minor_units, currency)}"
    )
    lines.append(f"  Next credit: {_format_timestamp(allowance.next_credit_at)}")
    if allowance.available_minor_units <= 0:
        exhaustion = "already exhausted"
    elif allowance.forecast.estimated_exhaustion_at:
        exhaustion = _format_timestamp(allowance.forecast.estimated_exhaustion_at)
    elif allowance.forecast.daily_pace_minor_units is None:
        exhaustion = "unknown (pace warming up)"
    elif allowance.forecast.daily_pace_minor_units == 0:
        exhaustion = "not projected (zero pace)"
    else:
        exhaustion = "unknown (forecast unavailable)"
    lines.append(f"  Projected exhaustion (no future credits): {exhaustion}")
    lines.append(
        f"  Oldest linked sync: {_format_timestamp(allowance.last_synced_at)} "
        "(last successful local Item sync; may be transactions-only, not a bank refresh)"
    )
    if allowance.note:
        lines.append(f"  {allowance.note}")
    return "\n".join(lines)


def _cached_notice(view: SpendView, status: str, color: bool) -> str:
    label = "Offline" if status in ("offline", "error", "connecting", "starting") else "Disconnected"
    if color:
        label = f"\x1b[90m● {label}\x1b[0m"
    return f"{label} · cached view from {_format_timestamp(view.generated_at)}"


def _connection_details(status: str, last_error: str) -> list[str]:
    if status == "ready":
        return []
    details = []
    state = StreamState(status, last_error)
    if state.prompt:
        return [state.message]
    if status in ("connecting", "starting"):
        details.append(f"Desktop client: {status}.")
    if last_error:
        details.append(last_error)
    return details


def _format_view(view: SpendView, status: str, last_error: str, *, color: bool = False) -> str:
    lines = [] if status == "ready" else [_cached_notice(view, status, color)]
    cards = view.cards
    spending = view.spending
    if spending.status == "complete" and spending.allowance.status == "active":
        lines.append(_format_allowance(spending.allowance, spending.recent))
    else:
        lines.extend(_nonactive_spending(spending))
    if spending.status != "unconfigured" and view.dashboard_url:
        lines.append(f"  Check a purchase / dashboard: {view.dashboard_url}")
    if not cards:
        lines.append("No card data is available.")
    else:
        lines.append(f"Plaid Spend · {len(cards)} card{'s' if len(cards) != 1 else ''}")
        if status == "ready":
            lines.append(f"View updated: {_format_timestamp(view.generated_at)}")

    for card in cards:
        currency = card.currency
        lines.extend(["", _card_title(card)])
        if card.statement_period.kind == "statement":
            lines.append(f"  Statement cycle starts: {card.statement_period.start.isoformat()}")
        elif card.statement_period.kind == "provisional":
            lines.append(
                f"  Since first recorded transaction: {card.statement_period.start.isoformat()} (statement date unavailable)"
            )
        else:
            lines.append("  Statement cycle: unavailable")

        spend = _format_money(card.spend_minor_units, currency)
        limit = "no limit set" if card.limit_minor_units is None else _format_money(card.limit_minor_units, currency)
        percent = card.spend_percent
        percent_text = f" · {percent:.1f}%" if percent is not None else ""
        lines.append(
            f"  Spend: {spend} / {limit}{percent_text}"
            if card.statement_period.kind == "statement"
            else f"  Recorded spend: {spend}"
        )

        posted = card.posted_minor_units
        pending = card.pending_minor_units
        if posted is not None or pending is not None:
            posted_text = _format_money(posted, currency) if posted is not None else "—"
            pending_text = _format_money(pending, currency) if pending is not None else "—"
            lines.append(f"  Posted: {posted_text} · Pending: {pending_text}")

        alert = str(card.alert_state or "unavailable").replace("_", " ").title()
        threshold = card.alert_threshold_percent
        if alert == "Warning" and isinstance(threshold, int):
            alert += f" · {threshold}% threshold"
        lines.append(f"  Alert: {alert}")
        lines.append(f"  Last synced: {_format_timestamp(card.last_synced_at)}")

    lines.extend(_connection_details(status, last_error))
    return "\n".join(lines)


def _sparkline(history: PaceHistory, window: str, days: int, scale: str, color: bool) -> str:
    selected = next((item for item in history.windows if item.period_id == f"rolling_{window}"), None)
    if selected is None:
        raise ValueError("history window unavailable")
    points = selected.points[-days:]
    values = [point.observed_daily_minor_units for point in points]
    values = [value if value is not None and value >= 0 else None for value in values]
    present = [value for value in values if value is not None]
    if len(present) < 2:
        return "Pace history lacks coverage"
    lower = 0 if scale == "zero" else min(present)
    upper = max(present)
    reference = history.daily_reference_minor_units
    chars = []
    graph = sparklines(values, minimum=lower, maximum=upper)[0]
    for point, value, char in zip(points, values, graph, strict=True):
        if value is None:
            chars.append("·")
            continue
        if color and reference > 0:
            code = (
                33
                if not point.coverage_complete
                else 31
                if value * 5 > reference * 6
                else 33
                if value > reference
                else 32
            )
            chars.append(f"\x1b[{code}m{char}\x1b[0m")
        else:
            chars.append(char)
    range_label = f"{_format_money(lower, history.currency)} to {_format_money(upper, history.currency)}/day"
    gaps = " · gaps: unknown" if len(present) != len(values) else ""
    prefix = f"{window} pace · last {len(values)} days: "
    line = f"{prefix}{''.join(chars)}  ({range_label}{gaps})"
    if any(not point.coverage_complete for point in points):
        marks = "".join("!" if not point.coverage_complete else " " for point in points)
        line += f"\n{' ' * len(prefix)}{marks}  (! incomplete coverage)"
    return line


def _recorded_lines(recent: RecentSpending) -> list[str]:
    lines = []
    for report in recent.periods:
        label = report.period.id.removeprefix("rolling_")
        total = _format_money(report.recorded_spend_minor_units, recent.currency)
        daily = report.observed_daily_minor_units
        pace = f"{_format_money(daily, recent.currency)}/day" if daily is not None else "pace unavailable"
        unmatched = report.unmatched_charges
        line = f"{label} recorded: {total} · {pace}"
        if unmatched and unmatched.count:
            line += f" · {unmatched.count} unmatched ({_format_money(unmatched.amount_minor_units, recent.currency)})"
        lines.append(line)
    return lines


def _nonactive_spending(spending: SpendingView) -> list[str]:
    match spending.status:
        case "partial":
            return [
                "Recorded flexible spending · partial coverage",
                *(issue.explanation() for issue in spending.account_issues),
                "Allowance balance and forecast unavailable",
                *_recorded_lines(spending.recent),
            ]
        case "unavailable":
            detail = (
                "The spending source could not be read."
                if spending.reason == "source_unavailable"
                else "No recent spending data is available."
            )
            return ["Spending unavailable", *(issue.explanation() for issue in spending.account_issues), detail]
        case "complete":
            if spending.allowance.status == "pending_activation":
                return [f"Allowance starts {spending.allowance.activation_at}", *_recorded_lines(spending.recent)]
    return []


def _allowance_summary(allowance: ActiveAllowance, recent: RecentSpending, window: str) -> list[str]:
    lines = [f"Available: {_format_money(allowance.available_minor_units, allowance.currency)} · advisory allowance"]
    report = next((p for p in recent.periods if p.period.id == f"rolling_{window}"), None)
    observed = report.observed_daily_minor_units if report else None
    reference = allowance.daily_reference_minor_units
    pace = f"{_format_money(observed, allowance.currency)}/day" if observed is not None else "unavailable"
    ratio = (
        f" · {round(observed * 100 / reference)}% of leash"
        if observed is not None and reference and reference > 0
        else ""
    )
    lines.append(f"{window} pace: {pace}{ratio} · leash ~{_format_money(reference, allowance.currency)}/day")
    if observed is not None and reference is not None and reference > 0:
        if observed * 5 > reference * 6:
            lines.append("Pace over 120% of leash")
        elif observed > reference:
            lines.append("Pace above leash")
    if report and report.unmatched_charges and report.unmatched_charges.count:
        unmatched = report.unmatched_charges
        lines.append(
            f"Unmatched: {unmatched.count} ({_format_money(unmatched.amount_minor_units, allowance.currency)})"
        )
    return lines


def _format_summary(
    view: SpendView, status: str, last_error: str, window: str, history_line: str | None, *, color: bool = False
) -> str:
    lines = ["Plaid Spend" if status == "ready" else f"Plaid Spend · {_cached_notice(view, status, color)}"]
    lines.extend(summary_lines(view, window, history_line, live=status == "ready"))
    lines.extend(_connection_details(status, last_error))
    return "\n".join(lines)


def summary_lines(view: SpendView, window: str, history_line: str | None, *, live: bool) -> list[str]:
    lines: list[str] = []
    spending = view.spending
    if spending.status == "complete" and spending.allowance.status == "active":
        lines.extend(_allowance_summary(spending.allowance, spending.recent, window))
    else:
        lines.extend(_nonactive_spending(spending))
    if history_line:
        lines.append(history_line)
    for card in view.cards:
        spend = _format_money(card.spend_minor_units, card.currency)
        if card.statement_period.kind == "statement":
            limit = (
                _format_money(card.limit_minor_units, card.currency)
                if card.limit_minor_units is not None
                else "no limit"
            )
            percent = f" · {card.spend_percent:.1f}%" if card.spend_percent is not None else ""
            lines.append(f"{_card_title(card)}: {spend} / {limit}{percent}")
        else:
            lines.append(f"{_card_title(card)}: recorded {spend} · statement cycle unavailable")
        if card.alert_state and card.alert_state not in ("normal", "unavailable"):
            lines.append(f"  Alert: {str(card.alert_state).replace('_', ' ')}")
    if not view.cards:
        lines.append("No card data is available.")
    if live:
        lines.append(f"View updated: {_format_timestamp(view.generated_at)}")
    sync_times = [card.last_synced_at for card in view.cards]
    if spending.status in ("complete", "partial"):
        sync_times.append(spending.recent.last_synced_at)
    if sync_times:
        present_syncs = [value for value in sync_times if value is not None]
        oldest = min(present_syncs) if len(present_syncs) == len(sync_times) else None
        lines.append(f"Oldest linked sync: {_format_timestamp(oldest)} (local; bank refresh unknown)")
    return lines


async def _history_line(
    bus: MessageBus | None, window: str, days: int, scale: str, color: bool, snapshot: dict[str, Any] | None = None
) -> str:
    try:
        if bus is None:
            history = cache.cached_history(snapshot or {})
            if history is None:
                return "Pace history unavailable"
            cached = True
        else:
            result = await _call(bus, "GetPaceHistory")
            if not result or not isinstance(result[0], str):
                raise ValueError("invalid history reply")
            payload = json.loads(result[0])
            history = PaceHistory.model_validate(payload)
            cached = payload.get("cached", False)
        line = _sparkline(history, window, days, scale, color)
        return f"{line}\nPace history cached from {_format_timestamp(history.generated_at)}" if cached else line
    except RuntimeError, ValueError, DBusError, OSError:
        return "Pace history unavailable"


@dataclass(frozen=True)
class SpendingSnapshot:
    raw: dict[str, Any]
    state: StreamState
    history_line: str | None = None

    @property
    def view(self) -> SpendView | None:
        return SpendView.model_validate(self.raw) if self.raw.get("generated_at") is not None else None


async def _direct(token: str, window: str, days: int, scale: str, sparkline: bool, color: bool) -> SpendingSnapshot:
    """Headless machine credentials must never fall back to the desktop user's cache."""
    async with httpx.AsyncClient(headers={"Authorization": f"Bearer {token}"}, timeout=15) as http:
        try:
            response = await http.get(f"{API_URL}/api/spend/v2/view")
        except httpx.LocalProtocolError:
            raise RuntimeError("Invalid dashboard HTTP request") from None
        response.raise_for_status()
        view = SpendView.model_validate_json(response.content)
        line = None
        if sparkline and view.spending.status != "unconfigured":
            try:
                history = await http.get(f"{API_URL}/api/spend/v1/pace-history")
                history.raise_for_status()
                line = _sparkline(PaceHistory.model_validate_json(history.content), window, days, scale, color)
            except ValueError, httpx.HTTPError:
                line = "Pace history unavailable"
        return SpendingSnapshot(response.json(), StreamState("ready"), line)


async def read_snapshot(
    *,
    window: str = "7d",
    history_days: int = 30,
    scale: str = "zero",
    show_sparkline: bool = False,
    color: bool = False,
) -> SpendingSnapshot:
    if token := machine_token():
        return await _direct(token, window, history_days, scale, show_sparkline, color)
    bus = None
    snapshot = None
    try:
        try:
            bus = await MessageBus().connect()
            state = await _state(bus)
            result = await _call(bus, "GetView")
            if not result or not isinstance(result[0], str):
                raise RuntimeError("Dashboard returned an invalid spending view")
            view = json.loads(result[0])
        except BUS_ERRORS as exc:
            view, snapshot = cache.read_cached_snapshot(cache.view_cache_path())
            if view is None:
                raise
            state = StreamState("offline", str(exc))

        if not isinstance(view, dict) or not isinstance(view.get("cards"), list):
            raise RuntimeError("Dashboard returned an invalid spending view")
        reading = SpendingSnapshot(view, state)
        if show_sparkline and (parsed := reading.view) and parsed.spending.status != "unconfigured":
            line = await _history_line(bus if snapshot is None else None, window, history_days, scale, color, snapshot)
            return SpendingSnapshot(view, state, line)
        return reading
    finally:
        if bus is not None:
            bus.disconnect()


async def _run(
    command: str,
    json_output: bool,
    *,
    details: bool = False,
    window: str = "7d",
    history_days: int = 30,
    scale: str = "zero",
    show_sparkline: bool = True,
    color: bool = False,
) -> None:
    if command != "show":
        require_desktop()
        bus = await MessageBus().connect()
        try:
            if command == "login":
                await _call(bus, "Login")
                print("Finish signing in to Dashboard in your browser.")
            else:
                state = await _state(bus)
                print(f"Status: {state.status}")
                if state.prompt or state.detail:
                    print(state.message)
        finally:
            bus.disconnect()
        return
    reading = await read_snapshot(
        window=window,
        history_days=history_days,
        scale=scale,
        show_sparkline=show_sparkline and not (details or json_output),
        color=color,
    )
    state = reading.state
    if json_output:
        if not state.live:
            generated = reading.raw.get("generated_at")
            note = f"cached view from {generated}" if generated else "no cached view"
            print(f"Spending: {state.message} · {note}", file=sys.stderr)
        print(json.dumps(reading.raw, indent=2, ensure_ascii=False))
        return
    view = reading.view
    if view is None:
        print(state.message)
        print("No cached spending data.")
    elif details:
        print(_format_view(view, state.status, state.error, color=color))
    else:
        print(_format_summary(view, state.status, state.error, window, reading.history_line, color=color))


def main(args: list[str] | None = None) -> None:
    options = _parser("dashboard spend" if args is not None else None).parse_args(args)
    try:
        color = options.color == "always" or (
            options.color == "auto" and sys.stdout.isatty() and "NO_COLOR" not in os.environ
        )
        asyncio.run(
            _run(
                options.command,
                options.json,
                details=options.details,
                window=options.pace_window,
                history_days=options.history_days,
                scale=options.scale,
                show_sparkline=not options.no_sparkline,
                color=color,
            )
        )
    except (*BUS_ERRORS, ValueError, httpx.HTTPError) as exc:
        print(f"plaid-spend: {exc}", file=sys.stderr)
        raise SystemExit(1) from exc


if __name__ == "__main__":
    main()
