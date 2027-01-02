import json
import re
from datetime import UTC, date, datetime, timedelta
from pathlib import Path
from typing import Any, cast

import httpx
import pytest
import pytest_bazel
import respx

from dashboard.aiquota.config import CodexSettings
from dashboard.aiquota.models import (
    FetchError,
    FetchSuccess,
    HistoryKind,
    ResetCreditsObservation,
    TokenActivityDay,
    TokenActivityObservation,
    UsageAttributionObservation,
    UsageBreakdownObservation,
)
from dashboard.aiquota.providers.cli_proxy_api import (
    MANAGEMENT_API_CALL_PATH,
    MANAGEMENT_AUTH_FILES_PATH,
    CLIProxyAPIManagementClient,
)
from dashboard.aiquota.providers.client import ProviderClientFactory, provider_client
from dashboard.aiquota.providers.codex import (
    DAILY_USAGE_ATTRIBUTION_URL,
    DAILY_WORKSPACE_USAGE_URL,
    OAUTH_CLIENT_ID,
    PROFILE_URL,
    RESET_CREDITS_URL,
    TOKEN_URL,
    USAGE_URL,
    CodexProvider,
    _to_success,
    _UsageResponse,
)
from testing.jwt_fixture import stub_jwt

if __name__ == "__main__":
    pytest_bazel.main()


def _jwt(exp: datetime) -> str:
    return stub_jwt({"exp": int(exp.timestamp())})


def _auth(
    access_token: str,
    refresh_token: str = "refresh-token",
    account_id: str = "workspace-1",
    last_refresh: datetime | None = None,
) -> dict[str, Any]:
    return {
        "OPENAI_API_KEY": "stale-api-key",
        "auth_mode": "chatgpt",
        "tokens": {
            "id_token": "id-token",
            "access_token": access_token,
            "refresh_token": refresh_token,
            "account_id": account_id,
        },
        "last_refresh": (last_refresh or datetime.now(UTC)).isoformat().replace("+00:00", "Z"),
    }


_USAGE_BODY = {
    "rate_limit": {"primary_window": {"used_percent": 12.5, "limit_window_seconds": 18000, "reset_after_seconds": 120}}
}

_DAILY_USAGE_BODY = {
    "group_by": "day",
    "balance_unit": "credits",
    "data": [
        {
            "date": "2026-08-25",
            "totals": {
                "uncached_text_input_tokens": 100,
                "cached_text_input_tokens": 800,
                "text_output_tokens": 30,
                "text_total_tokens": 930,
                "credits": 1.25,
            },
            "clients": [{"client_id": "cli", "cached_text_input_tokens": 800, "text_output_tokens": 30}],
            "models": [{"model": "test-model", "credits": 1.25, "turns": 3}],
        }
    ],
}

_ATTRIBUTION_BODY = {
    "group_by": "day",
    "units": "percent",
    "data": [
        {
            "date": "2026-08-25",
            "models": [{"model": "test-model", "speed": "fast", "credits": 17.5}],
            "product_surface_usage_values": {"cli": 20.5},
            "attribution": [
                {
                    "model": "test-model",
                    "surface": "cli",
                    "thread_source": "local",
                    "turn_trigger": "user",
                    "value": 12.5,
                }
            ],
        }
    ],
}


def _mock_daily_usage(mock: respx.MockRouter, *, status: int = 200) -> None:
    mock.get(url__regex=re.compile(re.escape(DAILY_WORKSPACE_USAGE_URL) + r"\?.*")).mock(
        return_value=httpx.Response(status, json=_DAILY_USAGE_BODY)
    )
    mock.get(url__regex=re.compile(re.escape(DAILY_USAGE_ATTRIBUTION_URL) + r"\?.*")).mock(
        return_value=httpx.Response(status, json=_ATTRIBUTION_BODY)
    )


def _provider(path: Path) -> CodexProvider:
    return CodexProvider(CodexSettings(auth_path=path), provider_client())


def _management_provider() -> CodexProvider:
    return CodexProvider(
        CodexSettings(),
        provider_client(),
        CLIProxyAPIManagementClient("http://cliproxy.test/v0/management", "management-key", provider_client()),
    )


