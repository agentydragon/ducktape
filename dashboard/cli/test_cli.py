"""Exercise the installed dashboard command across both data sources."""

import json
import sys

import pytest
import pytest_bazel
import respx
from dbus_fast import Message
from dbus_fast.constants import MessageType

from dashboard.cli import main
from dashboard.client import API_URL
from dashboard.dbus.session import BUS_NAME, QUOTA, SESSION, SPEND, SessionStatus, Snapshot

_NOW = "2026-12-18T12:00:00Z"
_QUOTAS = {"fetched_at": _NOW, "providers": []}
_SPENDING = {"generated_at": _NOW, "cards": [], "spending": {"status": "unconfigured"}}


def run(monkeypatch: pytest.MonkeyPatch, *args: str, code: int = 0) -> None:
    monkeypatch.setattr(sys, "argv", ["dashboard", *args])
    try:
        main.main()
    except SystemExit as exc:
        result = exc.code
    else:
        result = 0
    assert result == code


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
            assert message.destination == BUS_NAME
            assert message.interface == SESSION.interface
            assert message.path == SESSION.path
            if message.member in ("Login", "Logout", "Refresh"):
                return Message(message_type=MessageType.METHOD_RETURN, reply_serial=1)
            assert message.member in ("GetSnapshot", "GetStatus", "WaitForLoad")
            data = {}
            for key, address in (("quota", QUOTA), ("spend", SPEND)):
                status, error, raw = states[address.path]
                has_data = raw and (key == "quota" or json.loads(raw)["generated_at"])
                data[key] = {
                    "status": status,
                    "error": error,
                    "observed_at": 123456 if has_data else 0,
                    "source_health": "healthy" if status == "live" else "unknown",
                    "freshness": "current" if status == "live" else "cached" if has_data else "unknown",
                }
            auth = "authentication-required" if states[QUOTA.path][0] == "authentication-required" else "signed-in"
            body = [json.dumps({"authentication": auth, **data})]
            if message.member == "GetSnapshot":
                body.extend([states[QUOTA.path][2], states[SPEND.path][2] or "{}"])
            return Message(message_type=MessageType.METHOD_RETURN, reply_serial=1, signature="s" * len(body), body=body)

    for module in (main, main.quota, main.spend):
        monkeypatch.setattr(module, "MessageBus", Bus)
    return states


