"""Headless GNOME startup and screenshot tests for the Dashboard extension's spending indicator.

The test boots the shipped extension ZIP in a GNOME Shell session on Xvfb. It
first checks the normal startup path with the desktop daemon absent, then loads
synthetic views through a test-only D-Bus interface and captures the panel and
popup. No Plaid credentials, accounts, or live service are used.
"""

from __future__ import annotations

import json
import shlex
import time
from collections.abc import Callable, Iterator
from contextlib import AbstractContextManager, contextmanager
from datetime import datetime
from functools import partial
from io import BytesIO
from pathlib import Path
from typing import Any, Protocol, cast

import pytest
import pytest_bazel
from PIL import Image, ImageChops, ImageStat
from python.runfiles import Runfiles

from devinfra.testing.output_writer import BoundTestOutputs
from finance.plaid.spend.allowance import PeriodId
from finance.plaid.spend.models import SpendView
from finance.plaid.spend.testing import dashboard
from gnome.testing.fake_daemon import FakeDaemon, fake_daemon
from gnome.testing.session import (
    GnomeMenuCapture,
    GnomeSession,
    exec_output,
    gnome_session,
    layout_debug_enabled,
    string_reply,
    wait_until,
)

pytest_plugins = ("gnome.testing.fixtures",)

_GALLERY_TITLE = "Dashboard GNOME spending menu and preferences"
_SETTINGS_SCHEMA = "org.gnome.shell.extensions.dashboard"
_FIXTURE_NAMES = (
    "ready_allowance",
    "ready_two_cards",
    "authentication_required",
    "offline",
    "offline_cached_card",
    "offline_no_detail",
    "retrying",
    "connecting_no_view",
)
_FIXTURE_DIR = "ducktape/dashboard/gnome/spend/fixtures"
_FAKE_DBUS_SERVICE = "ducktape/dashboard/gnome/spend/fake-daemon.js"

PanelSettings = Callable[[dict[str, str | list[str] | bool]], None]


class PlaidGnomeSession(Protocol):
    def __call__(
        self,
        *,
        screenshot_dir: Path,
        environment: dict[str, str],
        display_size: tuple[int, int] = ...,
        activate_display: bool = ...,
        before_start: Callable[[GnomeSession], None] | None = ...,
    ) -> AbstractContextManager[GnomeSession]: ...


@pytest.fixture(scope="module")
def allowance_scenarios() -> dict[str, SpendView]:
    dashboard_url = "https://spend.example.test/"
    ready = dashboard.spend_view()
    return {
        "allowance_paced": ready.model_copy(update={"dashboard_url": dashboard_url}),
        "allowance_warning": dashboard.spend_view(estimate_period_id=PeriodId.ROLLING_30D).model_copy(
            update={"dashboard_url": dashboard_url}
        ),
        "allowance_warming": dashboard.spend_view(warmup=True).model_copy(update={"dashboard_url": dashboard_url}),
        "allowance_exhausted": dashboard.spend_view(monthly_minor_units=49999).model_copy(
            update={"dashboard_url": dashboard_url}
        ),
    }


@pytest.fixture(scope="module")
def fixture_json_dir(
    runfiles: Runfiles, tmp_path_factory: pytest.TempPathFactory, allowance_scenarios: dict[str, SpendView]
) -> Path:
    dest = tmp_path_factory.mktemp("spend-fixtures")
    runfiles_root = runfiles.root()
    for fixture_name in _FIXTURE_NAMES:
        source = runfiles_root / f"{_FIXTURE_DIR}/{fixture_name}.json"
        (dest / f"{fixture_name}.json").write_bytes(source.read_bytes())
    auth_fixture = json.loads((dest / "authentication_required.json").read_text())
    for name, error in (("auth_generic", ""), ("auth_error", "The refresh token was revoked")):
        auth_fixture["error"] = error
        (dest / f"{name}.json").write_text(json.dumps(auth_fixture))
    for fixture_name, view in allowance_scenarios.items():
        fixture = {
            "status": "ready",
            "error": "",
            "view": view.model_dump(mode="json"),
            "observed_at": view.observed_at.timestamp() if view.observed_at else 0,
        }
        (dest / f"{fixture_name}.json").write_text(json.dumps(fixture))
    partial_view = allowance_scenarios["allowance_paced"].model_dump(mode="json")
    partial_view["spending"] = {
        "status": "partial",
        "account_issues": [{"account_label": "Example Checking", "reason": "detached"}],
        "recent": partial_view["spending"]["recent"],
    }

    fractional_view = allowance_scenarios["allowance_paced"].model_dump(mode="json")
    fractional_view["spending"]["allowance"]["available_minor_units"] = 20025
    (dest / "allowance_fractional.json").write_text(
        json.dumps({"status": "ready", "error": "", "view": fractional_view})
    )
    view_payload = allowance_scenarios["allowance_paced"].model_dump(mode="json")
    allowance = view_payload["spending"]["allowance"]
    allowance["available_minor_units"] = 1234500
    allowance["daily_reference_minor_units"] = 2000
    for period in view_payload["spending"]["recent"]["periods"]:
        period["observed_daily_minor_units"] = {"rolling_7d": 2200, "rolling_30d": 2800}[period["period"]["id"]]
    history = {
        "status": "active",
        "generated_at": "2026-10-15T10:59:00Z",
        "daily_reference_minor_units": 2000,
        "windows": [
            {
                "period_id": period,
                "points": [
                    {"observed_daily_minor_units": None if day == 12 else 1000 + day * step} for day in range(30)
                ],
            }
            for period, step in [("rolling_7d", 40), ("rolling_30d", 60)]
        ],
    }
    (dest / "panel_composition.json").write_text(
        json.dumps({"status": "ready", "error": "", "view": view_payload, "pace_history": history})
    )
    retrying = json.loads((dest / "retrying.json").read_text())
    retrying["view"] = view_payload
    observed_at = allowance_scenarios["allowance_paced"].observed_at
    assert observed_at is not None
    retrying["observed_at"] = observed_at.timestamp()
    retrying["pace_history"] = history
    (dest / "retrying.json").write_text(json.dumps(retrying))
    partial_history = json.loads(json.dumps(history))
    for window in partial_history["windows"]:
        for point in window["points"][-7:]:
            point["coverage_complete"] = False
    (dest / "partial_spending.json").write_text(
        json.dumps({"status": "ready", "view": partial_view, "pace_history": partial_history})
    )
    flat_history = {
        "status": "active",
        "daily_reference_minor_units": 2000,
        "windows": [
            {"period_id": period, "points": [{"observed_daily_minor_units": 1700} for _ in range(30)]}
            for period in ("rolling_7d", "rolling_30d")
        ],
    }
    (dest / "panel_flat.json").write_text(
        json.dumps({"status": "ready", "error": "", "view": view_payload, "pace_history": flat_history})
    )
    return dest


