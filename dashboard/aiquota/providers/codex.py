"""Codex (OpenAI/ChatGPT) usage provider.

Fetches rate-limit window utilization from the Codex wham usage API (each window's
length is the response's `limit_window_seconds`), plus the two history endpoints
backing the Codex CLI's own `/usage` view.
Auth via ~/.codex/auth.json (file-based; Secret Service not available from CLI).
"""

import base64
import json
import logging
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from datetime import UTC, date, datetime, timedelta
from pathlib import Path
from typing import Any, Literal
from urllib.parse import urlencode

import httpx
from atomicwrites import atomic_write
from pydantic import BaseModel, ConfigDict

from dashboard.aiquota.config import CodexSettings
from dashboard.aiquota.models import (
    FetchError,
    FetchSuccess,
    HistoryKind,
    HistoryObservation,
    PaidCredits,
    ProviderFetch,
    QuotaWindow,
    ResetCredit,
    ResetCreditsObservation,
    TokenActivityDay,
    TokenActivityObservation,
    UsageAttributionObservation,
    UsageBreakdownObservation,
    UsageBreakdownRow,
    history_capture_key,
)
from dashboard.aiquota.providers.base import Provider
from dashboard.aiquota.providers.cli_proxy_api import CLIProxyAPIManagementClient
from dashboard.aiquota.providers.client import ProviderClientFactory

logger = logging.getLogger(__name__)

USAGE_URL = "https://chatgpt.com/backend-api/wham/usage"
# Backs `/usage` in the Codex TUI: 12 months of daily account-wide token totals.
PROFILE_URL = "https://chatgpt.com/backend-api/wham/profiles/me"
RESET_CREDITS_URL = "https://chatgpt.com/backend-api/wham/rate-limit-reset-credits"
DAILY_WORKSPACE_USAGE_URL = "https://chatgpt.com/backend-api/wham/analytics/daily-workspace-usage-counts"
DAILY_USAGE_ATTRIBUTION_URL = "https://chatgpt.com/backend-api/wham/usage/daily-token-usage-breakdown"
TOKEN_URL = "https://auth.openai.com/oauth/token"
OAUTH_CLIENT_ID = "app_EMoamEEZ73f0CkXaXp7hrann"
API_TIMEOUT_SECS = 5.0
TOKEN_REFRESH_INTERVAL = timedelta(days=8)
TOKEN_EXPIRY_SKEW_SECS = 30


class _AuthTokens(BaseModel):
    model_config = ConfigDict(extra="ignore")

    access_token: str | None = None
    refresh_token: str | None = None
    account_id: str | None = None


@dataclass
class _AuthState:
    path: Path
    raw: dict[str, Any]
    tokens: _AuthTokens


class _WindowData(BaseModel):
    model_config = ConfigDict(extra="ignore")

    used_percent: float
    limit_window_seconds: float
    reset_after_seconds: float = 0.0


class _RateLimit(BaseModel):
    model_config = ConfigDict(extra="ignore")

    primary_window: _WindowData | None = None
    secondary_window: _WindowData | None = None


class _AdditionalRateLimit(BaseModel):
    model_config = ConfigDict(extra="ignore")

    limit_name: str
    rate_limit: _RateLimit


class _ResetCreditsSummary(BaseModel):
    """Live earned-reset count embedded in Codex's usage response.

    The detail rows can be absent or capped, so `available_count` is the only
    count safe to show in a quota display.
    """

    model_config = ConfigDict(extra="ignore")

    available_count: int


class _Credits(BaseModel):
    model_config = ConfigDict(extra="ignore")

    has_credits: bool = False
    unlimited: bool = False
    balance: str | None = None


class _UsageResponse(BaseModel):
    model_config = ConfigDict(extra="ignore")

    rate_limit: _RateLimit | None = None
    additional_rate_limits: list[_AdditionalRateLimit] | None = None
    rate_limit_reset_credits: _ResetCreditsSummary | None = None
    credits: _Credits | None = None


