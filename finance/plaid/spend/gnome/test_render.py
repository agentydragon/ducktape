"""Headless GNOME startup and screenshot tests for the Plaid Spend extension.

The test boots the shipped extension ZIP in a GNOME Shell session on Xvfb. It
first checks the normal startup path with the desktop daemon absent, then loads
synthetic views through a test-only D-Bus interface and captures the panel and
popup. No Plaid credentials, accounts, or live service are used.
"""

from __future__ import annotations

import json
import re
import shlex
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
from gnome.testing.fake_daemon import fake_daemon
from gnome.testing.session import GnomeMenuCapture, GnomeSession, exec_output, gnome_session, string_reply, wait_until

pytest_plugins = ("gnome.testing.fixtures",)

_EXTENSION_UUID = "plaid-spend@allegedly.works"
_SETTINGS_SCHEMA = "org.gnome.shell.extensions.plaid-spend"
_FIXTURE_NAMES = (
    "ready_allowance",
    "ready_two_cards",
    "authentication_required",
    "offline",
    "offline_cached_card",
    "offline_no_detail",
    "retrying",
)
_FIXTURE_DIR = "ducktape/finance/plaid/spend/gnome/fixtures"
_TEST_DBUS_DEST = "works.allegedly.PlaidSpendTest"
_TEST_DBUS_PATH = "/works/allegedly/PlaidSpendTest"
_FAKE_DBUS_DEST = "works.allegedly.PlaidSpendFake"
_FAKE_DBUS_PATH = "/works/allegedly/PlaidSpendFake"
_FAKE_DBUS_SERVICE = "ducktape/finance/plaid/spend/gnome/fake-daemon.js"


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


def test_extension_metadata_supports_gnome_50(extension_dir: Path) -> None:
    """Keep the distributed ZIP loadable by the GNOME Shell version on Rugged."""
    metadata = json.loads((extension_dir / "metadata.json").read_text())

    assert "50" in metadata["shell-version"]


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
    dest = tmp_path_factory.mktemp("plaid-spend-fixtures")
    runfiles_root = runfiles.root()
    for fixture_name in _FIXTURE_NAMES:
        source = runfiles_root / f"{_FIXTURE_DIR}/{fixture_name}.json"
        (dest / f"{fixture_name}.json").write_bytes(source.read_bytes())
    auth_fixture = json.loads((dest / "authentication_required.json").read_text())
    for name, error in (
        ("auth_generic", "Sign in to connect this computer"),
        ("auth_error", "The refresh token was revoked"),
    ):
        auth_fixture["error"] = error
        (dest / f"{name}.json").write_text(json.dumps(auth_fixture))
    for fixture_name, view in allowance_scenarios.items():
        fixture = {"status": "ready", "error": "", "view": view.model_dump(mode="json")}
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
        extension=_EXTENSION_UUID,
        fixture_dir=fixture_json_dir,
        fake_daemon_script=runfiles.root() / _FAKE_DBUS_SERVICE,
        destination=_TEST_DBUS_DEST,
        object_path=_TEST_DBUS_PATH,
    )


@pytest.fixture(scope="module")
def session(plaid_gnome_session: PlaidGnomeSession, tmp_path_factory: pytest.TempPathFactory) -> Iterator[GnomeSession]:
    with plaid_gnome_session(
        screenshot_dir=tmp_path_factory.mktemp("gnome-renders"),
        environment={"PLAID_SPEND_TEST": "1", "PLAID_SPEND_TEST_NOW": "2026-10-15T12:00:00.000Z"},
        display_size=(1920, 900),
        activate_display=True,
    ) as session:
        _assert_no_plaid_extension_error(session)
        yield session


def _set_panel_settings(
    session: GnomeSession, settings: dict[str, str | list[str] | bool], *, wait_for_paint: bool = True
) -> None:
    for key, value in settings.items():
        session.gsettings("set", _SETTINGS_SCHEMA, key, json.dumps(value, ensure_ascii=False))
    if wait_for_paint:
        session.wait_for_paint()