def _fixture(name: str) -> dict[str, Any]:
    return cast(dict[str, Any], json.loads((Path(__file__).parent / "fixtures" / name).read_text()))


@pytest.fixture
def token() -> str:
    return _jwt(datetime.now(UTC) + timedelta(days=10))


@pytest.fixture
def auth_path(tmp_path: Path, token: str) -> Path:
    path = tmp_path / "auth.json"
    path.write_text(json.dumps(_auth(token)))
    return path


def test_usage_response_parses_null_additional_rate_limits() -> None:
    usage = _UsageResponse.model_validate(
        {
            "plan_type": "pro",
            "rate_limit": {
                "allowed": True,
                "limit_reached": False,
                "primary_window": {
                    "used_percent": 96,
                    "limit_window_seconds": 604800,
                    "reset_after_seconds": 128369,
                    "reset_at": 1789805391,
                },
                "secondary_window": None,
            },
            "code_review_rate_limit": None,
            "additional_rate_limits": None,
            "model_usage": {"gpt-6-astra": {"available": True, "available_at": None, "credits_would_enable": False}},
            "credits": {
                "has_credits": False,
                "unlimited": False,
                "overage_limit_reached": False,
                "balance": "0",
                "approx_local_messages": [0, 0],
                "approx_cloud_messages": [0, 0],
            },
            "spend_control": {"reached": False, "individual_limit": None},
            "rate_limit_reached_type": None,
            "promo": None,
            "rate_limit_reset_credits": {"available_count": 0, "applicable_available_count": 0},
        }
    )

    assert usage.additional_rate_limits is None
    assert usage.rate_limit is not None
    assert usage.rate_limit.primary_window is not None
    assert usage.rate_limit.primary_window.used_percent == 96
    result = _to_success(usage)
    assert result.paid_credits is None
    assert result.available_reset_credits == 0
    assert result.reset_credit_expiry_lookup_failed is False


def test_paid_credit_balance_is_distinct_from_banked_resets() -> None:
    usage = _UsageResponse.model_validate(
        {
            **_USAGE_BODY,
            "credits": {"has_credits": True, "unlimited": False, "balance": "2745.7597130000"},
            "rate_limit_reset_credits": {"available_count": 2},
        }
    )
    result = _to_success(usage)
    assert result.paid_credits is not None
    assert result.paid_credits.balance == "2745.7597130000"
    assert result.available_reset_credits == 2


@pytest.mark.parametrize("stale_refresh", [False, True], ids=["expired-jwt", "old-refresh-with-opaque-token"])
async def test_refreshes_stale_auth_before_usage(tmp_path: Path, stale_refresh: bool) -> None:
    auth = _auth(
        "opaque" if stale_refresh else _jwt(datetime.now(UTC) - timedelta(minutes=5)), refresh_token="old-refresh"
    )
    if stale_refresh:
        auth["last_refresh"] = "2020-01-02T03:04:05.123456789Z"
    fresh = _jwt(datetime.now(UTC) + timedelta(days=10))
    path = tmp_path / "auth.json"
    path.write_text(json.dumps(auth))
    seen_get_tokens: list[str] = []

    def usage_side_effect(request: httpx.Request) -> httpx.Response:
        seen_get_tokens.append(request.headers["Authorization"].removeprefix("Bearer "))
        return httpx.Response(200, json=_USAGE_BODY)

    with respx.mock(assert_all_called=False) as mock:
        post_route = mock.post(TOKEN_URL).mock(
            return_value=httpx.Response(
                200, json={"access_token": fresh, "refresh_token": "new-refresh", "id_token": "new-id"}
            )
        )
        mock.get(USAGE_URL).mock(side_effect=usage_side_effect)
        output = await _provider(path).fetch()

    assert post_route.call_count == 1
    assert json.loads(post_route.calls.last.request.read()) == {
        "client_id": OAUTH_CLIENT_ID,
        "grant_type": "refresh_token",
        "refresh_token": "old-refresh",
    }
    assert isinstance(output.result, FetchSuccess)
    assert seen_get_tokens == [fresh]
    saved = json.loads(path.read_text())
    assert saved["tokens"]["access_token"] == fresh
    assert saved["tokens"]["refresh_token"] == "new-refresh"
    assert saved["tokens"]["id_token"] == "new-id"