class _DailyUsageBucket(BaseModel):
    model_config = ConfigDict(extra="ignore")

    start_date: date
    tokens: int


class _ProfileStats(BaseModel):
    model_config = ConfigDict(extra="ignore")

    daily_usage_buckets: list[_DailyUsageBucket] = []


class _ProfileResponse(BaseModel):
    model_config = ConfigDict(extra="ignore")

    stats: _ProfileStats


class _UsageCounts(BaseModel):
    model_config = ConfigDict(extra="ignore")

    uncached_text_input_tokens: int | None = None
    cached_text_input_tokens: int | None = None
    text_output_tokens: int | None = None
    text_total_tokens: int | None = None
    credits: float | None = None
    threads: int | None = None
    turns: int | None = None
    users: int | None = None


class _ClientUsage(_UsageCounts):
    client_id: str


class _ModelUsage(_UsageCounts):
    model: str


class _DailyWorkspaceUsage(BaseModel):
    date: date
    totals: _UsageCounts | None = None
    clients: list[_ClientUsage] = []
    models: list[_ModelUsage] = []


class _WorkspaceUsageResponse(BaseModel):
    group_by: Literal["day"]
    balance_unit: str | None = None
    data: list[_DailyWorkspaceUsage]

    def to_observation(self) -> UsageBreakdownObservation:
        rows: list[UsageBreakdownRow] = []
        for day in self.data:
            if day.totals is not None:
                rows.append(UsageBreakdownRow(date=day.date, dimension="total", **day.totals.model_dump()))
            rows.extend(
                UsageBreakdownRow(
                    date=day.date, dimension="client", name=client.client_id, **client.model_dump(exclude={"client_id"})
                )
                for client in day.clients
            )
            rows.extend(
                UsageBreakdownRow(
                    date=day.date, dimension="model", name=model.model, **model.model_dump(exclude={"model"})
                )
                for model in day.models
            )
        return UsageBreakdownObservation(balance_unit=self.balance_unit, rows=rows)


class _AttributionModel(BaseModel):
    model: str
    speed: str | None = None
    credits: float | None = None


class _AttributionEntry(BaseModel):
    model: str
    surface: str | None = None
    thread_source: str | None = None
    turn_trigger: str | None = None
    value: float | None = None


class _AttributionDay(BaseModel):
    date: date
    models: list[_AttributionModel] = []
    attribution: list[_AttributionEntry] = []
    product_surface_usage_values: dict[str, float] = {}


class _UsageAttributionResponse(BaseModel):
    group_by: Literal["day"]
    units: str
    data: list[_AttributionDay]

    def to_observation(self) -> UsageAttributionObservation:
        rows: list[UsageBreakdownRow] = []
        for day in self.data:
            rows.extend(
                UsageBreakdownRow(
                    date=day.date,
                    dimension="model",
                    name=model.model,
                    speed=model.speed,
                    unit=self.units,
                    value=model.credits,
                )
                for model in day.models
            )
            rows.extend(
                UsageBreakdownRow(date=day.date, dimension="surface", name=surface, unit=self.units, value=value)
                for surface, value in day.product_surface_usage_values.items()
            )
            rows.extend(
                UsageBreakdownRow(
                    date=day.date,
                    dimension="attribution",
                    name=entry.model,
                    unit=self.units,
                    value=entry.value,
                    surface=entry.surface,
                    thread_source=entry.thread_source,
                    turn_trigger=entry.turn_trigger,
                )
                for entry in day.attribution
            )
        return UsageAttributionObservation(rows=rows)


class _ResetCreditEntry(BaseModel):
    # `reset_type` and `status` stay plain strings: the vocabularies are the
    # provider's, undocumented, and extended without notice, so a closed enum
    # here would reject a whole response over one new value.
    model_config = ConfigDict(extra="ignore")

    id: str
    reset_type: str
    status: str
    granted_at: datetime
    expires_at: datetime | None = None


class _ResetCreditsResponse(BaseModel):
    model_config = ConfigDict(extra="ignore")

    credits: list[_ResetCreditEntry] = []