@pytest.fixture(scope="module")
def plaid_gnome_session(
    runfiles: Runfiles, gnome_shell_test_image: str, extension_dir: Path, fixture_json_dir: Path
) -> PlaidGnomeSession:
    return partial(
        gnome_session,
        gnome_shell_test_image,
        extension_dir=extension_dir,
        indicator="spend",
        fixture_dir=fixture_json_dir,
        fake_daemon_script=runfiles.root() / _FAKE_DBUS_SERVICE,
    )


@pytest.fixture(scope="module")
def session(plaid_gnome_session: PlaidGnomeSession, tmp_path_factory: pytest.TempPathFactory) -> Iterator[GnomeSession]:
    with plaid_gnome_session(
        screenshot_dir=tmp_path_factory.mktemp("gnome-renders"),
        environment={"DASHBOARD_TEST": "1", "DASHBOARD_SPEND_TEST_NOW": "2026-10-15T12:00:00.000Z"},
        display_size=(1920, 900),
        activate_display=True,
    ) as session:
        _assert_no_extension_error(session)
        yield session


@pytest.fixture
def panel_settings(session: GnomeSession) -> Iterator[PanelSettings]:
    with session.override_gsettings(_SETTINGS_SCHEMA) as set_value:

        def apply(settings: dict[str, str | list[str] | bool]) -> None:
            for key, value in settings.items():
                set_value(key, json.dumps(value, ensure_ascii=False))
            session.wait_for_paint()

        yield apply
    session.wait_for_paint()


def test_fixture_preview_starts_without_daemon(
    plaid_gnome_session: PlaidGnomeSession, tmp_path_factory: pytest.TempPathFactory
) -> None:
    with (
        plaid_gnome_session(
            screenshot_dir=tmp_path_factory.mktemp("gnome-fixture-preview"),
            environment={"DASHBOARD_SPEND_FIXTURE": "/fixtures/ready_allowance.json"},
        ) as session,
        session.override_gsettings(_SETTINGS_SCHEMA) as set_value,
    ):
        assert string_reply(session.call("GetDaemonOwner")) == ""

        def panel_state() -> dict[str, Any]:
            return cast(dict[str, Any], json.loads(string_reply(session.call("GetPanelState"))))

        set_value("spend-panel-visible", json.dumps(["pace", "sparkline"]))
        wait_until(lambda: panel_state()["items"] == ["pace", "sparkline"], "fixture settings were not applied")
        set_value("spend-pace-format", json.dumps("percent"))
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "90%", "percent pace format was not applied")
        assert string_reply(session.call("GetPanelLabel")) == "90%"
        set_value("spend-pace-format", json.dumps("offset"))
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "-10", "offset pace format was not applied")
        assert string_reply(session.call("GetPanelLabel")) == "-10"
        set_value("spend-panel-visible", json.dumps(["pace"]))
        wait_until(lambda: panel_state()["items"] == ["pace"], "sparkline was not hidden")
        set_value("spend-panel-visible", json.dumps(["pace", "sparkline"]))
        wait_until(lambda: panel_state()["items"] == ["pace", "sparkline"], "fixture history was not retained")
        _assert_no_extension_error(session)


def _assert_connecting_without_view(session: GnomeSession) -> None:
    state = json.loads(string_reply(session.call("GetPanelState")))
    assert state["level"] == "unknown"
    assert state["icon_name"] == "view-refresh-symbolic"
    menu = string_reply(session.call("GetMenuText"))
    assert menu.startswith("Connecting to Dashboard…")
    assert menu.count("Connecting") == 1
    assert "Source health" not in menu
    assert "Showing cached data" not in menu
    assert "No card data" not in menu


