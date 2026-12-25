"""One desktop session with independent quota and spending views."""

import asyncio
import json
import os
import sys
from dataclasses import dataclass
from typing import Any

import httpx
import typer
from dbus_fast.aio import MessageBus
from rich.console import Console
from rich.text import Text

from dashboard.cli import quota, spend
from dashboard.cli.quota_text import render_view
from dashboard.client import require_desktop
from dashboard.dbus.session import BUS_ERRORS, SESSION, SessionStatus, Snapshot, StreamState


def _shared_notice(states: list[StreamState]) -> tuple[str, str]:
    prompts = list(dict.fromkeys(state.prompt for state in states if state.prompt))
    common_error = states[0].detail if len(states) == 2 and states[0].detail == states[1].detail else ""
    if common_error:
        prompts.append(common_error)
    return " ".join(prompts), common_error


async def _session(command: str, json_output: bool) -> None:
    require_desktop()
    bus = await MessageBus().connect()
    try:
        if command != "GetStatus":
            await SESSION.call(bus, command)
        if command == "Logout":
            print("Signed out of Dashboard on this desktop. Cached readings were kept.")
            return
        if command == "Login":
            print("Finish signing in to Dashboard in your browser.", flush=True)
        with_load = command in ("Login", "Refresh")
        (raw,) = await SESSION.call(bus, "WaitForLoad" if with_load else "GetStatus")
        session = SessionStatus.model_validate_json(raw)
    finally:
        bus.disconnect()
    if json_output:
        print(session.model_dump_json(indent=2))
        return
    states = [session.quota, session.spend]
    notice, common_error = _shared_notice(states)
    if with_load:
        problems = [
            f"{label}: {state.detail or ('still loading' if state.loading else state.notice())}"
            for label, state in (("AI quotas", session.quota), ("Spending", session.spend))
            if not state.loaded
        ]
        if problems:
            if session.authentication in ("authorizing", "authentication-required"):
                typer.echo(notice or "Sign-in required", err=True)
            else:
                if command == "Login" and session.authentication == "signed-in":
                    typer.echo("Signed in. Some data is unavailable.", err=True)
                typer.echo("\n".join([*problems, "Check `dashboard status`."]), err=True)
            raise typer.Exit(1)
        prefix = "Signed in. " if command == "Login" else ""
        print(prefix + "AI quotas and spending loaded.")
        for label, state in (("AI quotas", session.quota), ("Spending", session.spend)):
            if warning := state.notice():
                print(f"{label}: {warning}", file=sys.stderr)
        return
    print(f"Session: {session.authentication}")
    if notice:
        print(notice)
    for label, state in zip(("AI quotas", "Spending"), states, strict=True):
        detail = state.detail if state.detail != common_error else ""
        connection = "connected" if state.status == "live" else state.status
        parts = [connection, f"source {state.source_health}", state.freshness, detail]
        print(f"{label}: " + " · ".join(filter(None, parts)))


@dataclass(frozen=True)
class Section:
    title: str
    state: StreamState
    view: dict[str, Any] | None
    body: Text

    def render(self, common_error: str) -> Text:
        heading = Text(self.title, style="bold")
        if notice := self.state.notice(shared=common_error, include_prompt=False):
            heading.append(f" · {notice}", style="dim" if not self.state.loaded else "yellow")
        return Text("\n").join([heading, self.body]) if self.body else heading


async def _snapshot() -> Snapshot:
    bus = await MessageBus().connect()
    try:
        return await Snapshot.read(bus)
    finally:
        bus.disconnect()


async def _overview(*, details: bool, json_output: bool) -> None:
    snapshot = None
    error = ""
    direct = "DASHBOARD_BEARER_TOKEN" in os.environ
    if not direct:
        try:
            snapshot = await _snapshot()
        except (*BUS_ERRORS, ValueError) as exc:
            error = str(exc)
    sections = []
    try:
        if direct:
            quotas, state = await quota.read_snapshot()
        else:
            quotas, state = quota.parse(snapshot) if snapshot else quota.offline(error)
        body = render_view(quotas, details=details) if quotas and not json_output else Text()
        sections.append(Section("AI quotas", state, quotas.model_dump(mode="json") if quotas else None, body))
    except (*BUS_ERRORS, ValueError, TypeError, OverflowError, httpx.HTTPError) as exc:
        sections.append(Section("AI quotas", StreamState(status="offline", error=str(exc)), None, Text()))
    try:
        if direct:
            reading = await spend.read_snapshot()
        else:
            reading = spend.parse(snapshot) if snapshot else spend.offline(error)[0]
        spending = reading.view
        lines = ""
        if spending and not json_output:
            if details:
                lines = spend.format_details(spending, live=reading.state.loaded)
            else:
                lines = "\n".join(spend.summary_lines(spending, "7d", None, live=reading.state.loaded))
        sections.append(Section("Spending", reading.state, reading.raw if spending else None, Text(lines)))
    except (*BUS_ERRORS, ValueError, TypeError, OverflowError, httpx.HTTPError) as exc:
        sections.append(Section("Spending", StreamState(status="offline", error=str(exc)), None, Text()))

    if json_output:
        result = {
            key: {"state": section.state.model_dump(mode="json"), "view": section.view}
            for key, section in zip(("quota", "spend"), sections, strict=True)
        }
        print(
            json.dumps(
                {"authentication": snapshot.session.authentication if snapshot else "unknown", **result}, indent=2
            )
        )
    else:
        notice, common_error = _shared_notice([section.state for section in sections])
        blocks = [Text(notice, style="yellow")] if notice else []
        blocks.extend(section.render(common_error) for section in sections)
        Console().print(Text("\n\n").join(blocks), highlight=False)
    if not any(section.view for section in sections):
        raise typer.Exit(1)


app = typer.Typer(
    add_completion=False, invoke_without_command=True, context_settings={"help_option_names": ["-h", "--help"]}
)
app.add_typer(quota.app, name="aiquota")
app.command("spend")(spend.show)


@app.callback()
def overview(
    ctx: typer.Context,
    details: bool = typer.Option(False, "--details", help="Expand both sections."),
    json_output: bool = typer.Option(False, "--json", help="Include both views and their states as JSON."),
) -> None:
    """Show AI quotas and spending together. Choose a section for more detail."""
    if ctx.invoked_subcommand is None:
        asyncio.run(_overview(details=details, json_output=json_output))
    elif details or json_output:
        raise typer.BadParameter("Put section options after the command name")


def _session_command(command: str, *, json_output: bool = False) -> None:
    try:
        asyncio.run(_session(command, json_output))
    except typer.Exit:
        raise
    except (*BUS_ERRORS, ValueError) as exc:
        typer.echo(f"Dashboard session unavailable: {exc}", err=True)
        raise typer.Exit(1) from exc


@app.command()
def login() -> None:
    """Sign in through the browser and wait for both sections to load."""
    _session_command("Login")


@app.command()
def logout() -> None:
    """Forget this desktop's credentials and keep cached readings."""
    _session_command("Logout")


@app.command()
def refresh() -> None:
    """Reconnect and load both sections from the server."""
    _session_command("Refresh")


@app.command()
def status(json_output: bool = typer.Option(False, "--json")) -> None:
    """Check authentication, connections, source health and freshness."""
    _session_command("GetStatus", json_output=json_output)


def main() -> None:
    app(prog_name="dashboard")


if __name__ == "__main__":
    main()