class _TokenRefreshResponse(BaseModel):
    model_config = ConfigDict(extra="ignore", hide_input_in_errors=True)

    id_token: str | None = None
    access_token: str | None = None
    refresh_token: str | None = None


def _read_auth(path: Path) -> _AuthState | None:
    try:
        raw = json.loads(path.read_text())
    except OSError, ValueError, TypeError:
        return None
    if not isinstance(raw, dict):
        return None
    tokens_raw = raw.get("tokens")
    if not isinstance(tokens_raw, dict):
        return None
    try:
        tokens = _AuthTokens.model_validate(tokens_raw)
    except ValueError:
        return None
    if not tokens.access_token:
        return None
    return _AuthState(path=path, raw=raw, tokens=tokens)


def _save_auth(auth: _AuthState) -> None:
    auth.path.parent.mkdir(parents=True, exist_ok=True)
    data = json.dumps(auth.raw, indent=2)
    with atomic_write(auth.path, overwrite=True, mode="w", encoding="utf-8") as f:
        f.write(data)


def _auth_changed(before: _AuthState, after: _AuthState | None) -> bool:
    if after is None:
        return False
    return (
        after.tokens.access_token != before.tokens.access_token
        or after.tokens.refresh_token != before.tokens.refresh_token
        or after.tokens.account_id != before.tokens.account_id
    )


def _decode_jwt_payload(jwt: str) -> dict[str, Any] | None:
    parts = jwt.split(".")
    if len(parts) < 2:
        return None
    payload = parts[1]
    padding = "=" * ((4 - len(payload) % 4) % 4)
    try:
        decoded = base64.urlsafe_b64decode(payload + padding)
        value = json.loads(decoded)
    except ValueError, TypeError:
        return None
    return value if isinstance(value, dict) else None


def _access_token_expired(access_token: str) -> bool:
    payload = _decode_jwt_payload(access_token)
    exp = payload.get("exp") if payload else None
    if not isinstance(exp, int | float):
        return False
    return exp <= datetime.now(UTC).timestamp() + TOKEN_EXPIRY_SKEW_SECS


def _parse_last_refresh(value: object) -> datetime | None:
    if not isinstance(value, str) or not value:
        return None
    normalized = value
    if normalized.endswith("Z"):
        normalized = f"{normalized[:-1]}+00:00"
    if "." in normalized:
        head, tail = normalized.split(".", 1)
        offset_start = max(tail.find("+"), tail.find("-"))
        if offset_start == -1:
            fraction, offset = tail, ""
        else:
            fraction, offset = tail[:offset_start], tail[offset_start:]
        normalized = f"{head}.{fraction[:6]}{offset}"
    try:
        parsed = datetime.fromisoformat(normalized)
    except ValueError:
        return None
    if parsed.tzinfo is None:
        parsed = parsed.replace(tzinfo=UTC)
    return parsed.astimezone(UTC)


def _auth_stale(auth: _AuthState) -> bool:
    access_token = auth.tokens.access_token
    if not access_token:
        return False
    if _access_token_expired(access_token):
        return True
    last_refresh = _parse_last_refresh(auth.raw.get("last_refresh"))
    return last_refresh is not None and datetime.now(UTC) - last_refresh > TOKEN_REFRESH_INTERVAL


async def _refresh_token(auth: _AuthState, client: httpx.AsyncClient) -> _AuthState | None:
    refresh_token = auth.tokens.refresh_token
    if not refresh_token:
        return None
    resp = await client.post(
        TOKEN_URL,
        json={"client_id": OAUTH_CLIENT_ID, "grant_type": "refresh_token", "refresh_token": refresh_token},
        headers={"Content-Type": "application/json"},
    )
    resp.raise_for_status()
    data = _TokenRefreshResponse.model_validate_json(resp.content)
    if not data.access_token:
        return None

    latest = _read_auth(auth.path)
    if _auth_changed(auth, latest):
        return latest

    tokens_raw = auth.raw.setdefault("tokens", {})
    if not isinstance(tokens_raw, dict):
        return None
    tokens_raw["access_token"] = data.access_token
    if data.id_token:
        tokens_raw["id_token"] = data.id_token
    if data.refresh_token:
        tokens_raw["refresh_token"] = data.refresh_token
    auth.raw["last_refresh"] = datetime.now(UTC).isoformat().replace("+00:00", "Z")
    _save_auth(auth)
    return _read_auth(auth.path)