def _reset_panel_settings(session: GnomeSession) -> None:
    session.gsettings("reset-recursively", _SETTINGS_SCHEMA)
    session.wait_for_paint()


def test_fixture_preview_starts_without_daemon(
    plaid_gnome_session: PlaidGnomeSession, tmp_path_factory: pytest.TempPathFactory
) -> None:
    with plaid_gnome_session(
        screenshot_dir=tmp_path_factory.mktemp("gnome-fixture-preview"),
        environment={"PLAID_SPEND_FIXTURE": "/fixtures/ready_allowance.json"},
    ) as session:
        assert string_reply(session.call("GetDaemonOwner")) == ""

        def panel_state() -> dict[str, Any]:
            return cast(dict[str, Any], json.loads(string_reply(session.call("GetPanelState"))))

        _set_panel_settings(session, {"panel-visible": ["pace", "sparkline"]})
        wait_until(lambda: panel_state()["items"] == ["pace", "sparkline"], "fixture settings were not applied")
        assert string_reply(session.call("GetPanelLabel")) == "90%"
        _set_panel_settings(session, {"panel-visible": ["pace"]})
        wait_until(lambda: panel_state()["items"] == ["pace"], "sparkline was not hidden")
        _set_panel_settings(session, {"panel-visible": ["pace", "sparkline"]})
        wait_until(lambda: panel_state()["items"] == ["pace", "sparkline"], "fixture history was not retained")
        _assert_no_plaid_extension_error(session)


def test_host_daemon_uses_separate_session_bus(
    plaid_gnome_session: PlaidGnomeSession, tmp_path_factory: pytest.TempPathFactory
) -> None:
    host_bus = "unix:path=/tmp/plaid-host-bus"

    def host_command(session: GnomeSession, command: str) -> bytes:
        result = session.exec(f"DBUS_SESSION_BUS_ADDRESS={host_bus} {command}")
        stdout, stderr = exec_output(result)
        assert result.exit_code == 0, (stdout, stderr)
        return stdout

    def host_call(session: GnomeSession, method: str, *args: str) -> bytes:
        return host_command(
            session,
            f"gdbus call --session --dest {_FAKE_DBUS_DEST} --object-path {_FAKE_DBUS_PATH} "
            f"--method {_FAKE_DBUS_DEST}.{method} " + " ".join(shlex.quote(arg) for arg in args),
        )

    def start_host(session: GnomeSession) -> None:
        result = session.exec(f"dbus-daemon --session --fork --address={host_bus}")
        assert result.exit_code == 0, exec_output(result)
        host_command(session, "gjs -m /fake-daemon.js >/tmp/host-fake-daemon.log 2>&1 &")
        wait_until(
            lambda: (
                session.exec(
                    f"DBUS_SESSION_BUS_ADDRESS={host_bus} gdbus introspect --session "
                    f"--dest {_FAKE_DBUS_DEST} --object-path {_FAKE_DBUS_PATH}"
                ).exit_code
                == 0
            ),
            "host fake daemon did not start",
        )

    with plaid_gnome_session(
        screenshot_dir=tmp_path_factory.mktemp("gnome-host-daemon"),
        environment={"PLAID_SPEND_TEST": "1", "PLAID_SPEND_DEVKIT_HOST_BUS_ADDRESS": host_bus},
        before_start=start_host,
    ) as session:

        def pending_view() -> bool:
            return bool(re.search(rb"\(uint32 \d+, uint32 \d+, uint32 [1-9]\d*\)", host_call(session, "GetCounters")))

        wait_until(lambda: bool(string_reply(session.call("GetDaemonOwner"))), "host daemon was not connected")
        wait_until(pending_view, "host view was not requested")
        host_call(session, "ReleaseGetView")
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "$10", "host view was not loaded")
        host_call(session, "SetView", _card_view(2000))
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "$20", "host update was not received")
        host_call(session, "ReleaseName")
        wait_until(lambda: not string_reply(session.call("GetDaemonOwner")), "host daemon loss was not observed")
        host_call(session, "AcquireName")
        wait_until(lambda: bool(string_reply(session.call("GetDaemonOwner"))), "host daemon did not reconnect")
        wait_until(pending_view, "host view was not requested after reconnect")
        host_call(session, "ReleaseGetView")
        wait_until(lambda: string_reply(session.call("GetPanelLabel")) == "$20", "host view was not reloaded")
        _assert_no_plaid_extension_error(session)


