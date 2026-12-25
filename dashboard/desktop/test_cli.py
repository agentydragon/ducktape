"""Exercise the installed dashboard command across both data sources."""

import json
import sys

import pytest
import pytest_bazel
import respx
from dbus_fast import Message, Variant
from dbus_fast.constants import MessageType

from dashboard.desktop import bus, cli
from dashboard.desktop.bus import API_URL, BUS_NAME, QUOTA, SPEND

_NOW = "2026-12-18T12:00:00Z"
_QUOTAS = {"fetched_at": _NOW, "providers": []}
_SPENDING = {"generated_at": _NOW, "cards": [], "spending": {"status": "unconfigured"}}


def run(monkeypatch: pytest.MonkeyPatch, *args: str, code: int = 0) -> None:
    monkeypatch.setattr(sys, "argv", ["dashboard", *args])
    try:
        cli.main()
    except SystemExit as exc:
        result = exc.code
    else:
        result = 0
    assert result == code


def state_reply(status: str, error: str) -> Message:
    return Message(
        message_type=MessageType.METHOD_RETURN,
        reply_serial=1,
        signature="a{sv}",
        body=[{"Status": Variant("s", status), "LastError": Variant("s", error)}],
    )


def test_shared_session(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    monkeypatch.delenv("DASHBOARD_BEARER_TOKEN", raising=False)
    logins = []
    quota_updates = iter(["authorizing", "connecting", "connected"])
    spend_updates = iter(["authorizing", "ready", "ready"])

    class Bus:
        async def connect(self) -> Bus:
            return self

        def disconnect(self) -> None:
            pass

        async def call(self, message: Message) -> Message:
            assert message.destination == BUS_NAME
            address = {QUOTA.path: QUOTA, SPEND.path: SPEND}[str(message.path)]
            if message.member == "Login":
                assert message.interface == address.interface
                logins.append(address)
                return Message(message_type=MessageType.METHOD_RETURN, reply_serial=1)
            assert message.member == "GetAll"
            assert message.interface == "org.freedesktop.DBus.Properties"
            assert message.body[0] == address.interface
            if logins:
                return state_reply(next(quota_updates if address == QUOTA else spend_updates), "")
            status, error = ("connected", "") if address == QUOTA else ("error", "offline")
            return state_reply(status, error)

    monkeypatch.setattr(cli, "MessageBus", Bus)
    run(monkeypatch, "status")
    assert capsys.readouterr().out.splitlines() == ["Quota: connected", "Spending: error · offline"]
    run(monkeypatch, "login")
    assert logins == [QUOTA]
    assert not list(quota_updates)
    assert not list(spend_updates)
    assert capsys.readouterr().out.splitlines()[-1] == "Signed in. Quotas and spending loaded."


@pytest.fixture
def desktop(monkeypatch: pytest.MonkeyPatch) -> dict[str, tuple[str, str, str]]:
    monkeypatch.delenv("DASHBOARD_BEARER_TOKEN", raising=False)
    states: dict[str, tuple[str, str, str]] = {}

    class Bus:
        async def connect(self) -> Bus:
            return self

        def disconnect(self) -> None:
            pass

        async def call(self, message: Message) -> Message:
            if message.member == "Login":
                return Message(message_type=MessageType.METHOD_RETURN, reply_serial=1)
            status, error, raw = states[str(message.path)]
            if message.member == "GetView":
                return Message(message_type=MessageType.METHOD_RETURN, reply_serial=1, signature="s", body=[raw])
            assert message.member == "GetAll"
            return state_reply(status, error)

    for module in (cli, cli.quota, cli.spend):
        monkeypatch.setattr(module, "MessageBus", Bus)
    return states


def test_login_waits_for_new_data_even_with_cached_quota(
    desktop: dict[str, tuple[str, str, str]], monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    desktop[QUOTA.path] = ("connecting", "", json.dumps(_QUOTAS))
    desktop[SPEND.path] = ("ready", "", json.dumps(_SPENDING))
    monkeypatch.setattr(bus, "_INITIAL_LOAD_SECONDS", 0)
    run(monkeypatch, "login", code=1)
    result = capsys.readouterr()
    assert "Quotas: still loading" in result.err
    assert "Signed in" not in result.out
    assert "Spending" not in result.err
    run(monkeypatch)
    output = capsys.readouterr().out
    assert "AI quotas · loading · cached" in output
    assert "offline" not in output


def test_login_reports_sign_in_and_stream_failures(
    desktop: dict[str, tuple[str, str, str]], monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    desktop[QUOTA.path] = desktop[SPEND.path] = ("authentication-required", "Access denied", "")
    run(monkeypatch, "login", code=1)
    assert capsys.readouterr().err.count("Access denied") == 1
    desktop[QUOTA.path] = ("connected", "", json.dumps(_QUOTAS))
    desktop[SPEND.path] = ("error", "Service unavailable", "")
    run(monkeypatch, "spend", "login", code=1)
    assert "Spending: Service unavailable" in capsys.readouterr().err


@pytest.mark.parametrize("cached", [False, True])
def test_one_login_prompt(
    desktop: dict[str, tuple[str, str, str]],
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
    cached: bool,
) -> None:
    error = "Dashboard needs you to sign in"
    desktop[QUOTA.path] = ("authentication-required", error, json.dumps(_QUOTAS) if cached else "")
    desktop[SPEND.path] = (
        "authentication-required",
        error,
        json.dumps(_SPENDING if cached else {**_SPENDING, "generated_at": None}),
    )
    run(monkeypatch, code=0 if cached else 1)
    result = capsys.readouterr()
    assert not result.err
    assert result.out.startswith("Run `dashboard login` to sign in.")
    assert result.out.count("login") == 1
    assert error not in result.out
    assert "Offline" not in result.out
    assert "Disconnected" not in result.out
    for section in ("AI quotas", "Spending"):
        assert section + (" · cached " if cached else " · no cached data") in result.out
    for command in ("status", "quota", "spend"):
        run(monkeypatch, command, code=1 if not cached and command == "quota" else 0)
        result = capsys.readouterr()
        output = result.out + result.err
        assert output.count("dashboard login") == 1
        assert error not in output
        assert "plaid-spend login" not in output


def test_failed_sign_in_and_independent_recovery(
    desktop: dict[str, tuple[str, str, str]], monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    for address, view in ((QUOTA, _QUOTAS), (SPEND, _SPENDING)):
        desktop[address.path] = ("authentication-required", "Refresh token revoked", json.dumps(view))
    run(monkeypatch)
    output = capsys.readouterr().out
    assert output.count("Refresh token revoked") == 1
    assert output.count("dashboard login") == 1
    desktop[QUOTA.path] = ("connected", "", json.dumps(_QUOTAS))
    desktop[SPEND.path] = ("error", "Network down", json.dumps(_SPENDING))
    run(monkeypatch)
    output = capsys.readouterr().out
    assert output.startswith("AI quotas\n\nSpending · offline · cached ")
    assert "Network down" in output
    assert "login" not in output


def test_direct_views_and_partial_outage(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    monkeypatch.setenv("DASHBOARD_BEARER_TOKEN", "test-token")
    with respx.mock(base_url=API_URL) as api:
        quotas = api.get("/api/quota/v1/quotas").respond(200, json=_QUOTAS)
        spend = api.get("/api/spend/v2/view").respond(200, json=_SPENDING)
        run(monkeypatch, "quota", "--json")
        assert json.loads(capsys.readouterr().out)["providers"] == []
        run(monkeypatch, "spend", "--json")
        assert json.loads(capsys.readouterr().out) == _SPENDING
        assert quotas.calls.last.request.headers["authorization"] == "Bearer test-token"
        assert spend.calls.last.request.headers["authorization"] == "Bearer test-token"
        quotas.respond(503)
        run(monkeypatch)
        result = capsys.readouterr()
        assert "503" in result.err
        assert "Spending" in result.out


@pytest.mark.parametrize("token", ["", "denied"])
def test_no_desktop_fallback(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str], token: str) -> None:
    monkeypatch.setenv("DASHBOARD_BEARER_TOKEN", token)
    monkeypatch.setattr(cli, "MessageBus", lambda: pytest.fail("unexpected bus connection"))
    monkeypatch.setattr(cli.spend, "MessageBus", cli.MessageBus)
    monkeypatch.setattr(cli.quota, "MessageBus", cli.MessageBus)
    with respx.mock(base_url=API_URL, assert_all_called=False) as api:
        api.get("/api/quota/v1/quotas").respond(403)
        api.get("/api/spend/v2/view").respond(403)
        for command in ("quota", "spend"):
            run(monkeypatch, command, "--json", code=1)
            result = capsys.readouterr()
            assert not result.out
            assert result.err.startswith("Quota unavailable" if command == "quota" else "Spending unavailable")
            assert ("403" if token else "Invalid DASHBOARD_BEARER_TOKEN") in result.err
        run(monkeypatch, "login", code=1)
        run(monkeypatch, "spend", "status", code=1)
        assert len(api.calls) == (2 if token else 0)


@pytest.mark.parametrize("args", [(), ("quota",), ("spend",)])
def test_dashboard_help(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str], args: tuple[str, ...]
) -> None:
    monkeypatch.setenv("NO_COLOR", "1")
    monkeypatch.setenv("COLUMNS", "110")
    run(monkeypatch, *args, "--help")
    output = capsys.readouterr().out
    assert "Usage: " + " ".join(["dashboard", *args]) in output
    if args:
        assert "--json" in output
        assert "--details" in output
    else:
        for command in ("quota", "spend", "login", "status"):
            assert command in output


def test_spend_arguments(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    monkeypatch.setenv("DASHBOARD_BEARER_TOKEN", "test-token")
    with respx.mock(base_url=API_URL) as api:
        api.get("/api/spend/v2/view").respond(200, json=_SPENDING)
        run(monkeypatch, "spend", "show", "--pace-window", "30d", "--history-days", "14", "--no-sparkline", "--json")
        assert json.loads(capsys.readouterr().out) == _SPENDING
        run(monkeypatch, "spend", "--history-days", "15", code=2)
        assert "--history-days" in capsys.readouterr().err
        assert len(api.calls) == 1


if __name__ == "__main__":
    pytest_bazel.main()