async def _refresh_or_reload(auth: _AuthState, client: httpx.AsyncClient) -> _AuthState | None:
    latest = _read_auth(auth.path)
    if _auth_changed(auth, latest):
        return latest
    candidate = latest or auth
    try:
        return await _refresh_token(candidate, client)
    except httpx.HTTPStatusError:
        latest_after_error = _read_auth(auth.path)
        if _auth_changed(candidate, latest_after_error):
            return latest_after_error
        raise


def _usage_headers(auth: _AuthState) -> dict[str, str]:
    headers: dict[str, str] = {
        "Authorization": f"Bearer {auth.tokens.access_token}",
        "User-Agent": "codex_cli_rs/0.125.0 (Linux; x86_64)",
    }
    if auth.tokens.account_id:
        headers["ChatGPT-Account-Id"] = auth.tokens.account_id
    return headers


async def _fetch_usage(auth: _AuthState, client: httpx.AsyncClient) -> _UsageResponse:
    resp = await client.get(USAGE_URL, headers=_usage_headers(auth))
    resp.raise_for_status()
    return _UsageResponse.model_validate_json(resp.content)


_MANAGEMENT_HEADERS = {"Authorization": "Bearer $TOKEN$", "User-Agent": "codex_cli_rs/0.125.0 (Linux; x86_64)"}


async def _fetch_usage_via_management(management: CLIProxyAPIManagementClient, provider: str) -> _UsageResponse:
    body = await management.fetch_usage(provider, USAGE_URL, _MANAGEMENT_HEADERS, capture_key=provider)
    return _UsageResponse.model_validate_json(body)


async def _fetch_reset_credits(auth: _AuthState, client: httpx.AsyncClient) -> _ResetCreditsResponse:
    response = await client.get(RESET_CREDITS_URL, headers=_usage_headers(auth))
    response.raise_for_status()
    return _ResetCreditsResponse.model_validate_json(response.text)


async def _fetch_reset_credits_via_management(
    management: CLIProxyAPIManagementClient, provider: str
) -> _ResetCreditsResponse:
    body = await management.fetch_usage(
        provider,
        RESET_CREDITS_URL,
        _MANAGEMENT_HEADERS,
        # This is supplemental display metadata; keep `/providers/codex/raw`
        # pinned to its normal usage response.
        capture_key=f"{provider}_reset_credit_details",
    )
    return _ResetCreditsResponse.model_validate_json(body)


def _available_credit_expiries(details: _ResetCreditsResponse) -> list[datetime]:
    """Known expiry instants for credits the service says are currently usable."""

    return sorted(
        {
            credit.expires_at
            for credit in details.credits
            if credit.status == "available" and credit.expires_at is not None
        }
    )


def _to_window(w: _WindowData | None, name: str | None = None, display: bool = True) -> QuotaWindow | None:
    if w is None or w.limit_window_seconds <= 0:
        return None
    reset_secs = max(0, w.reset_after_seconds)
    return QuotaWindow(
        name=name,
        display=display,
        used_percent=w.used_percent,
        reset_seconds=reset_secs,
        window_seconds=w.limit_window_seconds,
        reset_at=datetime.now(UTC) + timedelta(seconds=reset_secs),
    )