def test_host_daemon_uses_separate_session_bus(
    plaid_gnome_session: PlaidGnomeSession, tmp_path_factory: pytest.TempPathFactory
) -> None:
    host_bus = "unix:path=/tmp/plaid-host-bus"

    def start_host(session: GnomeSession) -> None:
        result = session.exec(f"dbus-daemon --session --fork --address={host_bus}")
        assert result.exit_code == 0, exec_output(result)
        result = session.exec(
            f"DBUS_SESSION_BUS_ADDRESS={host_bus} gjs -m /fake-daemon.js >/tmp/host-fake-daemon.log 2>&1 &"
        )
        assert result.exit_code == 0, exec_output(result)
        wait_until(FakeDaemon(session, address=host_bus).is_running, "host fake daemon did not start")

    with plaid_gnome_session(
        screenshot_dir=tmp_path_factory.mktemp("gnome-host-daemon"),
        environment={"DASHBOARD_TEST": "1", "DASHBOARD_DEVKIT_HOST_BUS_ADDRESS": host_bus},
        before_start=start_host,
    ) as session:
        daemon = FakeDaemon(session, address=host_bus)

        wait_until(lambda: bool(string_reply(session.call("GetDaemonOwner"))), "host daemon was not connected")
        wait_until(lambda: daemon.counters()[2] > 0, "host view was not requested")
        _assert_connecting_without_view(session)
        # Source failure can arrive without a snapshot. Don't wait indefinitely for data.
        daemon.call("EmitSourceState", "unavailable", "Plaid request failed", "0", "unknown")
        wait_until(
            lambda: "Source unavailable" in string_reply(session.call("GetMenuText")),
            "connection status hid the source failure before the first view",
        )
        assert "Plaid request failed" in string_reply(session.call("GetMenuText"))
        daemon.call("EmitSourceState", "healthy", "", "1792065600", "current")
        daemon.call("ReleaseGetView")
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "$10", "host view was not loaded")
        empty_view = json.loads(_card_view(1000))
        empty_view["cards"] = []
        daemon.call("SetView", json.dumps(empty_view))
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "No cards", "empty view was not loaded")
        assert "No card data is available." in string_reply(session.call("GetMenuText"))
        daemon.call("SetView", _card_view(2000))
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "$20", "host update was not received")
        daemon.call("ReleaseName")
        wait_until(lambda: not string_reply(session.call("GetDaemonOwner")), "host daemon loss was not observed")
        daemon.call("AcquireName")
        wait_until(lambda: bool(string_reply(session.call("GetDaemonOwner"))), "host daemon did not reconnect")
        wait_until(lambda: daemon.counters()[2] > 0, "host view was not requested after reconnect")
        daemon.call("ReleaseGetView")
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "$20", "host view was not reloaded")
        _assert_no_extension_error(session)


def _card_view(amount_minor_units: int) -> str:
    return json.dumps(
        {
            "generated_at": "2026-10-15T12:00:00Z",
            "cards": [{"spend_minor_units": amount_minor_units, "currency": "USD"}],
            "spending": {"status": "unconfigured"},
        }
    )


def test_view_signal_wins_initial_get_and_owner_restart_rehydrates(session: GnomeSession) -> None:
    with fake_daemon(session) as daemon:
        wait_until(lambda: daemon.counters()[0] == 1, "extension did not request the initial view")

        daemon.call("SetView", _card_view(2000))
        wait_until(
            lambda: string_reply(session.call("GetPanelLabel")) == "$20",
            "extension did not project the ViewChanged signal",
        )
        daemon.call("ReleaseGetView")
        session.wait_for_paint()
        assert daemon.counters() == (1, 1, 0)
        assert string_reply(session.call("GetPanelLabel")) == "$20"

        daemon.call("EmitSourceState", "degraded", "Plaid sync is delayed", "1792065600", "current")
        wait_until(
            lambda: "Source degraded · current" in string_reply(session.call("GetMenuText")),
            "extension did not show degraded source health",
        )
        status_text = string_reply(session.call("GetMenuText"))
        assert "Dashboard connected" in status_text
        assert "Plaid sync is delayed" in status_text
        assert "Sign in with Authentik" not in status_text

        daemon.call("EmitSourceState", "unavailable", "Plaid request failed", "1792065600", "cached")
        wait_until(
            lambda: "Source unavailable · cached" in string_reply(session.call("GetMenuText")),
            "extension did not show unavailable source health",
        )
        status_text = string_reply(session.call("GetMenuText"))
        assert "Dashboard connected" in status_text
        assert "Plaid request failed" in status_text
        assert "Sign in with Authentik" not in status_text

        daemon.call("EmitSourceState", "healthy", "", "1792065600", "current")
        wait_until(
            lambda: "Source healthy · current" in string_reply(session.call("GetMenuText")),
            "extension did not restore healthy source status",
        )

        test_clock = datetime.fromisoformat("2026-10-15T12:00:00+00:00").timestamp()
        daemon.call("SetTiming", str(test_clock - 75), str(test_clock + 20))
        wait_until(
            lambda: all(
                text in string_reply(session.call("GetMenuText"))
                for text in ("Last attempt 1m 15s ago", "Retry in 20s")
            ),
            "extension did not project desktop retry properties",
        )
        daemon.call("SetTiming", str(test_clock - 75), "0")

        def live_status_has_single_header() -> bool:
            status_text = string_reply(session.call("GetMenuText"))
            return status_text.count("Dashboard connected") == 1 and "Retry in" not in status_text

        wait_until(
            live_status_has_single_header, "live status repeated the Dashboard connected header after a desktop attempt"
        )
        status_text = string_reply(session.call("GetMenuText"))
        assert "Last attempt 1m 15s ago" in status_text
        assert status_text.count("Dashboard connected") == 1

        daemon.call("SetViewSilently", _card_view(3000))
        daemon.call("ReleaseName")
        wait_until(
            lambda: string_reply(session.call("GetDaemonOwner")) == "",
            "extension did not observe the daemon going away",
        )
        assert "Last attempt" not in string_reply(session.call("GetMenuText"))
        assert string_reply(session.call("GetPanelLabel")) == "$20"
        menu_text = string_reply(session.call("GetMenuText"))
        assert "Dashboard offline" in menu_text
        assert "Source health unknown · cached" in menu_text
        assert "observed" in menu_text
        assert "Plaid sync is delayed" not in menu_text
        assert "Plaid request failed" not in menu_text
        assert json.loads(string_reply(session.call("GetPanelState")))["level"] == "offline"
        daemon.call("AcquireName")
        wait_until(lambda: daemon.counters()[0] == 2, "extension did not rehydrate after daemon restart")
        menu = string_reply(session.call("GetMenuText"))
        assert menu.startswith("Connecting to Dashboard…\nShowing cached data")
        assert "Source healthy" not in menu
        assert string_reply(session.call("GetPanelLabel")) == "$20"
        assert json.loads(string_reply(session.call("GetPanelState")))["icon_name"] == "view-refresh-symbolic"
        daemon.call("ReleaseGetView")
        wait_until(
            lambda: string_reply(session.call("GetPanelLabel")) == "$30",
            "extension did not adopt the restarted daemon's view",
        )
        assert daemon.counters() == (2, 2, 0)
        assert "Showing cached data" not in string_reply(session.call("GetMenuText"))