def test_shared_session(
    desktop: dict[str, tuple[str, str, str]], monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    desktop[QUOTA.path] = ("live", "", json.dumps(_QUOTAS))
    desktop[SPEND.path] = ("live", "", json.dumps(_SPENDING))
    run(monkeypatch, "status", "--json")
    status = json.loads(capsys.readouterr().out)
    assert status["authentication"] == "signed-in"
    run(monkeypatch, "--json")
    overview = json.loads(capsys.readouterr().out)
    assert overview["quota"]["state"] == status["quota"]
    assert overview["spend"]["view"] == _SPENDING
    run(monkeypatch, "--details")
    assert "No card data" in capsys.readouterr().out
    run(monkeypatch, "login")
    assert "Signed in. AI quotas and spending loaded." in capsys.readouterr().out
    run(monkeypatch, "refresh")
    assert "AI quotas and spending loaded." in capsys.readouterr().out
    run(monkeypatch, "logout")
    assert "Signed out" in capsys.readouterr().out


def test_connected_outage_is_distinct_from_offline(
    desktop: dict[str, tuple[str, str, str]], monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    async def read(_bus: object) -> Snapshot:
        session = SessionStatus.model_validate(
            {
                "authentication": "signed-in",
                "quota": {
                    "status": "live",
                    "source_health": "degraded",
                    "source_detail": "One account failed",
                    "freshness": "stale",
                    "observed_at": 123456,
                },
                "spend": {
                    "status": "live",
                    "source_health": "unavailable",
                    "source_detail": "Database unavailable",
                    "freshness": "cached",
                    "observed_at": 123456,
                },
            }
        )
        return Snapshot(session, json.dumps(_QUOTAS), json.dumps(_SPENDING))

    monkeypatch.setattr(Snapshot, "read", read)
    run(monkeypatch)
    output = capsys.readouterr().out
    assert "source degraded · stale" in output
    assert "source unavailable · cached" in output
    assert "offline" not in output
    for command, detail in (("aiquota", "One account failed"), ("spend", "Database unavailable")):
        run(monkeypatch, command, "--json")
        result = capsys.readouterr()
        assert json.loads(result.out)
        assert detail in result.err
        assert "offline" not in result.err


def test_login_waits_for_new_data_even_with_cached_quota(
    desktop: dict[str, tuple[str, str, str]], monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    desktop[QUOTA.path] = ("connecting", "", json.dumps(_QUOTAS))
    desktop[SPEND.path] = ("live", "", json.dumps(_SPENDING))
    run(monkeypatch, "login", code=1)
    result = capsys.readouterr()
    assert "AI quotas: still loading" in result.err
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
    desktop[QUOTA.path] = ("live", "", json.dumps(_QUOTAS))
    desktop[SPEND.path] = ("offline", "Service unavailable", "")
    run(monkeypatch, "login", code=1)
    result = capsys.readouterr()
    assert "Signed in. Some data is unavailable." in result.err
    assert "Spending: Service unavailable" in result.err
    assert "session unavailable" not in result.err
    assert "AI quotas and spending loaded" not in result.out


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
    for command in ("status", "aiquota", "spend"):
        run(monkeypatch, command, code=1 if not cached and command != "status" else 0)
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
    desktop[QUOTA.path] = ("live", "", json.dumps(_QUOTAS))
    desktop[SPEND.path] = ("offline", "Network down", json.dumps(_SPENDING))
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
        run(monkeypatch, "aiquota", "--json")
        assert json.loads(capsys.readouterr().out)["providers"] == []
        run(monkeypatch, "spend", "--json")
        assert json.loads(capsys.readouterr().out) == _SPENDING
        assert quotas.calls.last.request.headers["authorization"] == "Bearer test-token"
        assert spend.calls.last.request.headers["authorization"] == "Bearer test-token"
        quotas.respond(503)
        run(monkeypatch)
        result = capsys.readouterr()
        assert "503" in result.out
        assert "Spending" in result.out


@pytest.mark.parametrize("token", ["", "denied"])
def test_no_desktop_fallback(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str], token: str) -> None:
    monkeypatch.setenv("DASHBOARD_BEARER_TOKEN", token)
    monkeypatch.setattr(main, "MessageBus", lambda: pytest.fail("unexpected bus connection"))
    monkeypatch.setattr(main.spend, "MessageBus", main.MessageBus)
    monkeypatch.setattr(main.quota, "MessageBus", main.MessageBus)
    with respx.mock(base_url=API_URL, assert_all_called=False) as api:
        api.get("/api/quota/v1/quotas").respond(403)
        api.get("/api/spend/v2/view").respond(403)
        for command in ("aiquota", "spend"):
            run(monkeypatch, command, "--json", code=1)
            result = capsys.readouterr()
            assert not result.out
            assert result.err.startswith("AI quotas unavailable" if command == "aiquota" else "Spending unavailable")
            assert ("403" if token else "Invalid DASHBOARD_BEARER_TOKEN") in result.err
        run(monkeypatch, "login", code=1)
        run(monkeypatch, "status", code=1)
        assert len(api.calls) == (2 if token else 0)


@pytest.mark.parametrize("args", [(), ("aiquota",), ("spend",)])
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
        for command in ("aiquota", "spend", "login", "logout", "status", "refresh"):
            assert command in output


def test_generic_quota_command_is_not_registered(monkeypatch: pytest.MonkeyPatch) -> None:
    run(monkeypatch, "quota", code=2)


def test_spend_arguments(monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]) -> None:
    monkeypatch.setenv("DASHBOARD_BEARER_TOKEN", "test-token")
    with respx.mock(base_url=API_URL) as api:
        api.get("/api/spend/v2/view").respond(200, json=_SPENDING)
        run(monkeypatch, "spend", "--pace-window", "30d", "--history-days", "14", "--no-sparkline", "--json")
        assert json.loads(capsys.readouterr().out) == _SPENDING
        run(monkeypatch, "spend", "--history-days", "15", code=2)
        assert "--history-days" in capsys.readouterr().err
        assert len(api.calls) == 1


if __name__ == "__main__":
    pytest_bazel.main()