def _to_success(usage: _UsageResponse) -> FetchSuccess:
    windows: list[QuotaWindow | None] = []
    if usage.rate_limit:
        windows.extend((_to_window(usage.rate_limit.primary_window), _to_window(usage.rate_limit.secondary_window)))
    if usage.additional_rate_limits is not None:
        for additional in usage.additional_rate_limits:
            windows.extend(
                (
                    _to_window(additional.rate_limit.primary_window, additional.limit_name, display=False),
                    _to_window(additional.rate_limit.secondary_window, additional.limit_name, display=False),
                )
            )
    reset_credits = usage.rate_limit_reset_credits
    return FetchSuccess(
        windows=[window for window in windows if window],
        available_reset_credits=reset_credits.available_count if reset_credits else None,
        paid_credits=PaidCredits(balance=usage.credits.balance, unlimited=usage.credits.unlimited)
        if usage.credits and (usage.credits.has_credits or usage.credits.unlimited)
        else None,
    )


async def _with_reset_credit_expiries(
    result: FetchSuccess, fetch_details: Callable[[], Awaitable[_ResetCreditsResponse]]
) -> FetchSuccess:
    """Add detail-derived expiry information without making the count fragile."""

    if not result.available_reset_credits:
        return result
    try:
        details = await fetch_details()
        expiries = _available_credit_expiries(details)
    except httpx.HTTPStatusError as error:
        logger.warning(
            "codex reset-credit detail fetch failed (%s, HTTP %d); retaining count only",
            type(error).__name__,
            error.response.status_code,
        )
        return result.model_copy(update={"reset_credit_expiry_lookup_failed": True})
    except Exception as error:
        logger.warning("codex reset-credit detail fetch failed (%s); retaining count only", type(error).__name__)
        return result.model_copy(update={"reset_credit_expiry_lookup_failed": True})
    return result.model_copy(update={"available_reset_credit_expiries": expiries})


