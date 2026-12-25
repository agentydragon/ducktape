"""Quota commands and the desktop cache fallback."""

import asyncio
import sys

import httpx
import typer
from dbus_fast.aio import MessageBus
from rich.console import Console

from aiquota.cache import QuotaCache
from aiquota.remote import QuotaAPIClient
from aiquota.render import human as render_human, tmux as render_tmux
from aiquota.render.view_model import AllQuotasView, refresh_view, to_view
from dashboard.desktop.bus import API_URL, BUS_ERRORS, Snapshot, StreamState, machine_token

app = typer.Typer(add_completion=False, invoke_without_command=True)


def parse(snapshot: Snapshot) -> tuple[AllQuotasView | None, StreamState]:
    state = snapshot.session.quota
    if not snapshot.quota:
        return None, state
    view = AllQuotasView.model_validate_json(snapshot.quota)
    return (view if state.loaded else refresh_view(view)), state


def offline(error: str) -> tuple[AllQuotasView | None, StreamState]:
    if cached := QuotaCache().read():
        return to_view(cached), StreamState(
            status="offline", error=error, freshness="cached", observed_at=cached.fetched_at.timestamp()
        )
    return None, StreamState(status="offline", error=error)


async def read_snapshot() -> tuple[AllQuotasView | None, StreamState]:
    if token := machine_token():
        view = await QuotaAPIClient(API_URL, token).fetch()
        return view, StreamState(status="live", observed_at=view.fetched_at.timestamp())
    try:
        bus = await MessageBus().connect()
        try:
            return parse(await Snapshot.read(bus))
        finally:
            bus.disconnect()
    except BUS_ERRORS as exc:
        return offline(str(exc))


def _view(*, json_output: bool = False, compact: bool = False) -> AllQuotasView:
    try:
        view, state = asyncio.run(read_snapshot())
    except (*BUS_ERRORS, httpx.HTTPError, ValueError, TypeError, OverflowError) as exc:
        typer.echo(f"Quota unavailable: {exc}", err=True)
        raise typer.Exit(1) from exc
    if notice := state.notice():
        typer.echo(f"AI quotas · {notice}", err=json_output or compact or view is None)
    if view is None:
        raise typer.Exit(1)
    return view


@app.callback()
def main(
    ctx: typer.Context,
    details: bool = typer.Option(False, "--details", help="Show full errors, grants, pace and burn schedule."),
    json_output: bool = typer.Option(False, "--json", help="Print the quota view as JSON."),
) -> None:
    """Show AI quotas, reset times and API balances."""
    if ctx.invoked_subcommand:
        if details or json_output:
            raise typer.BadParameter("--json and --details apply to the quota view only")
        return
    view = _view(json_output=json_output)
    if json_output:
        typer.echo(view.model_dump_json(indent=2))
    else:
        Console().print(render_human.render_view(view, details=details), highlight=False)


@app.command()
def tmux() -> None:
    """Render quota status as a tmux status line segment."""
    sys.stdout.write(render_tmux.render_view(_view(compact=True).providers))


if __name__ == "__main__":
    app()