async def test_unauthorized_reloads_changed_auth_before_refreshing(tmp_path: Path) -> None:
    old = _jwt(datetime.now(UTC) + timedelta(days=10))
    fresh = _jwt(datetime.now(UTC) + timedelta(days=11))
    path = tmp_path / "auth.json"
    path.write_text(json.dumps(_auth(old, refresh_token="old-refresh")))
    seen_get_tokens: list[str] = []

    def usage_side_effect(request: httpx.Request) -> httpx.Response:
        auth = request.headers["Authorization"].removeprefix("Bearer ")
        seen_get_tokens.append(auth)
        if len(seen_get_tokens) == 1:
            path.write_text(json.dumps(_auth(fresh, refresh_token="new-refresh")))
            return httpx.Response(401, text="unauthorized")
        return httpx.Response(200, json=_USAGE_BODY)

    with respx.mock(assert_all_called=False) as mock:
        post_route = mock.post(TOKEN_URL).mock(
            side_effect=AssertionError("token refresh should not be called after auth file changed")
        )
        mock.get(USAGE_URL).mock(side_effect=usage_side_effect)
        output = await _provider(path).fetch()

    assert isinstance(output.result, FetchSuccess)
    assert seen_get_tokens == [old, fresh]
    assert post_route.call_count == 0


async def test_refresh_failure_uses_token_written_by_another_process(tmp_path: Path) -> None:
    expired = _jwt(datetime.now(UTC) - timedelta(minutes=5))
    fresh = _jwt(datetime.now(UTC) + timedelta(days=10))
    path = tmp_path / "auth.json"
    path.write_text(json.dumps(_auth(expired, refresh_token="old-refresh")))
    seen_get_tokens: list[str] = []

    def post_side_effect(request: httpx.Request) -> httpx.Response:
        path.write_text(json.dumps(_auth(fresh, refresh_token="new-refresh")))
        return httpx.Response(401, json={"error": {"code": "refresh_token_reused"}})

    def usage_side_effect(request: httpx.Request) -> httpx.Response:
        seen_get_tokens.append(request.headers["Authorization"].removeprefix("Bearer "))
        return httpx.Response(200, json=_USAGE_BODY)

    with respx.mock(assert_all_called=False) as mock:
        mock.post(TOKEN_URL).mock(side_effect=post_side_effect)
        mock.get(USAGE_URL).mock(side_effect=usage_side_effect)
        output = await _provider(path).fetch()

    assert isinstance(output.result, FetchSuccess)
    assert seen_get_tokens == [fresh]
    assert json.loads(path.read_text())["tokens"]["refresh_token"] == "new-refresh"


async def test_refresh_failure_without_new_auth_returns_fetch_error(tmp_path: Path) -> None:
    expired = _jwt(datetime.now(UTC) - timedelta(minutes=5))
    path = tmp_path / "auth.json"
    path.write_text(json.dumps(_auth(expired, refresh_token="old-refresh")))

    with respx.mock(assert_all_called=False) as mock:
        mock.post(TOKEN_URL).mock(return_value=httpx.Response(401, json={"error": {"code": "refresh_token_reused"}}))
        mock.get(USAGE_URL).mock(side_effect=AssertionError("usage should not be fetched after refresh failure"))
        output = await _provider(path).fetch()

    assert isinstance(output.result, FetchError)


async def test_usage_timeout_error_is_not_blank(auth_path: Path) -> None:
    def usage_timeout(request: httpx.Request) -> None:
        raise httpx.ReadTimeout("", request=request)

    with respx.mock(assert_all_called=False) as mock:
        mock.get(USAGE_URL).mock(side_effect=usage_timeout)
        output = await _provider(auth_path).fetch()

    assert isinstance(output.result, FetchError)
    assert "ReadTimeout" in output.result.error


