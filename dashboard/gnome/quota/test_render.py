"""Render-health + PR-visuals publication tests for the Dashboard extension's quota indicator.

A single test container (//gnome/test_image:gnome_shell_test_image)
is started once per module: boot.sh inside it brings up Xvfb, the
postinst-equivalent caches, and a long-lived dbus session bus, then
blocks. A single gnome-shell is started inside that container (also
once per module) and the extension exports a session-bus interface
(works.allegedly.Dashboard.QuotaTest, gated on DASHBOARD_QUOTA_FIXTURE) that lets this driver
swap fixture state, select connection state, open/close the popup, and query
the menu's screen geometry.

Each fixture renders to a single PNG capturing both the panel
indicator (with menu open, so the button shows its active state) and
the open popup menu below it. The crop spans from the menu's left edge
to the right edge of the screen and from the top of the panel to the
bottom of the menu — so reviewers see the indicator's icons / pace
labels and the menu's headers / bars / forecast strings in one image.
The fixtures themselves document the scenario each render covers.

The shared GNOME session waits for the extension to reach ENABLED. The
parametrized render test opens the menu and captures it for every fixture.
See `devinfra/pr_visuals/README.md` for the review policy.
"""

from __future__ import annotations

import json
import re
from collections.abc import Callable, Iterator
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path
from typing import cast

import pytest
import pytest_bazel
from python.runfiles import Runfiles

from dashboard.aiquota.models import FetchSuccess
from dashboard.aiquota.render.view_model import to_view
from dashboard.aiquota.testing.quota_fixtures import (
    BANKED_RESET_CASES,
    fixture_paths,
    load_quota_view_fixture,
    meter_quota_view,
    quota_fixture,
)
from devinfra.testing.output_writer import BoundTestOutputs
from gnome.testing.fake_daemon import fake_daemon
from gnome.testing.layout import ActorNode
from gnome.testing.session import (
    GnomeMenuCapture,
    GnomeSession,
    gnome_session,
    layout_debug_enabled,
    string_reply,
    wait_until,
)

pytest_plugins = ("gnome.testing.fixtures",)

_EMPTY_FIXTURE = "empty"

_FAKE_DBUS_SERVICE = "ducktape/dashboard/gnome/quota/fake-daemon.js"
_SETTINGS_SCHEMA = "org.gnome.shell.extensions.dashboard"


def _configure_personal_settings(session: GnomeSession) -> None:
    for key, value in (
        ("quota-panel-show-pace-unit", "false"),
        ("quota-popup-use-exhaustion-icon", "true"),
        ("quota-popup-show-reset-in", "false"),
    ):
        session.gsettings("set", _SETTINGS_SCHEMA, key, value)


@dataclass(frozen=True)
class _ProviderPopup:
    session: GnomeSession
    provider: str

    def text(self, method: str) -> str:
        return string_reply(self.session.call(method, self.provider))

    @property
    def header(self) -> str:
        return self.text("GetHeaderText")

    @property
    def balance(self) -> str:
        return self.text("GetBalanceText")

    @property
    def grants(self) -> str:
        return self.text("GetGrantText")

    @property
    def status(self) -> str:
        return self.text("GetStatusText")

    @property
    def burn(self) -> str:
        return self.text("GetBurnText")

    @property
    def reset(self) -> str:
        return self.text("GetResetText")

    @property
    def panel(self) -> str:
        return self.text("GetPanelText")

    @property
    def panel_tint(self) -> str:
        return self.text("GetPanelTint")

    @property
    def panel_icon_tint(self) -> str:
        return self.text("GetPanelIconTint")

    @property
    def windows(self) -> list[str]:
        return cast(list[str], json.loads(self.text("GetWindowRows")))

    @property
    def groups(self) -> list[dict[str, str]]:
        return cast(list[dict[str, str]], json.loads(self.text("GetReadingGroups")))

    def details(self, row: str) -> str:
        return string_reply(self.session.call("GetDetailsText", self.provider, row))


