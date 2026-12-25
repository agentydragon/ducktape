import asyncio
import sys
from pathlib import Path

import httpx
import typer
from dbus_fast.aio import MessageBus
from rich.console import Console

from aiquota.cache import QuotaCache, QuotaService
from aiquota.config import load as load_config
from aiquota.remote import QuotaAPIClient
from aiquota.render import human as render_human, tmux as render_tmux
from aiquota.render.view_model import AllQuotasView, refresh_view, to_view
from dashboard.desktop.bus import API_URL, BUS_ERRORS, QUOTA, StreamState, machine_token, require_desktop

_CONFIG_OPTION = typer.Option(
    None, "--config", "-c", help="Use an explicit AIQuota configuration instead of the desktop session"
)
_DEBUG_OPTION = typer.Option(False, "--debug", "--verbose", "-v", help="Dump live provider responses to stderr")
_DETAILS_HELP = "Show full errors, grant amounts, pace, and burn schedule"
_DETAILS_OPTION = typer.Option(False, "--details", help=_DETAILS_HELP)

app = typer.Typer(add_completion=False, invoke_without_command=True)


@app.callback()
def main(
    ctx: typer.Context,
    config: Path | None = _CONFIG_OPTION,
    debug: bool = _DEBUG_OPTION,
    details: bool = _DETAILS_OPTION,
    json_output: bool = typer.Option(False, "--json", help="Print the normalized view as JSON"),
) -> None:
    """AI subscription quota tracker."""
    if debug and not config:
        raise typer.BadParameter("--debug requires --config")
    if config:
        try:
            require_desktop()
        except RuntimeError as exc:
            raise typer.BadParameter(str(exc)) from exc
    ctx.ensure_object(dict)
    ctx.obj["service"] = QuotaService(config=load_config(config), debug=debug) if config else None
    ctx.obj["details"] = details
    if ctx.invoked_subcommand is None:
        if json_output:
            gnome_extension_json(ctx)
        else:
            ctx.invoke(fetch, ctx=ctx, details=details)
    elif json_output:
        raise typer.BadParameter("--json is only available without a subcommand")


async def read_snapshot() -> tuple[AllQuotasView | None, StreamState]:
    if token := machine_token():
        return await QuotaAPIClient(API_URL, token).fetch(), StreamState("connected")
    try:
        bus = await MessageBus().connect()
        try:
            state = await QUOTA.state(bus)
            (raw,) = await QUOTA.call(bus, "GetView")
            if not raw:
                return None, state
            view = AllQuotasView.model_validate_json(raw)
            return (view if state.live else refresh_view(view)), state
        finally:
            bus.disconnect()
    except BUS_ERRORS as exc:
        cached = QuotaCache().read()
        return (to_view(cached) if cached else None), StreamState("offline", str(exc))


async def read_view() -> AllQuotasView:
    view, state = await read_snapshot()
    if view is None:
        raise RuntimeError(state.message)
    if state.live:
        return view
    return view.model_copy(update={"connection_error": state.message})


async def _fetch(service: QuotaService | None) -> AllQuotasView:
    return await service.fetch_view() if service else await read_view()


def _view(ctx: typer.Context) -> AllQuotasView:
    try:
        return asyncio.run(_fetch(ctx.obj["service"]))
    except (RuntimeError, httpx.HTTPError, ValueError, OSError) as exc:
        typer.echo(f"Quota unavailable: {exc}", err=True)
        raise typer.Exit(1) from exc


@app.command()
def fetch(ctx: typer.Context, details: bool = typer.Option(False, "--details", help=_DETAILS_HELP)) -> None:
    """Fetch and display quota status in human-readable form (same info as the GNOME popup).

    Forecasts extrapolate average usage since the window started.

    The desktop daemon supplies the live view and caches the last reading.
    """
    view = _view(ctx)
    show_details = details or ctx.obj["details"]
    Console().print(render_human.render_view(view, details=show_details), highlight=False)


@app.command()
def tmux(ctx: typer.Context) -> None:
    """Render quota status as a tmux status line segment."""
    view = _view(ctx)
    sys.stdout.write(render_tmux.render_view(view.providers))


@app.command(name="gnome-extension-json")
def gnome_extension_json(ctx: typer.Context) -> None:
    """Emit the normalized JSON view for command-line inspection.

    Raw quota fields plus derived view-model bits (`currently_over_plan`,
    `extra_status`) so the extension and the CLI can't drift on policy
    decisions. See aiquota/AGENTS.md.
    """
    view = _view(ctx)
    sys.stdout.write(view.model_dump_json(indent=2))
    sys.stdout.write("\n")


if __name__ == "__main__":
    app()