async def test_weekly_primary_window_preserves_provider_duration(auth_path: Path) -> None:
    with respx.mock(assert_all_called=False) as mock:
        mock.get(USAGE_URL).mock(return_value=httpx.Response(200, json=_fixture("codex_weekly_primary.json")))
        output = await _provider(auth_path).fetch()

    assert isinstance(output.result, FetchSuccess)
    assert len(output.result.windows) == 2
    assert output.result.windows[0].window_seconds == 7 * 86400
    assert output.result.windows[0].used_percent == 6
    assert output.result.windows[0].name is None
    assert output.result.windows[1].name == "GPT-5.3-Codex-Spark"
    assert not output.result.windows[1].display
    assert output.result.available_reset_credits is None
    assert output.result.reset_credit_expiry_lookup_failed is False


async def test_usage_surfaces_authoritative_banked_reset_count(auth_path: Path) -> None:
    usage = {
        **_USAGE_BODY,
        # Codex may cap or omit detail rows. Never derive the count from them.
        "rate_limit_reset_credits": {"available_count": 3, "credits": []},
    }
    details = {
        "credits": [
            {
                "id": "expiring",
                "reset_type": "codexRateLimits",
                "status": "available",
                "granted_at": "2026-09-01T09:00:00Z",
                "expires_at": "2026-09-20T09:00:00Z",
            },
            {
                "id": "permanent",
                "reset_type": "codexRateLimits",
                "status": "available",
                "granted_at": "2026-09-01T09:00:00Z",
                "expires_at": None,
            },
        ]
    }

    with respx.mock(assert_all_called=False) as mock:
        mock.get(USAGE_URL).mock(return_value=httpx.Response(200, json=usage))
        mock.get(RESET_CREDITS_URL).mock(return_value=httpx.Response(200, json=details))
        output = await _provider(auth_path).fetch()

    assert isinstance(output.result, FetchSuccess)
    assert output.result.available_reset_credits == 3
    assert output.result.available_reset_credit_expiries == [datetime(2026, 9, 20, 9, 0, tzinfo=UTC)]
    assert output.result.reset_credit_expiry_lookup_failed is False


_USAGE_WITH_ONE_BANKED_RESET = {**_USAGE_BODY, "rate_limit_reset_credits": {"available_count": 1}}
_PRIVATE_RESPONSE_BODY = "private-reset-credit-id"
_MALFORMED_EXPIRY_DETAILS = {
    "credits": [
        {
            "id": "bad-expiry",
            "reset_type": "codexRateLimits",
            "status": "available",
            "granted_at": "2026-09-01T09:00:00Z",
            "expires_at": "not-a-date",
        }
    ]
}


@pytest.mark.parametrize(
    ("details", "logged"),
    [
        pytest.param(httpx.Response(503, text=_PRIVATE_RESPONSE_BODY), "HTTPStatusError, HTTP 503", id="http-error"),
        pytest.param(httpx.ConnectTimeout(""), "ConnectTimeout", id="timeout"),
        pytest.param(
            httpx.Response(200, json=_MALFORMED_EXPIRY_DETAILS),
            "reset-credit detail fetch failed",
            id="malformed-expiry",
        ),
    ],
)
async def test_credit_detail_failure_keeps_the_authoritative_banked_count(
    auth_path: Path, token: str, caplog: pytest.LogCaptureFixture, details: httpx.Response | Exception, logged: str
) -> None:
    with respx.mock(assert_all_called=False) as mock:
        mock.get(USAGE_URL).mock(return_value=httpx.Response(200, json=_USAGE_WITH_ONE_BANKED_RESET))
        mock.get(RESET_CREDITS_URL).mock(side_effect=[details])
        output = await _provider(auth_path).fetch()

    assert isinstance(output.result, FetchSuccess)
    assert len(output.result.windows) == 1
    assert output.result.available_reset_credits == 1
    assert output.result.available_reset_credit_expiries == []
    assert output.result.reset_credit_expiry_lookup_failed is True
    assert logged in caplog.text
    assert "retaining count only" in caplog.text
    assert token not in caplog.text
    assert _PRIVATE_RESPONSE_BODY not in caplog.text


async def test_empty_credit_details_are_not_a_lookup_failure(auth_path: Path) -> None:
    with respx.mock(assert_all_called=False) as mock:
        mock.get(USAGE_URL).mock(return_value=httpx.Response(200, json=_USAGE_WITH_ONE_BANKED_RESET))
        mock.get(RESET_CREDITS_URL).mock(return_value=httpx.Response(200, json={"credits": []}))
        output = await _provider(auth_path).fetch()

    assert isinstance(output.result, FetchSuccess)
    assert output.result.available_reset_credits == 1
    assert output.result.available_reset_credit_expiries == []
    assert output.result.reset_credit_expiry_lookup_failed is False