def _assert_no_extension_error(container: GnomeSession) -> None:
    log = container.log().decode(errors="replace")
    extension_error = f"/extensions/{container.extension}/extension.js:"
    if extension_error in log or f"Extension {container.extension}:" in log:
        raise AssertionError(f"GNOME logged a Dashboard extension error:\n{log}")


def test_status_icons_exist_in_the_gnome_theme(session: GnomeSession) -> None:
    result = session.exec(
        'gjs -c \'imports.gi.versions.Gtk = "4.0"; '
        "const { Gtk, Gdk } = imports.gi; Gtk.init(); "
        "const theme = Gtk.IconTheme.get_for_display(Gdk.Display.get_default()); "
        'for (const name of ["object-select-symbolic", "dialog-warning-symbolic", '
        '"dialog-error-symbolic", "dialog-question-symbolic", "network-offline-symbolic", '
        '"view-refresh-symbolic"]) '
        "if (!theme.has_icon(name)) throw new Error(`Missing icon: ${name}`);'"
    )
    assert result.exit_code == 0, exec_output(result)


@contextmanager
def _menu(session: GnomeSession, fixture_name: str, expected_label: str) -> Iterator[tuple[int, int, int, int]]:
    session.close_menu()
    session.reload(f"/fixtures/{fixture_name}.json")
    assert string_reply(session.call("GetPanelLabel")) == expected_label
    geometry = session.open_menu()
    try:
        yield geometry
    finally:
        session.close_menu()


def _allowance_menu_text(session: GnomeSession, view: SpendView) -> str:
    menu_text = string_reply(session.call("GetMenuText"))
    assert view.spending.status == "complete"
    assert view.cards
    assert all(card.label not in menu_text for card in view.cards)
    assert "Check a purchase / dashboard" in menu_text
    assert menu_text.count("Check a purchase / dashboard") == 1
    return menu_text


@pytest.fixture
def capture_menu(session: GnomeSession, test_outputs: BoundTestOutputs) -> GnomeMenuCapture:
    return GnomeMenuCapture(session, test_outputs, title=_GALLERY_TITLE, layout_debug=layout_debug_enabled())


@pytest.mark.parametrize(
    ("fixture_name", "expected_label"),
    [
        ("ready_two_cards", "$149"),
        ("authentication_required", "Sign in"),
        ("offline", "Offline"),
        ("offline_cached_card", "$123"),
        ("offline_no_detail", "Offline"),
    ],
)
def test_card_status(
    session: GnomeSession, fixture_name: str, expected_label: str, capture_menu: GnomeMenuCapture
) -> None:
    with _menu(session, fixture_name, expected_label) as geometry:
        menu_text = string_reply(session.call("GetMenuText"))
        if fixture_name == "ready_two_cards":
            assert json.loads(string_reply(session.call("GetPanelState")))["level"] == "caution"
        elif fixture_name == "offline":
            assert "Connection problem" not in menu_text
            assert "figures may be stale" not in menu_text
            assert "No card data is available." in menu_text
            assert "Details: The Plaid Spend service is unavailable." in menu_text
        elif fixture_name == "offline_cached_card":
            assert "Dashboard offline" in menu_text
            assert "Source health unknown · cached" in menu_text
            assert menu_text.count("View generated") == 1
            assert "observation time unknown" in menu_text
            assert "observed" not in menu_text
            assert "Spend: $123 / no limit set" in menu_text
            assert "Details: The network is unavailable." in menu_text
        elif fixture_name == "offline_no_detail":
            assert "Dashboard offline" in menu_text
            assert "figures may be stale" not in menu_text
            assert "No card data is available." in menu_text
            assert "Details:" not in menu_text
        capture_menu.capture(geometry, label=fixture_name.replace("_", " "))