def _card_view(amount_minor_units: int) -> str:
    return json.dumps(
        {
            "generated_at": "2026-10-15T12:00:00Z",
            "cards": [{"spend_minor_units": amount_minor_units, "currency": "USD"}],
            "spending": {"status": "unconfigured"},
        }
    )


def test_view_signal_wins_initial_get_and_owner_restart_rehydrates(session: GnomeSession) -> None:
    with fake_daemon(session, destination=_FAKE_DBUS_DEST, object_path=_FAKE_DBUS_PATH) as daemon:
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

        test_clock = datetime.fromisoformat("2026-10-15T12:00:00+00:00").timestamp()
        daemon.call("SetTiming", str(test_clock - 75), str(test_clock + 20))
        wait_until(
            lambda: all(
                text in string_reply(session.call("GetMenuText"))
                for text in ("Last attempt 1m 15s ago", "Retry in 20s")
            ),
            "extension did not project desktop retry properties",
        )

        daemon.call("SetViewSilently", _card_view(3000))
        daemon.call("ReleaseName")
        wait_until(
            lambda: string_reply(session.call("GetDaemonOwner")) == "",
            "extension did not observe the daemon going away",
        )
        assert "Last attempt" not in string_reply(session.call("GetMenuText"))
        daemon.call("AcquireName")
        wait_until(lambda: daemon.counters()[0] == 2, "extension did not rehydrate after daemon restart")
        daemon.call("ReleaseGetView")
        wait_until(
            lambda: string_reply(session.call("GetPanelLabel")) == "$30",
            "extension did not adopt the restarted daemon's view",
        )
        assert daemon.counters() == (2, 2, 0)


def _assert_no_plaid_extension_error(container: GnomeSession) -> None:
    log = container.log().decode(errors="replace")
    extension_error = f"/extensions/{_EXTENSION_UUID}/extension.js:"
    if extension_error in log or f"Extension {_EXTENSION_UUID}:" in log:
        raise AssertionError(f"GNOME logged a Plaid Spend extension error during default startup:\n{log}")