async def test_management_api_uses_runtime_codex_auth_index() -> None:
    usage = {**_USAGE_BODY, "additional_rate_limits": None}

    with respx.mock(assert_all_called=False) as mock:
        auth_files = mock.get("http://cliproxy.test/v0/management" + MANAGEMENT_AUTH_FILES_PATH).mock(
            return_value=httpx.Response(
                200,
                json={
                    "files": [
                        {"provider": "claude", "auth_index": "other-provider-auth"},
                        {"provider": "codex", "auth_index": "disabled-auth", "disabled": True},
                        {"provider": "codex", "auth_index": "unavailable-auth", "unavailable": True},
                        {"provider": "codex", "auth_index": "codex-auth", "disabled": False},
                    ]
                },
            )
        )
        api_call = mock.post("http://cliproxy.test/v0/management" + MANAGEMENT_API_CALL_PATH).mock(
            return_value=httpx.Response(
                200,
                json={"status_code": 200, "header": {"Content-Type": ["application/json"]}, "body": json.dumps(usage)},
            )
        )

        output = await _management_provider().fetch()

    assert isinstance(output.result, FetchSuccess)
    assert auth_files.calls.last.request.headers["Authorization"] == "Bearer management-key"
    assert api_call.calls.last.request.headers["Authorization"] == "Bearer management-key"
    request_body = json.loads(api_call.calls.last.request.read())
    assert request_body == {
        "auth_index": "codex-auth",
        "method": "GET",
        "url": USAGE_URL,
        "header": {"Authorization": "Bearer $TOKEN$", "User-Agent": "codex_cli_rs/0.125.0 (Linux; x86_64)"},
    }


async def test_management_api_surfaces_known_banked_reset_expiries() -> None:
    usage = {**_USAGE_BODY, "rate_limit_reset_credits": {"available_count": 1}}
    details = {
        "credits": [
            {
                "id": "expiring",
                "reset_type": "codexRateLimits",
                "status": "available",
                "granted_at": "2026-09-01T09:00:00Z",
                "expires_at": "2026-09-20T09:00:00Z",
            }
        ]
    }
    with respx.mock(assert_all_called=False) as mock:
        mock.get("http://cliproxy.test/v0/management" + MANAGEMENT_AUTH_FILES_PATH).mock(
            return_value=httpx.Response(
                200, json={"files": [{"provider": "codex", "auth_index": "codex-auth", "disabled": False}]}
            )
        )

        def api_call(request: httpx.Request) -> httpx.Response:
            url = json.loads(request.read())["url"]
            body = usage if url == USAGE_URL else details
            return httpx.Response(200, json={"status_code": 200, "header": {}, "body": json.dumps(body)})

        mock.post("http://cliproxy.test/v0/management" + MANAGEMENT_API_CALL_PATH).mock(side_effect=api_call)
        output = await _management_provider().fetch()

    assert isinstance(output.result, FetchSuccess)
    assert output.result.available_reset_credits == 1
    assert output.result.available_reset_credit_expiries == [datetime(2026, 9, 20, 9, 0, tzinfo=UTC)]


@pytest.mark.parametrize(
    ("auth_files", "message", "matches", "hidden_indexes"),
    [
        pytest.param(
            [{"provider": "codex", "auth_index": "codex-a"}, {"provider": "codex", "auth_index": "codex-b"}],
            "multiple available Codex auth files",
            "2 eligible matches",
            ["codex-a", "codex-b"],
            id="ambiguous",
        ),
        pytest.param(
            [
                {"provider": "codex", "auth_index": "disabled-auth", "disabled": True},
                {"provider": "codex", "auth_index": "unavailable-auth", "unavailable": True},
                {"provider": "claude", "auth_index": "other-provider-auth"},
            ],
            "no available Codex auth file",
            "0 eligible matches",
            ["disabled-auth", "unavailable-auth"],
            id="none_eligible",
        ),
    ],
)
async def test_management_api_makes_no_provider_call_without_exactly_one_codex_auth_file(
    auth_files: list[dict[str, object]], message: str, matches: str, hidden_indexes: list[str]
) -> None:
    with respx.mock(assert_all_called=False) as mock:
        mock.get("http://cliproxy.test/v0/management" + MANAGEMENT_AUTH_FILES_PATH).mock(
            return_value=httpx.Response(200, json={"files": auth_files})
        )
        api_call = mock.post("http://cliproxy.test/v0/management" + MANAGEMENT_API_CALL_PATH).mock(
            side_effect=AssertionError("must not call the provider without exactly one eligible auth file")
        )

        output = await _management_provider().fetch()

    assert isinstance(output.result, FetchError)
    assert message in output.result.error
    assert matches in output.result.error
    for index in hidden_indexes:
        assert index not in output.result.error
    assert api_call.call_count == 0


