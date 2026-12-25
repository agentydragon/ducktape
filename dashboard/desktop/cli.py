"""Unified terminal entry point. Both sections can be read independently."""

import asyncio
import sys

import httpx
import typer
from dbus_fast.aio import MessageBus
from rich.console import Console

from aiquota.render.human import render_view
from dashboard.desktop import quota
from dashboard.desktop.bus import BUS_ERRORS, QUOTA, SPEND, require_desktop
from finance.plaid.spend.desktop import cli as spend


async def _session(command: str) -> None:
    require_desktop()
    bus = await MessageBus().connect()
    try:
        if command == "login":
            await QUOTA.call(bus, "Login")
            print("Finish dashboard sign-in in your browser.")
            return
        for label, address in (("Quota", QUOTA), ("Spending", SPEND)):
            status = await address.get(bus, "Status")
            error = await address.get(bus, "LastError")
            print(f"{label}: {status}" + (f" · {error}" if error else ""))
    finally:
        bus.disconnect()


async def _overview() -> None:
    failures = 0
    try:
        view = await quota.read_view()
        Console().print(render_view(view, details=False), highlight=False)
    except (*BUS_ERRORS, ValueError, httpx.HTTPError) as exc:
        failures += 1
        print(f"Quota unavailable: {exc}", file=sys.stderr)
    try:
        await spend._run("show", False, show_sparkline=False)
    except (*BUS_ERRORS, ValueError, httpx.HTTPError) as exc:
        failures += 1
        print(f"Spending unavailable: {exc}", file=sys.stderr)
    if failures == 2:
        raise SystemExit(1)


app = typer.Typer(
    add_completion=False, invoke_without_command=True, context_settings={"help_option_names": ["-h", "--help"]}
)
app.add_typer(quota.app, name="quota")
app.command("spend")(spend.show)


@app.callback()
def overview(ctx: typer.Context) -> None:
    """Show AI quotas and spending together. Choose a section for more detail."""
    if ctx.invoked_subcommand is None:
        asyncio.run(_overview())


def _session_command(command: str) -> None:
    try:
        asyncio.run(_session(command))
    except BUS_ERRORS as exc:
        typer.echo(f"Dashboard session unavailable: {exc}", err=True)
        raise typer.Exit(1) from exc


@app.command()
def login() -> None:
    """Sign in to Dashboard in your browser for both sections."""
    _session_command("login")


@app.command()
def status() -> None:
    """Check the desktop connection for each section."""
    _session_command("status")


def main() -> None:
    app(prog_name="dashboard")


if __name__ == "__main__":
    main()
