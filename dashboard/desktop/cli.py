"""Unified terminal entry point. Both sections can be read independently."""

import argparse
import asyncio
import sys
from dataclasses import dataclass
from datetime import UTC, datetime

import httpx
from dbus_fast.aio import MessageBus
from rich.console import Console
from rich.text import Text

from aiquota.render.format import format_age
from aiquota.render.human import render_view
from dashboard.desktop import quota
from dashboard.desktop.bus import BUS_ERRORS, QUOTA, SPEND, StreamState, require_desktop
from finance.plaid.spend.desktop import cli as spend


def _shared_notice(states: list[StreamState]) -> tuple[str, str]:
    prompts = list(dict.fromkeys(state.prompt for state in states if state.prompt))
    common_error = states[0].detail if len(states) == 2 and states[0].detail == states[1].detail else ""
    if common_error:
        prompts.append(common_error)
    return " ".join(prompts), common_error


async def _session(command: str) -> None:
    require_desktop()
    bus = await MessageBus().connect()
    try:
        if command == "login":
            await QUOTA.call(bus, "Login")
            print("Finish signing in to Dashboard in your browser.")
            return
        states = [await address.state(bus) for address in (QUOTA, SPEND)]
        notice, common_error = _shared_notice(states)
        if notice:
            print(notice)
        for label, state in zip(("Quota", "Spending"), states, strict=True):
            error = state.detail if state.detail != common_error else ""
            print(f"{label}: {state.status}" + (f" · {error}" if error else ""))
    finally:
        bus.disconnect()


@dataclass(frozen=True)
class Section:
    title: str
    state: StreamState
    observed: datetime | None
    body: Text

    def render(self, now: datetime, common_error: str) -> Text:
        heading = Text(self.title, style="bold")
        if self.observed is None:
            heading.append(" · no cached data", style="dim")
        elif not self.state.live:
            age = format_age((now - self.observed).total_seconds())
            label = "cached" if self.state.prompt else "offline · cached"
            heading.append(f" · {label} {age} ago", style="dim")
        if self.state.detail and self.state.detail != common_error:
            heading.append(f" · {self.state.detail}", style="yellow")
        return Text("\n").join([heading, self.body]) if self.body else heading


async def _overview() -> None:
    sections = []
    try:
        quotas, state = await quota.read_snapshot()
        sections.append(
            Section(
                "AI quotas",
                state,
                quotas.fetched_at if quotas else None,
                render_view(quotas, details=False) if quotas else Text(),
            )
        )
    except (*BUS_ERRORS, ValueError, httpx.HTTPError) as exc:
        print(f"Quota unavailable: {exc}", file=sys.stderr)
    try:
        reading = await spend.read_snapshot()
        spending = reading.view
        lines = spend.summary_lines(spending, "7d", None, live=reading.state.live) if spending else []
        sections.append(
            Section("Spending", reading.state, spending.generated_at if spending else None, Text("\n".join(lines)))
        )
    except (*BUS_ERRORS, ValueError, httpx.HTTPError) as exc:
        print(f"Spending unavailable: {exc}", file=sys.stderr)

    notice, common_error = _shared_notice([section.state for section in sections])
    now = datetime.now(UTC)
    blocks = [Text(notice, style="yellow")] if notice else []
    blocks.extend(section.render(now, common_error) for section in sections)
    if blocks:
        Console().print(Text("\n\n").join(blocks), highlight=False)
    if not any(section.observed for section in sections):
        raise SystemExit(1)


def main() -> None:
    parser = argparse.ArgumentParser(
        description="Personal dashboard. Run dashboard quota --help or dashboard spend --help for options."
    )
    parser.add_argument("command", choices=("quota", "spend", "status", "login"), nargs="?")
    command = parser.parse_args(sys.argv[1:2]).command
    if command == "quota":
        quota.app(args=sys.argv[2:], prog_name="dashboard quota")
    elif command == "spend":
        spend.main(sys.argv[2:])
    else:
        parser.parse_args()
        try:
            asyncio.run(_session(command) if command else _overview())
        except BUS_ERRORS as exc:
            parser.exit(1, f"dashboard: {exc}\n")


if __name__ == "__main__":
    main()