@pytest.mark.parametrize(
    "auth_files_response",
    [httpx.Response(200, json={"files": {"provider": "codex"}}), httpx.Response(200, content=b"not-json")],
)
async def test_management_api_rejects_malformed_codex_auth_file_responses(auth_files_response: httpx.Response) -> None:
    with respx.mock(assert_all_called=False) as mock:
        mock.get("http://cliproxy.test/v0/management" + MANAGEMENT_AUTH_FILES_PATH).mock(
            return_value=auth_files_response
        )
        api_call = mock.post("http://cliproxy.test/v0/management" + MANAGEMENT_API_CALL_PATH).mock(
            side_effect=AssertionError("must reject an invalid auth-files response")
        )

        output = await _management_provider().fetch()

    assert isinstance(output.result, FetchError)
    assert "invalid CLIProxyAPI /auth-files response" in output.result.error
    assert api_call.call_count == 0


async def test_history_reads_daily_token_buckets_and_reset_credits(auth_path: Path) -> None:
    with respx.mock(assert_all_called=False) as mock:
        _mock_daily_usage(mock)
        mock.get(PROFILE_URL).mock(return_value=httpx.Response(200, json=_fixture("codex_profile.json")))
        mock.get(RESET_CREDITS_URL).mock(return_value=httpx.Response(200, json=_fixture("codex_reset_credits.json")))
        observations = await _provider(auth_path).fetch_history()

    activity, credits, breakdown, attribution = observations
    assert isinstance(activity.payload, TokenActivityObservation)
    assert activity.payload.days[0] == TokenActivityDay(start_date=date(2026, 8, 25), tokens=12345678)
    assert [day.tokens for day in activity.payload.days] == [12345678, 0, 9876543]
    assert isinstance(credits.payload, ResetCreditsObservation)
    assert [(credit.credit_id, credit.status) for credit in credits.payload.credits] == [
        ("credit_a", "consumed"),
        ("credit_b", "available"),
    ]
    assert credits.payload.credits[0].expires_at == datetime(2026, 9, 20, 9, 0, tzinfo=UTC)
    assert credits.payload.credits[1].expires_at is None
    assert isinstance(breakdown.payload, UsageBreakdownObservation)
    assert breakdown.payload.balance_unit == "credits"
    total, client, model = breakdown.payload.rows
    assert (total.uncached_text_input_tokens, total.cached_text_input_tokens, total.text_output_tokens) == (
        100,
        800,
        30,
    )
    assert (client.dimension, client.name, client.cached_text_input_tokens) == ("client", "cli", 800)
    assert (model.dimension, model.name, model.credits, model.text_output_tokens) == ("model", "test-model", 1.25, None)
    assert isinstance(attribution.payload, UsageAttributionObservation)
    model_share, surface_share, detailed_share = attribution.payload.rows
    assert (model_share.name, model_share.unit, model_share.value, model_share.credits) == (
        "test-model",
        "percent",
        17.5,
        None,
    )
    assert (surface_share.dimension, surface_share.name, surface_share.value) == ("surface", "cli", 20.5)
    assert (detailed_share.thread_source, detailed_share.turn_trigger, detailed_share.value) == ("local", "user", 12.5)


