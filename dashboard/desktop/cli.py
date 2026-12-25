"""Unified terminal entry point. Both sections can be read independently."""

import argparse
import asyncio
import sys

import httpx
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