def test_status_icons_exist_in_the_gnome_theme(session: GnomeSession) -> None:
    result = session.exec(
        'gjs -c \'imports.gi.versions.Gtk = "4.0"; '
        "const { Gtk, Gdk } = imports.gi; Gtk.init(); "
        "const theme = Gtk.IconTheme.get_for_display(Gdk.Display.get_default()); "
        'for (const name of ["object-select-symbolic", "dialog-warning-symbolic", '
        '"dialog-error-symbolic", "dialog-question-symbolic"]) '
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
    return menu_text


@pytest.fixture
def capture_menu(session: GnomeSession, test_outputs: BoundTestOutputs) -> GnomeMenuCapture:
    return GnomeMenuCapture(session, test_outputs, title="Plaid Spend GNOME extension")


@pytest.mark.parametrize(
    ("fixture_name", "expected_label"),
    [
        ("ready_two_cards", "$149"),
        ("authentication_required", "Sign in"),
        ("offline", "Offline"),
        ("offline_cached_card", "Offline"),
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
            assert "Connection problem · figures may be stale" in menu_text
            assert "Spend: $123 / no limit set" in menu_text
            assert "Details: The network is unavailable." in menu_text
        elif fixture_name == "offline_no_detail":
            assert "Connection problem" in menu_text
            assert "figures may be stale" not in menu_text
            assert "No card data is available." in menu_text
            assert "Details:" not in menu_text
        capture_menu.capture(geometry, label=fixture_name.replace("_", " "))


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
        assert "View updated" not in menu_text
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


def test_partial_spending_keeps_pace_and_named_warning(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    session.close_menu()
    _set_panel_settings(session, {"panel-visible": ["sparkline"]})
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
        _reset_panel_settings(session)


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
    session: GnomeSession, capture_menu: GnomeMenuCapture
) -> None:
    with _menu(session, "retrying", "Offline") as geometry:
        menu_text = string_reply(session.call("GetMenuText"))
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
        assert "Details: Sign in to connect your Plaid account." not in menu_text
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


def test_custom_panel_items_and_pace_window(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    def state() -> dict[str, Any]:
        return cast(dict[str, Any], json.loads(string_reply(session.call("GetPanelState"))))

    try:
        # A saved order can predate current items, repeat one, or name a retired item.
        _set_panel_settings(
            session,
            {
                "panel-order": ["pace-window", "pace", "retired", "pace", "sparkline"],
                "panel-visible": ["status", "balance", "pace-window", "pace", "sparkline"],
                "pace-window": "7d",
            },
        )
        with _menu(session, "panel_composition", "7d 110% $12.3k") as geometry:
            assert state() == {
                "items": ["pace-window", "pace", "sparkline", "status", "balance"],
                "level": "caution",
                "window": "7d",
            }
            assert "$12,345 available" in string_reply(session.call("GetMenuText"))
            assert "7d $22/day (110%) · 30d $28/day (140%)" in string_reply(session.call("GetMenuText"))
            assert "Customize panel" in string_reply(session.call("GetMenuText"))
            assert "Use 30-day pace" not in string_reply(session.call("GetMenuText"))
            assert "Pace history has coverage gaps" in string_reply(session.call("GetMenuText"))
            capture_menu.capture(geometry, label="custom panel 7d with sparkline", checkpoint="7d", left_padding=160)
        _set_panel_settings(session, {"pace-window": "30d"})
        assert string_reply(session.call("GetPanelLabel")) == "30d 140% $12.3k"
        assert state()["level"] == "danger"
        geometry = session.open_menu()
        capture_menu.capture(geometry, label="custom panel 30d with sparkline", checkpoint="30d", left_padding=160)
        session.close_menu()
        _set_panel_settings(session, {"panel-visible": ["pace-window"]})
        assert state()["items"] == ["pace-window"]
        assert string_reply(session.call("GetPanelLabel")) == "30d"
        _set_panel_settings(session, {"panel-visible": ["pace"]})
        assert state()["items"] == ["pace"]
        assert string_reply(session.call("GetPanelLabel")) == "140%"
        _set_panel_settings(
            session, {"panel-order": ["sparkline", "pace", "balance", "status"], "panel-visible": ["sparkline", "pace"]}
        )
        session.reload("/fixtures/panel_composition.json")
        assert state()["items"] == ["sparkline", "pace"]
        session.reload("/fixtures/allowance_paced.json")
        assert state()["items"] == ["sparkline-unavailable", "pace"]
        assert state()["level"] == "good"
        _set_panel_settings(session, {"panel-visible": []})
        assert state()["items"] == ["status"]
        _assert_no_plaid_extension_error(session)
    finally:
        _reset_panel_settings(session)


def test_pace_panel_setting_is_preserved_across_restart(
    plaid_gnome_session: PlaidGnomeSession, tmp_path_factory: pytest.TempPathFactory
) -> None:
    def set_panel_settings(session: GnomeSession) -> None:
        _set_panel_settings(
            session,
            {"panel-visible": ["pace"], "panel-order": ["sparkline", "pace-window", "pace", "status", "balance"]},
            wait_for_paint=False,
        )

    with plaid_gnome_session(
        screenshot_dir=tmp_path_factory.mktemp("gnome-panel-settings"),
        environment={"PLAID_SPEND_FIXTURE": "/fixtures/ready_allowance.json"},
        before_start=set_panel_settings,
    ) as session:
        assert json.loads(string_reply(session.call("GetPanelState")))["items"] == ["pace"]
        assert string_reply(session.call("GetPanelLabel")) == "90%"
        for method in ("DisableExtension", "EnableExtension"):
            result = session.exec(
                "gdbus call --session --dest org.gnome.Shell --object-path /org/gnome/Shell "
                f"--method org.gnome.Shell.Extensions.{method} {shlex.quote(_EXTENSION_UUID)}"
            )
            assert result.exit_code == 0, exec_output(result)
        wait_until(
            lambda: (
                session.exec(
                    f"gdbus introspect --session --dest {_TEST_DBUS_DEST} --object-path {_TEST_DBUS_PATH}"
                ).exit_code
                == 0
            ),
            "extension did not restart",
        )
        assert json.loads(string_reply(session.call("GetPanelState")))["items"] == ["pace"]


def test_sparkline_options(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    def sparkline_image() -> Image.Image:
        match = re.search(rb"\((-?\d+),\s*(-?\d+),\s*(\d+),\s*(\d+)\)", session.call("GetSparklineGeometry"))
        assert match is not None
        x, y, width, height = (int(value) for value in match.groups())
        assert width > 0
        assert height > 0
        return Image.open(BytesIO(session.screenshot())).convert("RGB").crop((x, y, x + width, y + height))

    try:
        _set_panel_settings(
            session,
            {
                "panel-visible": ["sparkline"],
                "pace-window": "30d",
                "sparkline-anchor-zero": True,
                "sparkline-show-leash": True,
                "sparkline-history-days": "30",
            },
        )
        session.reload("/fixtures/panel_composition.json")
        geometry = session.open_menu()
        assert "Sparkline: last 30 days of 30d averages" in string_reply(session.call("GetMenuText"))
        zero_with_leash = sparkline_image()
        capture_menu.capture(geometry, label="sparkline at zero with leash", checkpoint="zero-leash", left_padding=160)
        _set_panel_settings(session, {"sparkline-leash-color": "#00ffff"})
        custom_leash = sparkline_image()
        assert ImageChops.difference(zero_with_leash, custom_leash).getbbox() is not None
        pixels = cast(list[tuple[int, int, int]], list(custom_leash.get_flattened_data()))
        assert any(g > r + 40 and b > r + 40 for r, g, b in pixels)
        capture_menu.capture(
            geometry, label="sparkline custom leash color", checkpoint="custom-leash", left_padding=160
        )
        _set_panel_settings(session, {"sparkline-leash-color": ""})
        _set_panel_settings(session, {"sparkline-anchor-zero": False})
        fitted_with_leash = sparkline_image()
        assert ImageChops.difference(zero_with_leash, fitted_with_leash).getbbox() is not None
        capture_menu.capture(geometry, label="sparkline fitted with leash", checkpoint="fitted-leash", left_padding=160)
        _set_panel_settings(session, {"sparkline-show-leash": False})
        fitted_without_leash = sparkline_image()
        assert ImageChops.difference(fitted_with_leash, fitted_without_leash).getbbox() is not None
        pixels = cast(list[tuple[int, int, int]], list(fitted_without_leash.get_flattened_data()))
        assert any(g > r + 12 and g > b + 12 for r, g, b in pixels)
        assert any(r > g + 10 and g > b + 20 for r, g, b in pixels)
        assert any(r > g + 30 and r > b + 30 for r, g, b in pixels)
        capture_menu.capture(geometry, label="sparkline fitted without leash", checkpoint="fitted", left_padding=160)
        _set_panel_settings(session, {"sparkline-history-days": "7"})
        assert "Sparkline: last 7 days of 30d averages" in string_reply(session.call("GetMenuText"))
        assert ImageChops.difference(fitted_without_leash, sparkline_image()).getbbox() is not None
        capture_menu.capture(geometry, label="sparkline seven-day history", checkpoint="seven-days", left_padding=160)
        session.reload("/fixtures/panel_flat.json")
        flat_pixels = cast(list[tuple[int, int, int]], list(sparkline_image().get_flattened_data()))
        assert any(g > r + 12 and g > b + 12 for r, g, b in flat_pixels)
        session.close_menu()
        _assert_no_plaid_extension_error(session)
    finally:
        _reset_panel_settings(session)


def test_history_from_daemon_drops_stale_replies(session: GnomeSession, fixture_json_dir: Path) -> None:
    fixture = json.loads((fixture_json_dir / "panel_composition.json").read_text())
    session.reload("/fixtures/panel_composition.json")
    try:
        with fake_daemon(session, destination=_FAKE_DBUS_DEST, object_path=_FAKE_DBUS_PATH) as daemon:
            wait_until(lambda: bool(string_reply(session.call("GetDaemonOwner"))), "daemon did not connect")
            daemon.call("SetHistory", json.dumps(fixture["pace_history"]))
            _set_panel_settings(session, {"panel-visible": ["sparkline"]})

            def pending() -> int:
                return int(string_reply(daemon.call("GetHistoryPending")))

            wait_until(lambda: pending() == 1, "extension did not request pace history")
            daemon.call("ReleaseGetHistory")
            wait_until(
                lambda: json.loads(string_reply(session.call("GetPanelState")))["items"] == ["sparkline"],
                "extension did not draw daemon history",
            )

            daemon.call("SetView", json.dumps(fixture["view"]))
            wait_until(lambda: pending() == 1, "extension did not refresh history")
            daemon.call("SetView", json.dumps(fixture["view"]))
            wait_until(lambda: pending() == 2, "extension did not request the new history")
            daemon.call("ReleaseGetHistory")
            session.wait_for_paint()
            assert json.loads(string_reply(session.call("GetPanelState")))["items"] == ["sparkline-unavailable"]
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
                lambda: "Pace history unavailable" in string_reply(session.call("GetMenuText")),
                "extension did not report the invalid history reply",
            )
            _assert_no_plaid_extension_error(session)
    finally:
        _reset_panel_settings(session)


def test_preferences_window_opens(session: GnomeSession, test_outputs: BoundTestOutputs) -> None:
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
            f"{shlex.quote(_EXTENSION_UUID)} '' '{{}}'"
        )
        raise AssertionError(f"Preferences service call failed: {exec_output(result)}") from error
    test_outputs.publish(
        checkpoint="sparkline-disabled",
        role="screenshot",
        data=session.screenshot(),
        suffix="png",
        label="panel preferences",
        title="Plaid Spend GNOME extension",
    )
    disabled = Image.open(BytesIO(session.screenshot())).convert("RGB").crop((480, 80, 1440, 820))
    try:
        _set_panel_settings(session, {"panel-visible": ["status", "balance", "sparkline"]})

        def sparkline_controls_enabled() -> bool:
            enabled = Image.open(BytesIO(session.screenshot())).convert("RGB").crop((480, 80, 1440, 820))
            return sum(ImageStat.Stat(ImageChops.difference(disabled, enabled)).sum) > 10_000

        wait_until(sparkline_controls_enabled, "preferences did not update when sparkline was enabled")
        test_outputs.publish(
            checkpoint="sparkline-enabled",
            role="screenshot",
            data=session.screenshot(),
            suffix="png",
            label="panel preferences with sparkline enabled",
            title="Plaid Spend GNOME extension",
        )
    finally:
        _reset_panel_settings(session)


if __name__ == "__main__":
    pytest_bazel.main()
