"""Exercise the installed dashboard command across both data sources."""

import json
import sys

import pytest
import pytest_bazel
import respx
from dbus_fast import Message, Variant
from dbus_fast.constants import MessageType

from dashboard.desktop import cli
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


def test_shared_session(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    monkeypatch.delenv("DASHBOARD_BEARER_TOKEN", raising=False)
    logins = []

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
            assert message.member == "Get"
            assert message.interface == "org.freedesktop.DBus.Properties"
            assert message.body[0] == address.interface
            status, error = ("connected", "") if address == QUOTA else ("error", "offline")
            value = {"Status": status, "LastError": error}[message.body[1]]
            return Message(
                message_type=MessageType.METHOD_RETURN, reply_serial=1, signature="v", body=[Variant("s", value)]
            )

    monkeypatch.setattr(cli, "MessageBus", Bus)
    run(monkeypatch, "status")
    assert capsys.readouterr().out.splitlines() == ["Quota: connected", "Spending: error · offline"]
    run(monkeypatch, "login")
    assert logins == [QUOTA]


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
        assert "Plaid Spend" in result.out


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