@pytest.fixture(scope="module")
def fixture_json_dir(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """Materialize the normal API view payload for the GNOME JS test hook."""
    dest = tmp_path_factory.mktemp("ai-quota-fixtures")
    for fixture_name, src in fixture_paths().items():
        data = load_quota_view_fixture(src)
        (dest / f"{fixture_name}.json").write_text(json.dumps(data, indent=2) + "\n")
    return dest


@pytest.fixture(scope="module")
def session(
    runfiles: Runfiles,
    gnome_shell_test_image: str,
    extension_dir: Path,
    fixture_json_dir: Path,
    tmp_path_factory: pytest.TempPathFactory,
) -> Iterator[GnomeSession]:
    with gnome_session(
        gnome_shell_test_image,
        extension_dir=extension_dir,
        indicator="quota",
        fixture_dir=fixture_json_dir,
        fake_daemon_script=runfiles.root() / _FAKE_DBUS_SERVICE,
        screenshot_dir=tmp_path_factory.mktemp("gnome-renders"),
        environment={"DASHBOARD_QUOTA_FIXTURE": f"/fixtures/{_EMPTY_FIXTURE}.json"},
        # Keep GNOME's centered privileged-session banner clear of the right-aligned menu.
        display_size=(1920, 1024),
        before_start=_configure_personal_settings,
    ) as session:
        yield session


@pytest.fixture
def capture_menu(session: GnomeSession, test_outputs: BoundTestOutputs) -> GnomeMenuCapture:
    return GnomeMenuCapture(
        session, test_outputs, title="AI quota GNOME extension", layout_debug=layout_debug_enabled()
    )


@pytest.fixture
def settings_override(session: GnomeSession) -> Iterator[Callable[[str, str], None]]:
    with session.override_gsettings(_SETTINGS_SCHEMA) as set_value:
        yield set_value


def _reload_fixture(session: GnomeSession, fixture_name: str) -> None:
    session.close_menu()
    session.reload(f"/fixtures/{fixture_name}.json")
    assert string_reply(session.call("GetStreamStatus")).startswith("Dashboard connected\nSource healthy · current")


def _multiple_accounts_with_mixed_pace() -> str:
    quotas = quota_fixture("multi_account_live_shape")
    for account_id, reset_seconds in (("example-pro", 290304), ("example-max", 302400)):
        provider = next(
            (
                provider
                for provider in quotas.providers
                if provider.provider == "codex" and provider.account_id == account_id
            ),
            None,
        )
        if provider is None:
            raise AssertionError(f"Missing Codex fixture account: {account_id}")
        result = provider.last_output.result
        assert isinstance(result, FetchSuccess)
        if len(result.windows) != 1:
            raise AssertionError("Codex fixture accounts need one quota window")
        result.windows[0].reset_seconds = reset_seconds
    return to_view(quotas, quotas.fetched_at).model_dump_json()


@pytest.mark.parametrize("fixture_name", tuple(fixture_paths()))
def test_render(session: GnomeSession, fixture_name: str, capture_menu: GnomeMenuCapture) -> None:
    _reload_fixture(session, fixture_name)
    geometry = session.open_menu()
    try:
        capture_menu.capture(geometry, label=fixture_name.replace("_", " "))
    finally:
        session.close_menu()


@pytest.mark.parametrize(("scenario", "default_visible", "known"), BANKED_RESET_CASES)
def test_banked_reset_visibility(
    session: GnomeSession, capture_menu: GnomeMenuCapture, scenario: str, default_visible: bool, known: bool
) -> None:
    _reload_fixture(session, f"banked_resets_{scenario}")
    popup = _ProviderPopup(session, "codex")
    assert (popup.reset == "Banked resets: 0") == default_visible
    assert ("Banked resets: 0" in popup.details("meters")) == (known and not default_visible)
    if known:
        session.open_menu()
        try:
            session.call("SetDetailsOpen", "codex", "meters", "true")
            session.wait_for_paint()
            capture_menu.capture(
                session.open_menu(), label=f"{scenario} zero reset details", checkpoint="reset-details"
            )
        finally:
            session.close_menu()


def test_banked_expiries_expand_at_reset_row(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    _reload_fixture(session, "multi_account_live_shape")
    popup = _ProviderPopup(session, "codex:example-max")
    assert "Banked resets: 2" in popup.reset
    assert "Banked resets" not in popup.details("meters")
    assert "Known expiries:" in popup.details("resets")
    assert "2026-02-02 12:00 UTC" in popup.details("resets")
    assert "2026-02-03 12:00 UTC" in popup.details("resets")
    session.open_menu()
    try:
        assert session.call("SetDetailsOpen", "codex:example-max", "resets", "true") == b"(true,)\n"
        capture_menu.capture(session.open_menu(), label="Banked reset expiries", checkpoint="reset-expiries")
    finally:
        session.close_menu()


def test_quota_bars_toggle_provider_details(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    _reload_fixture(session, "binding_summary")
    session.open_menu()
    try:
        assert len(_ProviderPopup(session, "codex").windows) == 2
        for index in (0, 1):
            assert session.call("GetDetailsOpen", "codex", "meters") == b"(false,)\n"
            assert session.call("ActivateMeter", "codex", str(index)) == b"(true,)\n"
            assert session.call("GetDetailsOpen", "codex", "meters") == b"(true,)\n"
            if index == 0:
                capture_menu.capture(session.open_menu(), label="Expanded quota bars", checkpoint="bar-details")
            assert session.call("ActivateMeter", "codex", str(index)) == b"(true,)\n"
    finally:
        session.close_menu()


def test_live_shaped_multiple_accounts(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    session.call("SetViewForTest", _multiple_accounts_with_mixed_pace())
    pro = _ProviderPopup(session, "codex:example-pro")
    maximum = _ProviderPopup(session, "codex:example-max")
    assert len(pro.windows) == len(maximum.windows) == 1
    assert "35%" in pro.windows[0]
    assert "80%" in maximum.windows[0]
    assert maximum.header == "Codex · Example Max · promax · 1,235 credits"
    assert pro.panel == "-17"
    assert maximum.panel == "+30"
    assert pro.panel_tint == "quota-cool"
    assert maximum.panel_tint == "quota-hot"
    assert pro.panel_icon_tint == ""
    assert maximum.panel_icon_tint == ""
    assert json.loads(string_reply(session.call("GetPanelProviders"))) == ["claude:example-claude", "codex:example-pro"]
    session.open_menu()
    try:
        assert session.call("ActivateMeter", "codex:example-pro", "0") == b"(true,)\n"
        assert session.call("GetDetailsOpen", "codex:example-pro", "meters") == b"(true,)\n"
        assert session.call("GetDetailsOpen", "codex:example-max", "meters") == b"(false,)\n"
        capture_menu.capture(session.open_menu(), label="Multiple accounts first expanded", checkpoint="first-expanded")
        assert session.call("ActivateMeter", "codex:example-max", "0") == b"(true,)\n"
        assert session.call("GetDetailsOpen", "codex:example-pro", "meters") == b"(false,)\n"
        assert session.call("GetDetailsOpen", "codex:example-max", "meters") == b"(true,)\n"
        capture_menu.capture(
            session.open_menu(), label="Multiple accounts second expanded", checkpoint="second-expanded"
        )
    finally:
        session.close_menu()


def test_panel_keeps_accounts_without_pace(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    pro = _ProviderPopup(session, "codex:example-pro")
    maximum = _ProviderPopup(session, "codex:example-max")
    withheld = "\N{EN DASH}"
    view = json.loads(_multiple_accounts_with_mixed_pace())
    accounts = [p for p in view["providers"] if p["provider"] == "codex"]
    for account in accounts:
        account["display_windows"][0]["pace"] = None
    session.call("SetViewForTest", json.dumps(view))
    assert (pro.panel, maximum.panel) == (withheld, withheld)
    geometry = session.open_menu()
    try:
        panel = ActorNode.model_validate_json(string_reply(session.call("GetPanelTree")))
        claude_label, pro_label, max_label = panel.with_style_class("quota-pace")
        _, codex_icon = panel.with_style_class("quota-icon")
        account_gap = max_label.x - (pro_label.x + pro_label.width)
        provider_gap = codex_icon.x - (claude_label.x + claude_label.width)
        assert pro_label.width > 0
        assert max_label.width > 0
        assert 0 < account_gap < provider_gap
        capture_menu.capture(geometry, label="Two accounts without a stable pace")
    finally:
        session.close_menu()

    accounts[0]["display_windows"][0]["pace"] = "0 pp"
    accounts[1]["display_windows"] = []
    accounts[1]["summary_index"] = None
    session.call("SetViewForTest", json.dumps(view))
    assert (pro.panel, maximum.panel) == ("0", "?")


@pytest.mark.parametrize("aggregate_freshness", ["current", "stale", "unknown"])
def test_panel_tints_follow_account_freshness_during_another_provider_failure(
    session: GnomeSession, aggregate_freshness: str
) -> None:
    view = json.loads(_multiple_accounts_with_mixed_pace())
    claude = next(provider for provider in view["providers"] if provider["provider"] == "claude")
    claude["display_windows"] = []
    claude["error_summary"] = "Refresh failed"
    codex_max = next(provider for provider in view["providers"] if provider["account_id"] == "example-max")
    codex_max["stale_since"] = view["presentation_at"]
    session.call("SetViewForTest", json.dumps(view))
    session.call("SetStreamStatus", "live", "")
    session.call("SetSourceState", "degraded", "one provider failed", aggregate_freshness)

    assert _ProviderPopup(session, "claude:example-claude").panel_tint == "quota-error"
    assert _ProviderPopup(session, "codex:example-pro").panel_tint == "quota-cool"
    assert _ProviderPopup(session, "codex:example-max").panel_tint == "quota-stale"
    assert json.loads(string_reply(session.call("GetPanelProviders"))) == ["claude:example-claude", "codex:example-pro"]

    codex_max["stale_since"] = None
    codex_max["display"]["source"] = "last_success"
    session.call("SetViewForTest", json.dumps(view))
    assert _ProviderPopup(session, "codex:example-pro").panel_tint == "quota-cool"
    assert _ProviderPopup(session, "codex:example-max").panel_tint == "quota-stale"

    for source_health, freshness in (("waiting", "unknown"), ("unavailable", "cached")):
        session.call("SetSourceState", source_health, "source cannot provide current data", freshness)
        assert _ProviderPopup(session, "claude:example-claude").panel_tint == "quota-stale"
        assert _ProviderPopup(session, "codex:example-pro").panel_tint == "quota-stale"
        assert _ProviderPopup(session, "codex:example-max").panel_tint == "quota-stale"

    session.call("SetSourceState", "degraded", "one provider failed", "current")
    assert _ProviderPopup(session, "codex:example-pro").panel_tint == "quota-cool"
    session.call("SetStreamStatus", "offline", "Dashboard transport lost")
    assert _ProviderPopup(session, "claude:example-claude").panel_tint == "quota-stale"
    assert _ProviderPopup(session, "codex:example-pro").panel_tint == "quota-stale"
    assert _ProviderPopup(session, "codex:example-max").panel_tint == "quota-stale"


def test_balance_disclosure_tracks_precision(session: GnomeSession, fixture_json_dir: Path) -> None:
    _reload_fixture(session, "openai_platform_credits")
    data = json.loads((fixture_json_dir / "openai_platform_credits.json").read_text())
    (provider,) = data["providers"]
    provider["grants"] = []
    session.call("SetViewForTest", json.dumps(data))
    popup = _ProviderPopup(session, "openai_platform")
    session.open_menu()
    try:
        assert not popup.windows
        assert "Details" not in string_reply(session.call("GetMenuText"))
        assert "exact $125.75" in popup.details("header")
        assert session.call("SetDetailsOpen", popup.provider, "header", "true") == b"(true,)\n"
        provider["balances"][0]["exact_value"] = None
        session.call("SetViewForTest", json.dumps(data))
        session.wait_for_paint()
        assert popup.header == "OpenAI API · Balance: $126"
        assert not popup.details("header")
        assert session.call("GetDetailsOpen", popup.provider, "header") == b"(false,)\n"
        assert session.call("SetDetailsOpen", popup.provider, "header", "true") == b"(false,)\n"
        assert "Details" not in string_reply(session.call("GetMenuText"))
        assert not session.actor_tree().with_style_class("quota-popup-grant-header")
        assert not any(arrow.visible for arrow in session.actor_tree().with_style_class("popup-menu-arrow"))
    finally:
        session.close_menu()


def test_disclosures_align_at_right_edge(session: GnomeSession) -> None:
    _reload_fixture(session, "platform_credits_with_subscription_resets")
    session.open_menu()
    try:
        tree = session.actor_tree()
        arrows = [arrow for arrow in tree.with_style_class("popup-menu-arrow") if arrow.visible and arrow.width]
        # Two meter stacks, Claude's inline balance, banked resets and three grants.
        assert len(arrows) == 7
        assert max(a.x for a in arrows) - min(a.x for a in arrows) <= 1
        assert all(a.x > tree.x + tree.width * 0.85 for a in arrows)
    finally:
        session.close_menu()


def test_zero_resets_move_into_details_when_a_different_window_passes_reset(session: GnomeSession) -> None:
    _reload_fixture(session, "banked_resets_exhausted")
    popup = _ProviderPopup(session, "codex")
    assert popup.reset == "Banked resets: 0"
    session.call("SetPresentationTime", str(datetime.fromisoformat("2026-01-15T12:01:00Z").timestamp() * 1000))
    assert not popup.reset
    assert "Banked resets: 0" in popup.details("meters")
    session.call("SetPresentationTime", str(datetime.fromisoformat("2026-01-15T12:11:00Z").timestamp() * 1000))
    assert "Stale" in popup.status
    assert "Banked resets: 0" in popup.details("meters")


def test_claude_prepaid_balance(session: GnomeSession) -> None:
    _reload_fixture(session, "claude_prepaid_balance")
    popup = _ProviderPopup(session, "claude")
    assert popup.header == "Claude · Balance: $123"
    assert "Claude prepaid credits" in popup.details("header")
    assert not popup.balance


@pytest.mark.parametrize(
    ("usage", "displayed", "value"), [(-5, -5, 0), (0, 0, 0), (99.9, 99, 99), (100, 100, 100), (105, 105, 100)]
)
def test_meter_accessibility(session: GnomeSession, usage: float, displayed: int, value: int) -> None:
    _reload_fixture(session, "binding_summary")
    view = meter_quota_view(usage)
    session.call("SetViewForTest", view.model_dump_json())
    session.open_menu()
    try:
        meters = json.loads(string_reply(session.call("GetMeterAccessibility", "codex")))
        assert meters[0] == {
            "role": "level bar",
            "name": "5h quota usage",
            "description": f"{displayed}% used, 50% of the window elapsed. Fill is quota used; tick is time elapsed.",
            "value": value,
            "minimum": 0,
            "maximum": 100,
        }
    finally:
        session.close_menu()


def test_claude_reset_grants(session: GnomeSession) -> None:
    _reload_fixture(session, "claude_reset_grants")
    grants = _ProviderPopup(session, "claude").grants
    assert "Fable resets: 2 left" in grants
    assert "Full resets: 1 left" in grants
    assert "paused" in grants
    session.open_menu()
    try:
        rows = json.loads(string_reply(session.call("GetGrantColumnPositions", "claude")))
        assert [row["cells"] for row in rows] == [
            ["Type", "Left", "Expires"],
            ["Fable resets", "2", "Jan 29, 12:00"],
            ["Full resets", "1", "Feb 15 · paused"],
        ]
        for column in ("amountEnd", "context"):
            positions = [row[column] for row in rows]
            assert max(positions) - min(positions) <= 1, rows
    finally:
        session.close_menu()


def test_claude_prepaid_balance_unavailable(session: GnomeSession) -> None:
    _reload_fixture(session, "claude_prepaid_balance_unavailable")
    popup = _ProviderPopup(session, "claude")
    assert popup.header == "Claude · Balance: unavailable"
    assert not popup.balance


def test_claude_prepaid_balance_stale(session: GnomeSession) -> None:
    _reload_fixture(session, "claude_prepaid_balance_stale")
    balance = _ProviderPopup(session, "claude").balance
    assert "Balance: $123" in balance
    assert "stale 1h ago" in balance


def test_stale_fallback(session: GnomeSession) -> None:
    _reload_fixture(session, "stale_fallback")
    popup = _ProviderPopup(session, "claude")
    assert "Balance: $123" in popup.header
    status = popup.status
    assert "Refresh failed" in status
    assert "Stale · observation" in status
    assert "HTTP 503 Service Unavailable" in popup.details("status")


def test_warnings_precede_windows_and_spend_follows_them(session: GnomeSession) -> None:
    _reload_fixture(session, "stale_fallback")
    session.open_menu()
    try:
        positions = json.loads(string_reply(session.call("GetRowPositions", "claude")))
        assert positions["status"] < positions["window"]
    finally:
        session.close_menu()

    _reload_fixture(session, "hot")
    popup = _ProviderPopup(session, "claude")
    assert "Extra usage enabled" not in popup.status
    assert "Extra spend this month: $3,142 of $5,000 limit · extra usage enabled" in popup.text("GetSpendText")
    assert "$3,141.59" in popup.details("spend")
    assert any("100%" in window for window in popup.windows)
    assert "⚡" in popup.panel

    _reload_fixture(session, "extra_enabled_not_burning")
    session.open_menu()
    try:
        popup = _ProviderPopup(session, "claude")
        assert "Extra spend" not in popup.status
        assert "Extra spend this month: $2,325" in popup.text("GetSpendText")
        positions = json.loads(popup.text("GetRowPositions"))
        assert positions["window"] < positions["spend"]
    finally:
        session.close_menu()


@pytest.mark.parametrize("fixture_name", ["extra_disabled_positive", "extra_spend_fallback"])
def test_monthly_spend_is_history_even_when_disabled_or_refresh_failed(
    session: GnomeSession, fixture_name: str
) -> None:
    _reload_fixture(session, fixture_name)
    popup = _ProviderPopup(session, "claude")
    assert "Extra spend this month: $26 of $100 limit" in popup.text("GetSpendText")
    assert "Extra spend" not in popup.status
    assert "No quota or balance readings" not in popup.status
    if popup.windows:
        session.open_menu()
        try:
            positions = json.loads(popup.text("GetRowPositions"))
            assert positions["window"] < positions["spend"]
        finally:
            session.close_menu()
    if fixture_name == "extra_spend_fallback":
        assert "Stale · observation" not in popup.status
        assert "Refresh failed" in popup.status
        assert "extra usage enabled" in popup.text("GetSpendText")
        assert "⚡" in popup.panel

        retained_view = json.loads(string_reply(session.call("GetCurrentView")))
        claude = next(provider for provider in retained_view["providers"] if provider["provider"] == "claude")
        claude["display"]["source"] = "last_success"
        claude["stale_since"] = None
        claude["stale_at"] = None
        session.call("SetViewForTest", json.dumps(retained_view))
        popup = _ProviderPopup(session, "claude")
        assert popup.panel_tint == "quota-stale"
        assert "⚡" in popup.panel
    else:
        assert "extra usage enabled" not in popup.status
        assert "⚡" not in popup.panel


@pytest.mark.parametrize("fixture_name", ["multi_window_reset_pending", "stale_paid_signals"])
def test_uncertain_paid_signals_are_suppressed_across_windows(session: GnomeSession, fixture_name: str) -> None:
    _reload_fixture(session, fixture_name)
    for provider in ("claude", "codex"):
        popup = _ProviderPopup(session, provider)
        assert "⚡" not in popup.panel
        assert "extra usage enabled" not in popup.status
        assert "paid credits available" not in popup.status
        if fixture_name == "multi_window_reset_pending":
            assert popup.panel.startswith("↻?")
            assert "awaiting updated usage" in popup.status
        else:
            assert popup.panel.startswith("~")
            assert "Stale · observation" in popup.status


@pytest.mark.parametrize("deadline", ["stale_at", "reset_at"])
def test_disconnected_view_drops_paid_signal_at_live_deadline(
    session: GnomeSession, fixture_json_dir: Path, deadline: str
) -> None:
    _reload_fixture(session, "paid_credits")
    popup = _ProviderPopup(session, "codex")
    assert "⚡" in popup.panel
    data = json.loads((fixture_json_dir / "paid_credits.json").read_text())
    provider = next(item for item in data["providers"] if item["provider"] == "codex")
    if deadline == "stale_at":
        provider["stale_at"] = data["fetched_at"]
    else:
        provider["display_windows"][0]["reset_at"] = data["fetched_at"]
    session.call("SetStreamStatus", "offline", "cached view retained")
    session.call("SetViewForTest", json.dumps(data))
    assert "⚡" not in popup.panel
    assert "paid credits available" not in popup.status
    assert len(popup.windows) == 2


def test_grant_disclosures_follow_individual_rows(session: GnomeSession, fixture_json_dir: Path) -> None:
    _reload_fixture(session, "openai_platform_credits")
    data = json.loads((fixture_json_dir / "openai_platform_credits.json").read_text())
    (provider,) = data["providers"]
    first, second = provider["grants"]
    first["expires_at"] = None
    session.call("SetViewForTest", json.dumps(data))
    popup = _ProviderPopup(session, "openai_platform")
    session.open_menu()
    try:
        rows = json.loads(string_reply(session.call("GetGrantColumnPositions", popup.provider)))
        assert rows[1]["cells"] == ["Grant", "$100", "Unknown"]
        assert not popup.details("grant:0")
        assert session.call("SetDetailsOpen", popup.provider, "grant:0", "true") == b"(false,)\n"
        assert session.call("SetDetailsOpen", popup.provider, "grant:1", "true") == b"(true,)\n"
        assert session.call("GetDetailsOpen", popup.provider, "grant:0") == b"(false,)\n"
        assert "Remaining: $25.75" in popup.details("grant:1")
        provider["grants"] = [second]
        session.call("SetViewForTest", json.dumps(data))
        assert len(popup.grants.splitlines()) == 1
        assert "Remaining: $25.75" in popup.details("grant:0")
        assert not popup.details("grant:1")
    finally:
        session.close_menu()


def test_openai_platform_credits(session: GnomeSession) -> None:
    _reload_fixture(session, "openai_platform_credits")
    popup = _ProviderPopup(session, "openai_platform")
    grants = popup.grants
    assert popup.header == "OpenAI API · Balance: $126"
    assert not popup.balance
    assert "Grant: $100 left" in grants
    assert "Grant: $26 left" in grants
    assert "expires" in grants
    assert "Original: $100.00" not in popup.details("grant:0")
    assert "Original: $30.00" not in popup.details("grant:0")
    assert "Original: $30.00" in popup.details("grant:1")
    assert string_reply(session.call("GetEmptyLabelText")) == "AI quota"


def test_platform_credits_with_subscription_resets(session: GnomeSession) -> None:
    _reload_fixture(session, "platform_credits_with_subscription_resets")
    claude = _ProviderPopup(session, "claude")
    assert "Balance: $26" in claude.header
    assert len(claude.windows) == 2

    codex = _ProviderPopup(session, "codex")
    resets = codex.reset
    assert "Banked resets: 3 · expiry: next known" in resets
    assert "1 unknown" in resets
    assert "Banked resets" not in codex.details("meters")
    assert "Known expiries:" in codex.details("resets")
    assert len(codex.windows) == 2

    openai = _ProviderPopup(session, "openai_platform")
    grants = openai.grants
    assert "Balance: $60" in openai.header
    assert not openai.balance
    assert "Grant: $60" in grants
    assert "Jun 1" in grants


def test_wire_fields(session: GnomeSession) -> None:
    _reload_fixture(session, "wire_fields")
    codex = _ProviderPopup(session, "codex")
    windows = codex.windows
    assert len(windows) == 1
    assert windows[0].startswith("visible (5h):")
    assert "45m" in windows[0]
    assert "pp" not in windows[0]
    assert "-55 pp" in codex.details("meters")
    assert "internal-only" not in "\n".join(windows)


def test_panel_pace_unit_setting(session: GnomeSession, settings_override: Callable[[str, str], None]) -> None:
    _reload_fixture(session, "binding_summary")
    claude = _ProviderPopup(session, "claude")
    codex = _ProviderPopup(session, "codex")
    zai = _ProviderPopup(session, "zai")
    assert claude.panel == "+10"
    assert codex.panel == "+18"
    assert zai.panel == "-15"
    assert (claude.panel_tint, codex.panel_tint, zai.panel_tint) == ("quota-warn", "quota-hot", "quota-cool")
    assert (claude.panel_icon_tint, codex.panel_icon_tint, zai.panel_icon_tint) == (
        "quota-warn",
        "quota-hot",
        "quota-cool",
    )
    settings_override("quota-panel-show-pace-unit", "true")
    wait_until(
        lambda: claude.panel == "+10 pp" and codex.panel == "+18 pp" and zai.panel == "-15 pp", "panel did not update"
    )
    assert "+10 pp" in claude.details("meters")


def test_popup_label_settings_update_live(session: GnomeSession, settings_override: Callable[[str, str], None]) -> None:
    _reload_fixture(session, "binding_summary")
    claude = _ProviderPopup(session, "claude")
    assert "↻ 2h 30m" in claude.windows[0]
    assert "📉 ~1h 40m" in claude.windows[0]
    settings_override("quota-popup-show-reset-in", "true")
    settings_override("quota-popup-use-exhaustion-icon", "false")
    wait_until(
        lambda: "↻ in 2h 30m" in claude.windows[0] and "0% left in ~1h 40m" in claude.windows[0],
        "popup labels did not update",
    )


def test_gsettings_override_restores_original_after_failure(session: GnomeSession) -> None:
    key = "quota-panel-show-pace-unit"
    assert session.gsettings("get", _SETTINGS_SCHEMA, key) == "false"

    def fail_during_override() -> None:
        with session.override_gsettings(_SETTINGS_SCHEMA) as set_value:
            set_value(key, "true")
            set_value(key, "false")
            set_value(key, "true")
            raise RuntimeError("test failure")

    with pytest.raises(RuntimeError, match="test failure"):
        fail_during_override()
    assert session.gsettings("get", _SETTINGS_SCHEMA, key) == "false"


def test_icon_setting_falls_back_for_older_server_views(session: GnomeSession, fixture_json_dir: Path) -> None:
    _reload_fixture(session, "binding_summary")
    data = json.loads((fixture_json_dir / "binding_summary.json").read_text())
    claude = next(provider for provider in data["providers"] if provider["provider"] == "claude")
    for window in claude["display_windows"]:
        window.pop("exhaustion_duration", None)
    session.call("SetViewForTest", json.dumps(data))
    assert "0% left in ~1h 40m" in _ProviderPopup(session, "claude").windows[0]


def test_binding_summary(session: GnomeSession) -> None:
    _reload_fixture(session, "binding_summary")
    assert _ProviderPopup(session, "claude").panel == "+10"
    assert any(re.search(r"↻ .*\s+with ~50% unused", row) for row in _ProviderPopup(session, "claude").windows)
    assert _ProviderPopup(session, "codex").panel == "+18"
    assert _ProviderPopup(session, "zai").panel == "-15"
    assert "1x burn · next 3x" in _ProviderPopup(session, "zai").burn
    assert "Forecasts use average usage since the window started." in _ProviderPopup(session, "claude").details(
        "meters"
    )


def test_window_columns_align_across_providers(session: GnomeSession) -> None:
    _reload_fixture(session, "binding_summary")
    session.open_menu()
    try:
        positions = [
            position
            for provider in ("claude", "codex", "zai")
            for position in json.loads(string_reply(session.call("GetWindowColumnPositions", provider)))
        ]
        assert len(positions) == 6
        for column in ("usage", "reset", "forecast"):
            assert max(row[column] for row in positions) - min(row[column] for row in positions) <= 1
    finally:
        session.close_menu()


def test_meter_tracks_share_one_width(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    """Every window meter spans the same width, whatever its fill or heading text."""
    _reload_fixture(session, "exhausted")
    geometry = session.open_menu()
    try:
        capture_menu.capture(geometry, label="meter widths")
        tracks = session.actor_tree().with_style_class("quota-bar-track")
        widths = {track.width for track in tracks if track.visible}
        assert len(tracks) >= 4
        assert max(widths) - min(widths) <= 1, f"meter widths differ: {sorted(widths)}"
    finally:
        session.close_menu()


def test_peak_burn_identifies_affected_models_in_compact_menu(session: GnomeSession) -> None:
    _reload_fixture(session, "zai_peak")
    popup = _ProviderPopup(session, "zai")
    burn = popup.burn
    assert "3x burn until" in burn
    assert "GLM-5.3, GLM-5-Turbo" in burn
    assert "Thu 06:00-10:00" not in burn
    assert "Thu 06:00-10:00" in popup.details("burn")
    geometry = session.open_menu()
    try:
        assert geometry[2] <= 480, f"peak scope widens popup: {geometry}"
    finally:
        session.close_menu()


def test_unknown_reset_shows_usage_without_elapsed_time(session: GnomeSession) -> None:
    _reload_fixture(session, "exhausted")
    session.open_menu()
    try:
        assert "↻ unknown" in _ProviderPopup(session, "claude").windows[0]
        meters = json.loads(string_reply(session.call("GetMeterAccessibility", "claude")))
        assert meters[0]["description"] == "0% used"
        ticks = session.actor_tree().with_style_class("quota-bar-tick")
        assert sum(tick.visible for tick in ticks) == 4
    finally:
        session.close_menu()


def test_unknown_reset_prevents_a_misleading_recovery_countdown(session: GnomeSession) -> None:
    _reload_fixture(session, "exhausted")
    quotas = quota_fixture("exhausted")
    claude = next(provider for provider in quotas.providers if provider.provider == "claude")
    result = claude.last_output.result
    assert isinstance(result, FetchSuccess)
    for window in result.windows:
        window.used_percent = 100
    session.call("SetViewForTest", to_view(quotas, quotas.fetched_at).model_dump_json())

    popup = _ProviderPopup(session, "claude")
    assert popup.panel == "↻?"
    assert "↻ unknown" in popup.windows[0]
    assert "↻ 3d 15h" in popup.windows[1]


def test_reset_pending(session: GnomeSession) -> None:
    _reload_fixture(session, "reset_pending")
    codex = _ProviderPopup(session, "codex")
    windows = codex.windows
    assert len(windows) == 1
    assert "awaiting update" in windows[0]
    assert "exhausted" not in windows[0]
    panel = codex.panel
    assert panel.startswith("↻?")
    assert "⚡" not in panel
    assert "Reset time passed · awaiting updated usage" in codex.status


def test_stale_observation(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    _reload_fixture(session, "stale_observation")
    claude = _ProviderPopup(session, "claude")
    status = claude.status
    panel = claude.panel
    windows = claude.windows
    assert "Stale · observation" in status
    assert panel.startswith("~")
    assert len(windows) == 1
    assert "pace:" not in windows[0]

    session.call("SetStreamStatus", "offline", "cached view retained")
    assert "Source health unknown · cached" in string_reply(session.call("GetStreamStatus"))
    disconnected_status = claude.status
    disconnected_panel = claude.panel
    assert "Stale · observation" in disconnected_status
    assert disconnected_panel.startswith("~")
    assert "cached view retained" in string_reply(session.call("GetConnectionDetails"))

    try:
        geometry = session.open_menu()
        capture_menu.capture(geometry, label="stale observation")
    finally:
        session.close_menu()


def test_paid_credits(session: GnomeSession) -> None:
    _reload_fixture(session, "paid_credits")
    codex = _ProviderPopup(session, "codex")
    windows = codex.windows
    assert len(windows) == 2
    assert "Codex · 2,746 credits" in codex.header
    assert "Banked resets: 0" in codex.reset
    assert "Included quota exhausted" not in codex.status
    assert "paid credits available" not in codex.status
    assert any("100%" in window for window in windows)
    assert "⚡" in codex.panel


def test_active_extra_usage_falls_back_to_status_without_monthly_spend_row(
    session: GnomeSession, fixture_json_dir: Path
) -> None:
    _reload_fixture(session, "hot")
    data = json.loads((fixture_json_dir / "hot.json").read_text())
    claude = next(provider for provider in data["providers"] if provider["provider"] == "claude")
    claude["monthly_extra_spend"] = None
    session.call("SetViewForTest", json.dumps(data))

    popup = _ProviderPopup(session, "claude")
    assert "Extra usage enabled" in popup.status
    assert "Extra spend" not in popup.text("GetSpendText")
    assert "100%" in " ".join(popup.windows)


def test_observed_account_2026_11_04(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    _reload_fixture(session, "observed_account_2026_11_04")
    claude = _ProviderPopup(session, "claude")
    codex = _ProviderPopup(session, "codex")
    anthropic = _ProviderPopup(session, "anthropic_platform")
    openai = _ProviderPopup(session, "openai_platform")
    assert len(claude.windows) == 1
    assert len(codex.windows) == 1
    assert "Claude · Balance:" in claude.header
    assert "Codex · 45,191 credits" in codex.header
    assert not claude.balance
    assert not codex.balance
    assert json.loads(string_reply(session.call("GetPanelProviders"))) == ["claude", "codex"]
    openai_grants = openai.grants
    assert len(openai_grants.splitlines()) == 3
    grants = anthropic.grants
    assert len(grants.splitlines()) == 2
    assert re.findall(r"expires ([^·\n]+)", grants) == ["Jul 1, 2027", "Nov 25"]
    assert re.findall(r"expires ([^·\n]+)", openai_grants) == ["Dec 1", "Jan 1, 2027", "Feb 1, 2027"]
    assert "scope:" not in grants
    ordinary = anthropic.details("grant:0")
    promo = anthropic.details("grant:1")
    assert "Remaining: $21.75" in ordinary
    assert "managed-agents-onprem" not in ordinary
    assert "Remaining: $21.75" not in promo
    assert promo.splitlines() == [
        "Original: $200.00",
        "Remaining: $197.93",
        "Expires: 2026-11-25 00:00 UTC",
        "Scope: agent_sdk, api, batch, console, managed-agents, managed-agents-onprem",
    ]

    geometry = session.open_menu()
    try:
        assert geometry[2] <= 480, f"account popup exceeds compact width: {geometry}"
        rows = json.loads(string_reply(session.call("GetGrantColumnPositions", openai.provider)))
        ends = [row["amountEnd"] for row in rows]
        assert max(ends) - min(ends) <= 1, rows
        assert session.call("SetDetailsOpen", anthropic.provider, "grant:1", "true") == b"(true,)\n"
        assert session.call("GetDetailsOpen", anthropic.provider, "grant:0") == b"(false,)\n"
        expanded = session.open_menu()
        assert expanded[2] <= 480, f"expanded scope widens account popup: {expanded}"
        capture_menu.capture(expanded, label="Observed account promo details", checkpoint="promo-details")
        session.call("SetDetailsOpen", anthropic.provider, "grant:1", "false")
    finally:
        session.close_menu()


def test_anthropic_organization_headers_and_group_transitions(session: GnomeSession) -> None:
    popup = _ProviderPopup(session, "anthropic_platform")
    _reload_fixture(session, "platform_credits_with_subscription_resets")
    assert popup.header == "Anthropic API · Shared org"
    (single,) = popup.groups
    assert single["header"] == ""
    assert single["balance"] == "Balance: $75"
    assert "Grant: $50" in single["grants"]
    assert "Promo grant: $25" in single["grants"]
    assert "scope: Claude API (Sonnet)" in single["grants"]
    assert "Shared org" not in single["grants"]
    assert all("Shared org" not in popup.details(f"grant:{index}") for index in range(2))

    _reload_fixture(session, "anthropic_platform_credits")
    assert popup.header == "Anthropic API"
    main, secondary = popup.groups
    assert main["header"] == "Main org"
    assert secondary["header"] == "Secondary org"
    assert main["balance"] == "Balance: $123"
    assert secondary["balance"] == "Balance: $50"
    assert "Grant: $85" in main["grants"]
    assert "Promo grant" in main["grants"]
    assert "scope: Claude API (Sonnet), Claude Code" in main["grants"]
    assert "scope: unscoped" not in main["grants"]
    assert "Main org" not in main["grants"]
    assert "Expired grant" not in main["grants"]
    assert secondary["grants"] == ""

    _reload_fixture(session, "platform_credits_with_subscription_resets")
    assert popup.header == "Anthropic API · Shared org"
    assert len(popup.groups) == 1


def test_anthropic_balance_error_remains_visible_under_its_header(
    session: GnomeSession, fixture_json_dir: Path
) -> None:
    data = json.loads((fixture_json_dir / "platform_credits_with_subscription_resets.json").read_text())
    provider = next(item for item in data["providers"] if item["provider"] == "anthropic_platform")
    provider["balances"][0].update(value="lookup failed", error="example lookup failure")
    session.close_menu()
    session.call("SetViewForTest", json.dumps(data))
    popup = _ProviderPopup(session, "anthropic_platform")
    assert popup.header == "Anthropic API · Shared org"
    assert popup.groups[0]["balance"] == "Balance: lookup failed"
    details = popup.details("balance")
    assert "Balance: example lookup failure" in details
    assert "Shared org" not in details


def test_disconnected_fallback_uses_provider_and_balance_age_deadlines(
    session: GnomeSession, fixture_json_dir: Path
) -> None:
    _reload_fixture(session, "claude_prepaid_balance_stale")
    data = json.loads((fixture_json_dir / "claude_prepaid_balance_stale.json").read_text())
    claude = next(provider for provider in data["providers"] if provider["provider"] == "claude")
    claude["display"]["source"] = "last_success"
    claude["stale_since"] = None
    claude["stale_at"] = "2026-01-15T12:10:00Z"
    claude["error_summary"] = "Refresh failed"
    claude["balances"][0].update(stale_since=None, observed_at="2026-01-15T11:55:00Z", stale_at="2026-01-15T12:05:00Z")
    session.call("SetStreamStatus", "offline", "cached view retained")
    session.call("SetViewForTest", json.dumps(data))
    popup = _ProviderPopup(session, "claude")
    assert "Stale" not in popup.status
    assert "Refresh failed" in popup.status
    assert "stale" not in popup.balance
    assert "Claude prepaid credits" in popup.details("header")
    assert not popup.details("balance")
    session.call("SetPresentationTime", str(datetime.fromisoformat("2026-01-15T12:05:00Z").timestamp() * 1000))
    assert "Stale" not in popup.status
    assert "stale 10m ago" in popup.balance
    assert not popup.details("header")
    assert "Claude prepaid credits" in popup.details("balance")
    session.call("SetPresentationTime", str(datetime.fromisoformat("2026-01-15T12:10:00Z").timestamp() * 1000))
    assert "Stale" in popup.status


def test_quota_row_escapes_markup_and_keeps_plain_text(
    session: GnomeSession, fixture_json_dir: Path, capture_menu: GnomeMenuCapture
) -> None:
    _reload_fixture(session, "hot")
    data = json.loads((fixture_json_dir / "hot.json").read_text())
    claude = next(provider for provider in data["providers"] if provider["provider"] == "claude")
    claude["display_windows"][0]["label"] = "Very long window <work & test>"
    claude["display_windows"][0]["forecast"] = "0% left in ~1h <estimate>"
    claude["display_windows"][0]["exhaustion_duration"] = "1h <estimate>"
    session.call("SetViewForTest", json.dumps(data))
    row = _ProviderPopup(session, "claude").windows[0]
    assert "Very long window <work & test>: 50%" in row
    assert "📉 ~1h <estimate>" in row
    menu = session.open_menu()
    try:
        session.wait_for_paint()
        (zai_window,) = json.loads(string_reply(session.call("GetWindowColumnPositions", "zai")))
        assert zai_window["forecastLines"] == 1
        capture_menu.capture(menu, label="Long quota label", checkpoint="long-label")
    finally:
        session.close_menu()


def test_first_window_moves_above_balance_and_back(session: GnomeSession, fixture_json_dir: Path) -> None:
    _reload_fixture(session, "claude_prepaid_balance_stale")
    data = json.loads((fixture_json_dir / "claude_prepaid_balance_stale.json").read_text())
    claude = next(provider for provider in data["providers"] if provider["provider"] == "claude")
    windows = claude["display_windows"][:1]
    assert len(windows) == 1
    claude["display_windows"] = []
    session.close_menu()
    session.call("SetViewForTest", json.dumps(data))
    claude["display_windows"] = windows
    session.call("SetViewForTest", json.dumps(data))
    session.open_menu()
    try:
        positions = json.loads(_ProviderPopup(session, "claude").text("GetRowPositions"))
        assert positions["window"] < positions["balance"]
    finally:
        session.close_menu()
    claude["display_windows"] = []
    session.call("SetViewForTest", json.dumps(data))
    assert _ProviderPopup(session, "claude").windows == []


def test_render_distinct_prepaid_and_quota_staleness(
    session: GnomeSession, fixture_json_dir: Path, capture_menu: GnomeMenuCapture
) -> None:
    data = json.loads((fixture_json_dir / "claude_prepaid_balance_stale.json").read_text())
    claude = next(provider for provider in data["providers"] if provider["provider"] == "claude")
    claude["stale_since"] = "2026-01-15T11:00:00Z"
    claude["stale_at"] = "2026-01-15T11:10:00Z"
    claude["balances"][0]["stale_since"] = "2026-01-15T10:00:00Z"
    fixture_path = fixture_json_dir / "claude_distinct_staleness.json"
    fixture_path.write_text(json.dumps(data, indent=2) + "\n")
    session.close_menu()
    session.reload("/fixtures/claude_distinct_staleness.json")

    popup = _ProviderPopup(session, "claude")
    assert "Stale · observation 1h old" in popup.status
    assert "Balance: $123 · stale 2h ago" in popup.balance

    geometry = session.open_menu()
    try:
        positions = json.loads(popup.text("GetRowPositions"))
        assert positions["status"] < positions["window"] < positions["balance"]
        capture_menu.capture(geometry, label="Claude distinct staleness")
    finally:
        session.close_menu()


def test_view_connection_error_is_visible(session: GnomeSession, fixture_json_dir: Path) -> None:
    _reload_fixture(session, "hot")
    data = json.loads((fixture_json_dir / "hot.json").read_text())
    data["connection_error"] = "ConnectError: DNS lookup failed"
    session.call("SetStreamStatus", "live", "")
    session.call("SetViewForTest", json.dumps(data))
    assert "ConnectError: DNS lookup failed" in string_reply(session.call("GetConnectionDetails"))


def test_render_disconnected_stream(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    _reload_fixture(session, "hot")
    last_view = string_reply(session.call("GetCurrentView"))
    error = "ReadError: Connection to quota API was lost"
    with fake_daemon(session) as daemon:
        daemon.call("SetViewSilently", last_view)
        session.call("ConnectDaemon")
        wait_until(lambda: daemon.counters()[0] == 1, "extension did not request initial view")
        daemon.call("ReleaseGetView")
        daemon.call("EmitStreamStatus", "offline", error)
        wait_until(
            lambda: string_reply(session.call("GetConnectionDetails")) == f"Desktop sync error: {error}",
            "daemon LastError property did not reach the visible popup row",
        )
        assert string_reply(session.call("GetCurrentView")) == last_view

        session.call("SetSyncState", "958", "1019", "1000")
        stream_status = string_reply(session.call("GetStreamStatus"))
        assert stream_status.startswith("Dashboard offline\nSource health unknown · cached")
        assert stream_status.endswith("Last attempt 42s ago · Retry in 19s")
        assert _ProviderPopup(session, "claude").panel_tint == "quota-stale"
        session.call("SetSyncState", "958", "1019", "1001")
        assert string_reply(session.call("GetStreamStatus")).endswith("Last attempt 43s ago · Retry in 18s")
        session.call("SetSyncState", "958", "1019", "1000")
        geometry = session.open_menu()
        try:
            capture_menu.capture(geometry, label="stream disconnected")
        finally:
            session.close_menu()

        daemon.call("EmitStreamStatus", "live", "")
        wait_until(
            lambda: (
                string_reply(session.call("GetConnectionDetails")) == ""
                and string_reply(session.call("GetStreamStatus")).startswith(
                    "Dashboard connected\nSource healthy · current"
                )
            ),
            "popup did not clear the error on reconnect",
        )
        session.call("SetSyncState", "958", "0", "1000")
        live_status = string_reply(session.call("GetStreamStatus"))
        assert live_status.endswith("Last attempt 42s ago")
        assert live_status.count("Dashboard connected") == 1
    wait_until(lambda: string_reply(session.call("GetDaemonOwner")) == "", "extension did not observe daemon shutdown")


def test_sign_in_action_calls_dashboard_daemon(session: GnomeSession) -> None:
    with fake_daemon(session) as daemon:
        session.call("ConnectDaemon")
        wait_until(lambda: daemon.counters()[2] == 1, "extension did not request initial view")
        daemon.call("ReleaseGetView")
        assert session.call("ActivateSignIn") == b"(false,)\n"
        daemon.call("EmitStreamStatus", "authentication-required", "Refresh token revoked")
        wait_until(
            lambda: "Refresh token revoked" in string_reply(session.call("GetConnectionDetails")),
            "quota sign-in details did not reach the popup",
        )
        assert session.call("ActivateSignIn") == b"(true,)\n"
        wait_until(lambda: daemon.call("GetLoginCalls") == b"(uint32 1,)\n", "quota sign-in did not call Login")
    wait_until(lambda: string_reply(session.call("GetDaemonOwner")) == "", "extension did not observe daemon shutdown")


def test_source_health_transitions_keep_transport_connected(session: GnomeSession) -> None:
    with fake_daemon(session) as daemon:
        session.call("ConnectDaemon")
        wait_until(lambda: daemon.counters()[2] == 1, "extension did not request initial view")
        daemon.call("ReleaseGetView")

        daemon.call("EmitSourceState", "degraded", "quota API is delayed", "1792324800", "current")
        wait_until(
            lambda: "Source degraded · current" in string_reply(session.call("GetStreamStatus")),
            "extension did not show degraded source health",
        )
        status = string_reply(session.call("GetStreamStatus"))
        assert status.startswith("Dashboard connected\n")
        assert "quota API is delayed" in status
        assert "Sign in with Authentik" not in string_reply(session.call("GetMenuText"))

        daemon.call("EmitSourceState", "unavailable", "provider request failed", "1792324800", "cached")
        wait_until(
            lambda: "Source unavailable · cached" in string_reply(session.call("GetStreamStatus")),
            "extension did not show unavailable source health",
        )
        status = string_reply(session.call("GetStreamStatus"))
        assert status.startswith("Dashboard connected\n")
        assert "provider request failed" in status
        assert "Sign in with Authentik" not in string_reply(session.call("GetMenuText"))

        daemon.call("EmitSourceState", "healthy", "", "1792324800", "current")
        wait_until(
            lambda: "Source healthy · current" in string_reply(session.call("GetStreamStatus")),
            "extension did not restore healthy source status",
        )


def test_render_disconnected_without_snapshot(session: GnomeSession, capture_menu: GnomeMenuCapture) -> None:
    _reload_fixture(session, _EMPTY_FIXTURE)
    empty_view = json.dumps({"fetched_at": "2026-10-18T12:00:00Z", "providers": []})
    session.call("SetViewForTest", empty_view)
    session.call("SetStreamStatus", "offline", "Dashboard service unavailable")
    session.wait_for_paint()
    geometry = session.open_menu()
    try:
        capture_menu.capture(geometry, label="stream disconnected without snapshot")
    finally:
        session.close_menu()


def test_startup_without_readings(session: GnomeSession) -> None:
    _reload_fixture(session, _EMPTY_FIXTURE)
    session.call("SetStreamStatus", "starting", "")
    assert string_reply(session.call("GetStreamStatus")) == "Starting desktop client…"
    session.call("SetViewForTest", _view_json(1))
    session.call("SetStreamStatus", "connecting", "")
    session.call("SetSyncState", "958", "1019", "1000")
    assert string_reply(session.call("GetStreamStatus")) == (
        "Connecting to Dashboard…\nLast attempt 42s ago · Retry in 19s"
    )


def _view_json(revision: int) -> str:
    return json.dumps({"fetched_at": f"2026-10-18T12:00:0{revision}Z", "providers": []})


def test_view_signal_wins_getter_and_owner_restart_invalidates_reply(
    session: GnomeSession, fixture_json_dir: Path, capture_menu: GnomeMenuCapture
) -> None:
    with fake_daemon(session) as daemon:
        session.call("ConnectDaemon")
        wait_until(lambda: daemon.counters()[0] == 1, "extension did not request initial view")

        signal_view = (fixture_json_dir / "hot.json").read_text()
        daemon.call("SetView", signal_view)
        wait_until(
            lambda: string_reply(session.call("GetCurrentView")) == signal_view, "extension did not adopt ViewChanged"
        )
        daemon.call("ReleaseGetView")
        assert string_reply(session.call("GetCurrentView")) == signal_view
        assert daemon.counters() == (1, 1, 0)
        assert string_reply(session.call("GetStreamStatus")).startswith("Dashboard connected\nSource healthy · current")

        daemon.call("SetViewSilently", _view_json(3))
        session.call("FetchView")
        wait_until(lambda: daemon.counters()[0] == 2, "extension did not start second getter")
        daemon.call("SetViewSilently", _view_json(4))
        daemon.call("ReleaseName")
        wait_until(
            lambda: string_reply(session.call("GetDaemonOwner")) == "", "extension did not observe daemon shutdown"
        )
        daemon.call("ReleaseGetView")
        assert string_reply(session.call("GetCurrentView")) == signal_view

        daemon.call("AcquireName")
        wait_until(lambda: daemon.counters()[0] == 3, "extension did not rehydrate after restart")
        session.call("SetSyncState", "958", "0", "1000")
        assert string_reply(session.call("GetStreamStatus")) == (
            "Connecting to Dashboard…\nShowing cached data\nLast attempt 42s ago"
        )
        assert string_reply(session.call("GetCurrentView")) == signal_view
        assert _ProviderPopup(session, "claude").panel_tint == "quota-stale"
        geometry = session.open_menu()
        try:
            capture_menu.capture(geometry, label="reconnecting with cached quotas")
        finally:
            session.close_menu()
        daemon.call("ReleaseGetView")
        restarted_view = _view_json(4)
        wait_until(
            lambda: string_reply(session.call("GetCurrentView")) == restarted_view,
            "extension did not adopt restarted daemon's current view",
        )
        assert daemon.counters() == (3, 3, 0)


def test_client_freshness_deadline_suppresses_cached_projections(session: GnomeSession, fixture_json_dir: Path) -> None:
    data = json.loads((fixture_json_dir / "binding_summary.json").read_text())
    provider = next(item for item in data["providers"] if item["provider"] == "codex")
    assert any(window["forecast"] for window in provider["display_windows"])
    provider["stale_at"] = data["fetched_at"]
    session.close_menu()
    session.reload("/fixtures/binding_summary.json")
    session.call("SetViewForTest", json.dumps(data))
    codex = _ProviderPopup(session, "codex")
    rows = "\n".join(codex.windows)
    assert "0% left in" not in rows
    assert "📉" not in rows
    assert "on pace" not in rows
    assert " pace:" not in codex.details("meters")


if __name__ == "__main__":
    pytest_bazel.main()