async def test_history_skips_an_endpoint_the_account_cannot_see(auth_path: Path) -> None:
    with respx.mock(assert_all_called=False) as mock:
        _mock_daily_usage(mock, status=404)
        mock.get(PROFILE_URL).mock(return_value=httpx.Response(200, json=_fixture("codex_profile.json")))
        mock.get(RESET_CREDITS_URL).mock(return_value=httpx.Response(404, text="not found"))
        observations = await _provider(auth_path).fetch_history()

    assert [observation.payload.kind for observation in observations] == [HistoryKind.TOKEN_ACTIVITY]


async def test_history_propagates_an_upstream_failure(auth_path: Path) -> None:
    with respx.mock(assert_all_called=False) as mock:
        mock.get(PROFILE_URL).mock(return_value=httpx.Response(500, text="boom"))
        with pytest.raises(httpx.HTTPStatusError):
            await _provider(auth_path).fetch_history()


async def test_history_captures_each_endpoint_under_its_own_key(auth_path: Path) -> None:
    """Two endpoints in one cycle must not overwrite each other's raw body."""

    capture_keys: list[str] = []

    def factory(capture_key: str, response_urls: set[str], timeout: float) -> httpx.AsyncClient:
        capture_keys.append(capture_key)
        return httpx.AsyncClient(timeout=timeout)

    with respx.mock(assert_all_called=False) as mock:
        _mock_daily_usage(mock)
        mock.get(PROFILE_URL).mock(return_value=httpx.Response(200, json=_fixture("codex_profile.json")))
        mock.get(RESET_CREDITS_URL).mock(return_value=httpx.Response(200, json=_fixture("codex_reset_credits.json")))
        await CodexProvider(CodexSettings(auth_path=auth_path), cast(ProviderClientFactory, factory)).fetch_history()

    assert capture_keys == [
        "codex_token_activity",
        "codex_reset_credits",
        "codex_usage_breakdown",
        "codex_usage_attribution",
    ]


async def test_management_history_selects_codex_auth_per_endpoint() -> None:
    with respx.mock(assert_all_called=False) as mock:
        mock.get("http://cliproxy.test/v0/management" + MANAGEMENT_AUTH_FILES_PATH).mock(
            return_value=httpx.Response(
                200, json={"files": [{"provider": "codex", "auth_index": "codex-auth", "disabled": False}]}
            )
        )
        bodies = {
            PROFILE_URL: json.dumps(_fixture("codex_profile.json")),
            RESET_CREDITS_URL: json.dumps(_fixture("codex_reset_credits.json")),
        }

        def api_call(request: httpx.Request) -> httpx.Response:
            requested = json.loads(request.read())["url"]
            return httpx.Response(
                200,
                json={
                    "status_code": 200,
                    "header": {"Content-Type": ["application/json"]},
                    "body": json.dumps(_DAILY_USAGE_BODY)
                    if requested.startswith(DAILY_WORKSPACE_USAGE_URL)
                    else json.dumps(_ATTRIBUTION_BODY)
                    if requested.startswith(DAILY_USAGE_ATTRIBUTION_URL)
                    else bodies[requested],
                },
            )

        mock.post("http://cliproxy.test/v0/management" + MANAGEMENT_API_CALL_PATH).mock(side_effect=api_call)
        observations = await _management_provider().fetch_history()

    assert [observation.payload.kind for observation in observations] == [
        HistoryKind.TOKEN_ACTIVITY,
        HistoryKind.RESET_CREDITS,
        HistoryKind.USAGE_BREAKDOWN,
        HistoryKind.USAGE_ATTRIBUTION,
    ]


async def test_failed_supplemental_usage_keeps_existing_history(auth_path: Path) -> None:
    provider = _provider(auth_path)
    with respx.mock(assert_all_called=False) as mock:
        mock.get(PROFILE_URL).mock(return_value=httpx.Response(200, json=_fixture("codex_profile.json")))
        mock.get(RESET_CREDITS_URL).mock(return_value=httpx.Response(200, json=_fixture("codex_reset_credits.json")))
        _mock_daily_usage(mock, status=500)
        observations = await provider.fetch_history()

    assert [item.payload.kind for item in observations] == [HistoryKind.TOKEN_ACTIVITY, HistoryKind.RESET_CREDITS]
    assert provider.history_errors == [
        "codex daily workspace usage: HTTPStatusError",
        "codex daily usage attribution: HTTPStatusError",
    ]