def test_connecting_without_view_uses_refresh_panel_icon(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    with _menu(session, "connecting_no_view", "Connecting…") as geometry:
        _assert_connecting_without_view(session)
        capture_menu.capture(geometry, label="connecting without view", left_padding=56)


def test_allowance_paced(
    session: GnomeSession, capture_menu: GnomeMenuCapture, allowance_scenarios: dict[str, SpendView]
) -> None:
    view = allowance_scenarios["allowance_paced"]
    with _menu(session, "allowance_paced", "$200") as geometry:
        menu_text = _allowance_menu_text(session, view)
        assert "$200 available" in menu_text
        assert "Balance details" not in menu_text
        assert "7d pace ≤ leash" in menu_text
        assert "7d $13/day" in menu_text
        assert "30d $18/day" in menu_text
        assert "Leash ~$23/day" in menu_text
        assert "Oldest linked sync 1h ago" in menu_text
        assert "View generated" not in menu_text
        assert "sustainability target" not in menu_text
        assert "past pace is not opening debt" not in menu_text
        capture_menu.capture(geometry, label="allowance paced")


def test_rounded_balance_has_no_details_toggle(session: GnomeSession) -> None:
    with _menu(session, "allowance_fractional", "$200"):
        menu_text = string_reply(session.call("GetMenuText"))
        assert "$200 available" in menu_text
        assert "Balance details" not in menu_text


def test_allowance_warning(
    session: GnomeSession, capture_menu: GnomeMenuCapture, allowance_scenarios: dict[str, SpendView]
) -> None:
    view = allowance_scenarios["allowance_warning"]
    with _menu(session, "allowance_warning", "$200") as geometry:
        menu_text = _allowance_menu_text(session, view)
        assert "7d pace ≤ leash" in menu_text
        assert "Overall warning · 30d forecast or pace" in menu_text
        assert "7d $13/day" in menu_text
        assert "30d $18/day" in menu_text
        assert "Leash ~$23/day" in menu_text
        assert "Unmatched: 7d: 1 txn ($15) · 30d: 1 txn ($15)" in menu_text
        assert "Oldest linked sync 1h ago" in menu_text
        capture_menu.capture(geometry, label="allowance warning")


def test_partial_spending_keeps_pace_and_named_warning(
    session: GnomeSession, capture_menu: GnomeMenuCapture, panel_settings: PanelSettings
) -> None:
    session.close_menu()
    panel_settings({"spend-panel-visible": ["sparkline"]})
    session.reload("/fixtures/partial_spending.json")
    assert "7d " in string_reply(session.call("GetPanelLabel"))
    assert "sparkline" in json.loads(string_reply(session.call("GetPanelState")))["items"]
    geometry = session.open_menu()
    try:
        menu_text = string_reply(session.call("GetMenuText"))
        assert "Recorded flexible spending · partial coverage" in menu_text
        assert "Example Checking is missing from the latest Plaid account list." in menu_text
        assert "7d recorded:" in menu_text
        assert "30d recorded:" in menu_text
        assert "Allowance balance and forecast unavailable" in menu_text
        assert "Shaded sparkline ranges have incomplete coverage" in menu_text
        capture_menu.capture(geometry, label="partial spending coverage")
    finally:
        session.close_menu()


def test_allowance_warming(
    session: GnomeSession, capture_menu: GnomeMenuCapture, allowance_scenarios: dict[str, SpendView]
) -> None:
    view = allowance_scenarios["allowance_warming"]
    with _menu(session, "allowance_warming", "$700") as geometry:
        menu_text = _allowance_menu_text(session, view)
        assert "7d pace unavailable" in menu_text
        assert "7d n/a" in menu_text
        assert "30d n/a" in menu_text
        assert "Leash ~$23/day" in menu_text
        assert "Oldest linked sync 1h ago" in menu_text
        capture_menu.capture(geometry, label="allowance warming")


def test_allowance_exhausted(
    session: GnomeSession, capture_menu: GnomeMenuCapture, allowance_scenarios: dict[str, SpendView]
) -> None:
    with _menu(session, "allowance_exhausted", "-$0.01") as geometry:
        view = allowance_scenarios["allowance_exhausted"]
        assert "Allowance exhausted" in _allowance_menu_text(session, view)
        capture_menu.capture(geometry, label="allowance exhausted")


def test_desktop_retry_timing_ticks_and_stays_separate_from_server_sync(
    session: GnomeSession, capture_menu: GnomeMenuCapture, panel_settings: PanelSettings
) -> None:
    panel_settings(
        {"spend-panel-visible": ["balance", "pace-window", "pace", "sparkline"], "spend-pace-format": "percent"}
    )
    with _menu(session, "retrying", "$12.3k 7d 110%") as geometry:
        state = json.loads(string_reply(session.call("GetPanelState")))
        assert state["level"] == "offline"
        assert state["items"] == ["status", "balance", "pace-window", "pace", "sparkline"]
        menu_text = string_reply(session.call("GetMenuText"))
        assert "Dashboard offline" in menu_text
        assert "Source health unknown · cached" in menu_text
        assert menu_text.count("observed 1h 0m ago") == 1
        assert menu_text.count("View generated") == 1
        assert "View observed" not in menu_text
        assert "$12,345 available" in menu_text
        assert "7d $22/day (110%) · 30d $28/day (140%)" in menu_text
        assert "Pace history cached from" in menu_text
        assert "Last attempt 1m 15s ago" in menu_text
        assert "Retry in 20s" in menu_text
        assert "Oldest linked sync 1h ago" in menu_text
        session.call("AdvanceClock", "5")
        menu_text = string_reply(session.call("GetMenuText"))
        assert "Last attempt 1m 20s ago" in menu_text
        assert "Retry in 15s" in menu_text
        assert "Oldest linked sync 1h ago" in menu_text
        capture_menu.capture(geometry, label="retrying")


def test_authentication_required_has_no_retry_countdown(session: GnomeSession) -> None:
    with _menu(session, "authentication_required", "Sign in"):
        menu_text = string_reply(session.call("GetMenuText"))
        assert "Sign in to see flexible spending" not in menu_text
        assert "Sign in with Authentik" in menu_text
        assert "Last attempt 1m 15s ago" in menu_text
        assert "Sign-in required" not in menu_text
        assert "Your account is not connected." not in menu_text
        assert "Details:" not in menu_text
        assert "Retry in" not in menu_text


@pytest.mark.parametrize(
    ("fixture_name", "detail"), [("auth_generic", ""), ("auth_error", "Details: The refresh token was revoked")]
)
def test_sign_in_keeps_distinct_errors(session: GnomeSession, fixture_name: str, detail: str) -> None:
    with _menu(session, fixture_name, "Sign in"):
        menu_text = string_reply(session.call("GetMenuText"))
        assert "Sign in with Authentik" in menu_text
        if detail:
            assert detail in menu_text
        else:
            assert "Details:" not in menu_text


def test_custom_panel_items_and_pace_window(
    session: GnomeSession, capture_menu: GnomeMenuCapture, panel_settings: PanelSettings
) -> None:
    def state() -> dict[str, Any]:
        return cast(dict[str, Any], json.loads(string_reply(session.call("GetPanelState"))))

    # A saved order can predate current items, repeat one, or name a retired item.
    panel_settings(
        {
            "spend-panel-order": ["pace-window", "pace", "retired", "pace", "sparkline"],
            "spend-panel-visible": ["status", "balance", "pace-window", "pace", "sparkline"],
            "spend-pace-window": "7d",
            "spend-pace-format": "percent",
        }
    )
    with _menu(session, "panel_composition", "7d 110% $12.3k") as geometry:
        assert state() == {
            "items": ["pace-window", "pace", "sparkline", "status", "balance"],
            "level": "caution",
            "window": "7d",
            "icon_name": "dialog-warning-symbolic",
        }
        assert "$12,345 available" in string_reply(session.call("GetMenuText"))
        assert "7d $22/day (110%) · 30d $28/day (140%)" in string_reply(session.call("GetMenuText"))
        assert "Preferences" in string_reply(session.call("GetMenuText"))
        assert "Use 30-day pace" not in string_reply(session.call("GetMenuText"))
        assert "Pace history has coverage gaps" in string_reply(session.call("GetMenuText"))
        capture_menu.capture(geometry, label="custom panel 7d with sparkline", checkpoint="7d", left_padding=160)
    panel_settings({"spend-pace-window": "30d"})
    assert string_reply(session.call("GetPanelLabel")) == "30d 140% $12.3k"
    assert state()["level"] == "danger"
    geometry = session.open_menu()
    capture_menu.capture(geometry, label="custom panel 30d with sparkline", checkpoint="30d", left_padding=160)
    session.close_menu()
    panel_settings({"spend-panel-visible": ["pace-window"]})
    assert state()["items"] == ["pace-window"]
    assert string_reply(session.call("GetPanelLabel")) == "30d"
    panel_settings({"spend-panel-visible": ["pace"]})
    assert state()["items"] == ["pace"]
    assert string_reply(session.call("GetPanelLabel")) == "140%"
    panel_settings(
        {"spend-panel-order": ["sparkline", "pace", "balance", "status"], "spend-panel-visible": ["sparkline", "pace"]}
    )
    session.reload("/fixtures/panel_composition.json")
    assert state()["items"] == ["sparkline", "pace"]
    session.reload("/fixtures/allowance_paced.json")
    assert state()["items"] == ["sparkline-unavailable", "pace"]
    assert state()["level"] == "good"
    panel_settings({"spend-panel-visible": []})
    assert state()["items"] == ["status"]
    _assert_no_extension_error(session)


def test_pace_panel_setting_is_preserved_across_restart(
    plaid_gnome_session: PlaidGnomeSession, tmp_path_factory: pytest.TempPathFactory
) -> None:
    def set_panel_settings(session: GnomeSession) -> None:
        session.gsettings("set", _SETTINGS_SCHEMA, "spend-panel-visible", json.dumps(["pace"]))
        session.gsettings("set", _SETTINGS_SCHEMA, "spend-pace-format", json.dumps("percent"))
        session.gsettings(
            "set",
            _SETTINGS_SCHEMA,
            "spend-panel-order",
            json.dumps(["sparkline", "pace-window", "pace", "status", "balance"]),
        )

    with plaid_gnome_session(
        screenshot_dir=tmp_path_factory.mktemp("gnome-panel-settings"),
        environment={"DASHBOARD_SPEND_FIXTURE": "/fixtures/ready_allowance.json"},
        before_start=set_panel_settings,
    ) as session:
        assert json.loads(string_reply(session.call("GetPanelState")))["items"] == ["pace"]
        assert string_reply(session.call("GetPanelLabel")) == "90%"
        for method in ("DisableExtension", "EnableExtension"):
            result = session.exec(
                "gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell "
                f"--method org.gnome.Shell.Extensions.{method} {shlex.quote(session.extension)}"
            )
            assert result.exit_code == 0, exec_output(result)
        wait_until(lambda: session.control_available(session.destination), "extension did not restart")
        assert json.loads(string_reply(session.call("GetPanelState")))["items"] == ["pace"]


def test_sparkline_options(
    session: GnomeSession, capture_menu: GnomeMenuCapture, panel_settings: PanelSettings
) -> None:
    def sparkline_image() -> Image.Image:
        x, y, width, height = session.geometry("GetSparklineGeometry", interface=session.destination)
        return Image.open(BytesIO(session.screenshot())).convert("RGB").crop((x, y, x + width, y + height))

    try:
        panel_settings(
            {
                "spend-panel-visible": ["sparkline"],
                "spend-pace-window": "30d",
                "spend-sparkline-anchor-zero": True,
                "spend-sparkline-show-leash": True,
                "spend-sparkline-history-days": "30",
            }
        )
        session.reload("/fixtures/panel_composition.json")
        geometry = session.open_menu()
        assert "Sparkline: last 30 days of 30d averages" in string_reply(session.call("GetMenuText"))
        zero_with_leash = sparkline_image()
        capture_menu.capture(geometry, label="sparkline at zero with leash", checkpoint="zero-leash", left_padding=160)
        panel_settings({"spend-sparkline-leash-color": "#00ffff"})
        custom_leash = sparkline_image()
        assert ImageChops.difference(zero_with_leash, custom_leash).getbbox() is not None
        pixels = cast(list[tuple[int, int, int]], list(custom_leash.get_flattened_data()))
        assert any(g > r + 40 and b > r + 40 for r, g, b in pixels)
        capture_menu.capture(
            geometry, label="sparkline custom leash color", checkpoint="custom-leash", left_padding=160
        )
        panel_settings({"spend-sparkline-leash-color": ""})
        panel_settings({"spend-sparkline-anchor-zero": False})
        fitted_with_leash = sparkline_image()
        assert ImageChops.difference(zero_with_leash, fitted_with_leash).getbbox() is not None
        capture_menu.capture(geometry, label="sparkline fitted with leash", checkpoint="fitted-leash", left_padding=160)
        panel_settings({"spend-sparkline-show-leash": False})
        fitted_without_leash = sparkline_image()
        assert ImageChops.difference(fitted_with_leash, fitted_without_leash).getbbox() is not None
        pixels = cast(list[tuple[int, int, int]], list(fitted_without_leash.get_flattened_data()))
        assert any(g > r + 12 and g > b + 12 for r, g, b in pixels)
        assert any(r > g + 10 and g > b + 20 for r, g, b in pixels)
        assert any(r > g + 30 and r > b + 30 for r, g, b in pixels)
        capture_menu.capture(geometry, label="sparkline fitted without leash", checkpoint="fitted", left_padding=160)
        panel_settings({"spend-sparkline-history-days": "7"})
        assert "Sparkline: last 7 days of 30d averages" in string_reply(session.call("GetMenuText"))
        assert ImageChops.difference(fitted_without_leash, sparkline_image()).getbbox() is not None
        capture_menu.capture(geometry, label="sparkline seven-day history", checkpoint="seven-days", left_padding=160)
        session.reload("/fixtures/panel_flat.json")
        flat_pixels = cast(list[tuple[int, int, int]], list(sparkline_image().get_flattened_data()))
        assert any(g > r + 12 and g > b + 12 for r, g, b in flat_pixels)
        session.close_menu()
        _assert_no_extension_error(session)
    finally:
        session.close_menu()


def test_history_recovers_when_health_follows_view(
    session: GnomeSession, fixture_json_dir: Path, panel_settings: PanelSettings
) -> None:
    fixture = json.loads((fixture_json_dir / "panel_composition.json").read_text())
    session.reload("/fixtures/connecting_no_view.json")
    panel_settings({"spend-panel-visible": ["sparkline"]})
    with fake_daemon(session) as daemon:
        wait_until(lambda: daemon.counters()[2] == 1, "extension did not request the initial view")
        daemon.call("EmitSourceState", "unavailable", "Plaid request failed", "0", "unknown")
        daemon.call("SetView", json.dumps(fixture["view"]))

        def history_pending() -> bool:
            return string_reply(daemon.call("GetHistoryPending")) == "1"

        wait_until(history_pending, "extension did not request cached history")
        daemon.call("ReleaseGetHistory")
        wait_until(
            lambda: "Pace history unavailable" in string_reply(session.call("GetMenuText")),
            "extension did not show the missing history",
        )

        # The stream stays connected. Only health changes after this view.
        daemon.call("SetHistory", json.dumps(fixture["pace_history"]))
        daemon.call("EmitSourceState", "healthy", "", "1792065600", "current")
        wait_until(history_pending, "extension did not retry history on source recovery")
        daemon.call("ReleaseGetHistory")
        wait_until(
            lambda: json.loads(string_reply(session.call("GetPanelState")))["items"] == ["sparkline"],
            "extension did not draw the recovered history",
        )
        assert "Pace history cached" not in string_reply(session.call("GetMenuText"))
        _assert_no_extension_error(session)


def test_history_from_daemon_drops_stale_replies(
    session: GnomeSession, fixture_json_dir: Path, panel_settings: PanelSettings
) -> None:
    fixture = json.loads((fixture_json_dir / "panel_composition.json").read_text())
    session.reload("/fixtures/panel_composition.json")
    with fake_daemon(session) as daemon:
        wait_until(lambda: bool(string_reply(session.call("GetDaemonOwner"))), "daemon did not connect")
        daemon.call("SetView", json.dumps(fixture["view"]))
        daemon.call("SetHistory", json.dumps(fixture["pace_history"]))
        panel_settings({"spend-panel-visible": ["sparkline"]})

        def pending() -> int:
            return int(string_reply(daemon.call("GetHistoryPending")))

        wait_until(lambda: pending() == 1, "extension did not request pace history")
        daemon.call("ReleaseGetHistory")
        wait_until(
            lambda: json.loads(string_reply(session.call("GetPanelState")))["items"] == ["sparkline"],
            "extension did not draw daemon history",
        )

        daemon.call("SetHistory", "null")
        daemon.call("SetView", json.dumps(fixture["view"]))
        wait_until(lambda: pending() == 1, "extension did not refresh history")
        daemon.call("SetHistory", json.dumps(fixture["pace_history"]))
        daemon.call("SetView", json.dumps(fixture["view"]))
        wait_until(lambda: pending() == 2, "extension did not request the new history")
        daemon.call("ReleaseGetHistory")
        session.wait_for_paint()
        assert json.loads(string_reply(session.call("GetPanelState")))["items"] == ["sparkline"]
        assert "Pace history cached" not in string_reply(session.call("GetMenuText"))
        daemon.call("ReleaseGetHistory")
        wait_until(
            lambda: json.loads(string_reply(session.call("GetPanelState")))["items"] == ["sparkline"],
            "extension did not adopt the latest history",
        )

        daemon.call("SetHistory", "null")
        daemon.call("SetView", json.dumps(fixture["view"]))
        wait_until(lambda: pending() == 1, "extension did not request the unavailable history")
        daemon.call("ReleaseGetHistory")
        wait_until(
            lambda: "Pace history cached from" in string_reply(session.call("GetMenuText")),
            "extension did not mark the retained history as cached",
        )
        assert json.loads(string_reply(session.call("GetPanelState")))["items"] == ["sparkline"]
        daemon.call("ReleaseName")
        wait_until(lambda: not string_reply(session.call("GetDaemonOwner")), "daemon still connected")
        assert json.loads(string_reply(session.call("GetPanelState")))["items"] == ["status", "sparkline"]
        menu_text = string_reply(session.call("GetMenuText"))
        assert "Dashboard offline" in menu_text
        assert "Source health unknown · cached" in menu_text
        _assert_no_extension_error(session)


def test_indicators_toggle_independently(session: GnomeSession) -> None:
    quota_control = "works.allegedly.Dashboard.QuotaTest"

    def quota_visible() -> bool:
        return session.dbus_call(quota_control, "GetIndicatorVisible", interface=quota_control) == b"(true,)\n"

    def spend_visible() -> bool:
        return session.call("GetIndicatorVisible") == b"(true,)\n"

    assert quota_visible()
    assert spend_visible()
    with session.override_gsettings(_SETTINGS_SCHEMA) as set_spend:
        set_spend("spend-show-indicator", "false")
        wait_until(lambda: not spend_visible(), "spending indicator stayed visible")
        assert quota_visible()
    wait_until(spend_visible, "spending indicator did not return")

    with session.override_gsettings("org.gnome.shell.extensions.dashboard") as set_quota:
        set_quota("quota-show-indicator", "false")
        wait_until(lambda: not quota_visible(), "quota indicator stayed visible")
        assert spend_visible()
    wait_until(quota_visible, "quota indicator did not return")


def test_preferences_window_opens(
    session: GnomeSession, test_outputs: BoundTestOutputs, panel_settings: PanelSettings
) -> None:
    session.close_menu()
    session.call("HideOverview")
    wait_until(lambda: b"false" in session.call("GetOverviewVisible"), "GNOME overview did not close")
    before = Image.open(BytesIO(session.screenshot())).convert("RGB").crop((480, 80, 1440, 820))
    session.call("OpenPreferences")

    def preferences_visible() -> bool:
        after = Image.open(BytesIO(session.screenshot())).convert("RGB").crop((480, 80, 1440, 820))
        return sum(ImageStat.Stat(ImageChops.difference(before, after)).sum) > 1_000_000

    try:
        wait_until(preferences_visible, "GNOME did not show the panel preferences")
    except TimeoutError as error:
        result = session.exec(
            "gdbus call --session --timeout 10 --dest org.gnome.Shell.Extensions "
            "--object-path /org/gnome/Shell/Extensions --method org.gnome.Shell.Extensions.OpenExtensionPrefs "
            f"{shlex.quote(session.extension)} '' '{{}}'"
        )
        raise AssertionError(f"Preferences service call failed: {exec_output(result)}") from error
    test_outputs.publish(
        checkpoint="sparkline-disabled",
        role="screenshot",
        data=session.screenshot(),
        suffix="png",
        label="panel preferences",
        title=_GALLERY_TITLE,
    )

    # The preferences window is a separate process, so wait for its first
    # paint to settle before taking the baseline: an early capture can race
    # the initial rebuild and make the enabled/disabled diff meaningless.
    def _stable_crop() -> Image.Image:
        previous = None
        for _ in range(20):
            crop = Image.open(BytesIO(session.screenshot())).convert("RGB").crop((480, 80, 1440, 820))
            if previous is not None and ImageChops.difference(previous, crop).getbbox() is None:
                return crop
            previous = crop
            time.sleep(0.25)
        return previous  # type: ignore[return-value]

    _stable_crop()  # settle the window before taking the baseline
    disabled_full = Image.open(BytesIO(session.screenshot())).convert("RGB")
    panel_settings({"spend-panel-visible": ["status", "balance", "sparkline"]})

    def sparkline_controls_enabled() -> bool:
        enabled = Image.open(BytesIO(session.screenshot())).convert("RGB")
        return sum(ImageStat.Stat(ImageChops.difference(disabled_full, enabled)).sum) > 10_000

    wait_until(sparkline_controls_enabled, "preferences did not update when sparkline was enabled")
    test_outputs.publish(
        checkpoint="sparkline-enabled",
        role="screenshot",
        data=session.screenshot(),
        suffix="png",
        label="panel preferences with sparkline enabled",
        title=_GALLERY_TITLE,
    )


if __name__ == "__main__":
    pytest_bazel.main()