class CodexProvider(Provider):
    name = "codex"

    def __init__(
        self,
        settings: CodexSettings,
        client_factory: ProviderClientFactory,
        management_client: CLIProxyAPIManagementClient | None = None,
    ) -> None:
        self.settings = settings
        self.client_factory = client_factory
        self.management_client = management_client
        self.history_errors: list[str] = []

    async def fetch(self) -> ProviderFetch:
        now = datetime.now(UTC)
        management = self.management_client
        if management:
            try:
                usage = await _fetch_usage_via_management(management, self.name)
            except Exception as e:
                return ProviderFetch(fetched_at=now, result=FetchError.from_exception(e, "CLIProxyAPI integration"))
            result = await _with_reset_credit_expiries(
                _to_success(usage), lambda: _fetch_reset_credits_via_management(management, self.name)
            )
            return ProviderFetch(fetched_at=now, result=result)

        auth = _read_auth(self.settings.auth_path)
        if not auth:
            return ProviderFetch(fetched_at=now, result=FetchError(error="no codex auth found"))

        async with self.client_factory(self.name, {USAGE_URL}, API_TIMEOUT_SECS) as client:
            if _auth_stale(auth):
                try:
                    auth = await _refresh_or_reload(auth, client)
                except Exception as e:
                    return ProviderFetch(fetched_at=now, result=FetchError.from_exception(e, "codex token refresh"))
                if not auth:
                    return ProviderFetch(fetched_at=now, result=FetchError(error="codex token refresh failed"))

            try:
                usage = await _fetch_usage(auth, client)
            except httpx.HTTPStatusError as e:
                if e.response.status_code != 401:
                    return ProviderFetch(fetched_at=now, result=FetchError.from_exception(e, "codex usage fetch"))
                try:
                    refreshed = await _refresh_or_reload(auth, client)
                    if not refreshed:
                        return ProviderFetch(fetched_at=now, result=FetchError(error="codex token refresh failed"))
                    usage = await _fetch_usage(refreshed, client)
                    auth = refreshed
                except Exception as refresh_error:
                    return ProviderFetch(
                        fetched_at=now, result=FetchError.from_exception(refresh_error, "codex token refresh")
                    )
            except Exception as e:
                return ProviderFetch(fetched_at=now, result=FetchError.from_exception(e, "codex usage fetch"))

            result = await _with_reset_credit_expiries(_to_success(usage), lambda: _fetch_reset_credits(auth, client))

        return ProviderFetch(fetched_at=now, result=result)

    async def fetch_history(self) -> list[HistoryObservation]:
        """Read the endpoints describing past usage.

        Each returns the same months of history on every call, so one reading
        backfills the period before aiquota started collecting. An endpoint the
        account cannot see is skipped; anything else propagates to the caller.
        """

        now = datetime.now(UTC)
        observations: list[HistoryObservation] = []
        self.history_errors = []

        profile_body = await self._history_body(PROFILE_URL, HistoryKind.TOKEN_ACTIVITY)
        if profile_body is not None:
            stats = _ProfileResponse.model_validate_json(profile_body).stats
            observations.append(
                HistoryObservation(
                    provider=self.name,
                    observed_at=now,
                    payload=TokenActivityObservation(
                        days=[
                            TokenActivityDay(start_date=bucket.start_date, tokens=bucket.tokens)
                            for bucket in stats.daily_usage_buckets
                        ]
                    ),
                )
            )

        credits_body = await self._history_body(RESET_CREDITS_URL, HistoryKind.RESET_CREDITS)
        if credits_body is not None:
            observations.append(
                HistoryObservation(
                    provider=self.name,
                    observed_at=now,
                    payload=ResetCreditsObservation(
                        credits=[
                            ResetCredit(
                                credit_id=credit.id,
                                reset_type=credit.reset_type,
                                status=credit.status,
                                granted_at=credit.granted_at,
                                expires_at=credit.expires_at,
                            )
                            for credit in _ResetCreditsResponse.model_validate_json(credits_body).credits
                        ]
                    ),
                )
            )

        # This endpoint is supplemental. A failure must not discard the
        # independently collected profile and reset-credit observations.
        query = urlencode(
            {"start_date": str(now.date() - timedelta(days=29)), "end_date": str(now.date()), "group_by": "day"}
        )
        try:
            usage_body = await self._history_body(f"{DAILY_WORKSPACE_USAGE_URL}?{query}", HistoryKind.USAGE_BREAKDOWN)
            if usage_body is not None:
                observations.append(
                    HistoryObservation(
                        provider=self.name,
                        observed_at=now,
                        payload=_WorkspaceUsageResponse.model_validate_json(usage_body).to_observation(),
                    )
                )
        except (httpx.HTTPError, OSError, ValueError) as error:
            logger.warning("codex daily workspace usage failed: %s", type(error).__name__)
            self.history_errors.append(f"codex daily workspace usage: {type(error).__name__}")

        try:
            body = await self._history_body(f"{DAILY_USAGE_ATTRIBUTION_URL}?{query}", HistoryKind.USAGE_ATTRIBUTION)
            if body is not None:
                observations.append(
                    HistoryObservation(
                        provider=self.name,
                        observed_at=now,
                        payload=_UsageAttributionResponse.model_validate_json(body).to_observation(),
                    )
                )
        except (httpx.HTTPError, OSError, ValueError) as error:
            logger.warning("codex daily usage attribution failed: %s", type(error).__name__)
            self.history_errors.append(f"codex daily usage attribution: {type(error).__name__}")

        return observations

    async def _history_body(self, url: str, kind: HistoryKind) -> str | None:
        """Response body of one history endpoint, or None when the account lacks it."""

        capture_key = history_capture_key(self.name, kind)
        try:
            if self.management_client:
                return await self.management_client.fetch_usage(
                    self.name, url, _MANAGEMENT_HEADERS, capture_key=capture_key
                )

            auth = _read_auth(self.settings.auth_path)
            if not auth:
                raise ValueError("no codex auth found")
            async with self.client_factory(capture_key, {url}, API_TIMEOUT_SECS) as client:
                if _auth_stale(auth):
                    refreshed = await _refresh_or_reload(auth, client)
                    if not refreshed:
                        raise ValueError("codex token refresh failed")
                    auth = refreshed
                response = await client.get(url, headers=_usage_headers(auth))
                response.raise_for_status()
                return response.text
        except httpx.HTTPStatusError as e:
            if e.response.status_code not in (403, 404):
                raise
            logger.warning("codex %s endpoint unavailable for this account: HTTP %s", kind, e.response.status_code)
            return None
