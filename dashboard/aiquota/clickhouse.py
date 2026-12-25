"""ClickHouse persistence for historical aiquota observations."""

import asyncio
import base64
import hashlib
import json
import uuid
from datetime import UTC

import httpx
import sqlparse
from python.runfiles import Runfiles

from dashboard.aiquota.models import (
    FetchError,
    FetchSuccess,
    HistoryObservation,
    HistorySnapshot,
    ProviderQuota,
    QuotaSnapshot,
    RawUpstreamResponse,
    ResetCreditsObservation,
    TokenActivityObservation,
    UsageAttributionObservation,
    UsageBreakdownObservation,
    account_capture_key,
    history_capture_key,
)

_DATASET = "aiquota"
_SCHEMA = "ducktape/dashboard/aiquota/schema.sql"
# `ON CLUSTER` DDL returns once every replica has applied it.
_SCHEMA_TIMEOUT = 60.0


class ClickHouseSnapshotSink:
    """Append raw provider responses and normalized quota windows via HTTP."""

    def __init__(
        self,
        *,
        url: str,
        username: str,
        password: str,
        database: str = "aiquota",
        raw_table: str = "raw_http_observations",
        timeout: float = 10.0,
        transport: httpx.AsyncBaseTransport | None = None,
        prepare_schema: bool = True,
    ) -> None:
        self._url = url.rstrip("/")
        self._username = username
        self._password = password
        self._database = database
        self._raw_table = raw_table
        self._timeout = timeout
        self._transport = transport
        self._schema_ready = not prepare_schema
        self._schema_lock = asyncio.Lock()

    async def apply_schema(self) -> None:
        """Run the packaged `schema.sql`, which is idempotent, so every start can.

        One request per statement: the HTTP interface refuses a body holding several.
        """
        statements = schema_statements((Runfiles.CreateOrRaise().root() / _SCHEMA).read_text())
        async with httpx.AsyncClient(
            auth=(self._username, self._password), timeout=_SCHEMA_TIMEOUT, transport=self._transport
        ) as client:
            for statement in statements:
                response = await client.post(self._url, content=statement.encode())
                if response.is_error:
                    # ClickHouse explains a refusal only in the body.
                    raise httpx.HTTPStatusError(
                        f"{response.status_code=} {response.text=} {statement=}",
                        request=response.request,
                        response=response,
                    )

    async def _ensure_schema(self) -> None:
        if self._schema_ready:
            return
        async with self._schema_lock:
            if not self._schema_ready:
                await self.apply_schema()
                self._schema_ready = True

    async def write(self, snapshot: QuotaSnapshot) -> int:
        await self._ensure_schema()
        raw_rows = [_raw_row(snapshot, provider) for provider in snapshot.quotas.providers]
        window_count = sum(_window_count(provider) for provider in snapshot.quotas.providers)
        async with httpx.AsyncClient(
            auth=(self._username, self._password), timeout=self._timeout, transport=self._transport
        ) as client:
            await self._insert(client, self._raw_table, raw_rows)
        return len(raw_rows) + window_count

    async def write_history(self, snapshot: HistorySnapshot) -> int:
        """Append history observations to the same raw table the quota poll writes.

        History rows carry no quota windows; the typed projections read the
        `token_activity` / `reset_credits` columns instead.
        """

        rows = [_history_row(snapshot, observation) for observation in snapshot.observations]
        if not rows:
            return 0
        await self._ensure_schema()
        async with httpx.AsyncClient(
            auth=(self._username, self._password), timeout=self._timeout, transport=self._transport
        ) as client:
            await self._insert(client, self._raw_table, rows)
        return len(rows)

    async def _insert(self, client: httpx.AsyncClient, table: str, rows: list[dict[str, object]]) -> None:
        body = "".join(f"{json.dumps(row, separators=(',', ':'))}\n" for row in rows)
        deduplication_token = hashlib.sha256(f"{self._database}.{table}:".encode() + body.encode()).hexdigest()
        response = await client.post(
            self._url,
            params={
                "query": f"INSERT INTO {self._database}.{table} FORMAT JSONEachRow",
                # Periodic collectors produce tiny batches. Let ClickHouse coalesce
                # them rather than creating one MergeTree part per HTTP request.
                "async_insert": "1",
                "wait_for_async_insert": "1",
                "async_insert_busy_timeout_ms": "5000",
                "async_insert_deduplicate": "1",
                "insert_deduplication_token": deduplication_token,
                "date_time_input_format": "best_effort",
            },
            content=body.encode(),
            headers={"Content-Type": "application/x-ndjson"},
        )
        response.raise_for_status()


def schema_statements(sql: str) -> list[str]:
    """`sql` as its statements, without comments or the `;` that ends each."""
    statements = (
        sqlparse.format(statement, strip_comments=True).strip()
        for statement in sqlparse.split(sql, strip_semicolon=True)
    )
    return [statement for statement in statements if statement]


def _raw_row(snapshot: QuotaSnapshot, provider: ProviderQuota) -> dict[str, object]:
    provider_name = provider.provider
    raw = snapshot.raw_responses.get(account_capture_key(provider_name, provider.account_id))
    raw_bytes, raw_sha256, body_size, truncated = _raw_bytes(raw)
    normalized = provider.model_dump_json()
    quota_windows = _window_values(provider)
    error = provider.last_output.result.error if isinstance(provider.last_output.result, FetchError) else ""
    event_key = f"{provider_name}:{provider.account_id}:{provider.last_output.fetched_at.isoformat()}:{raw_sha256}"
    return {
        "event_id": str(uuid.uuid5(uuid.NAMESPACE_URL, f"aiquota:{event_key}")),
        "schema_version": 1,
        "dataset": _DATASET,
        "source": provider_name,
        "account_id": provider.account_id or "",
        "observed_at": provider.last_output.fetched_at.isoformat(),
        # Keep retries byte-for-byte stable so ReplicatedMergeTree insert
        # deduplication can discard a replay after an uncertain insert.
        "ingested_at": snapshot.quotas.fetched_at.astimezone(UTC).isoformat(),
        "status_code": raw.status_code if raw else 0,
        "content_type": (raw.content_type or "") if raw else "",
        "raw_body_base64": base64.b64encode(raw_bytes).decode(),
        "raw_body_sha256": raw_sha256,
        "raw_body_size_bytes": body_size,
        "raw_body_truncated": truncated,
        "quota_windows": quota_windows,
        "normalized_body": normalized,
        "error": error,
    }


def _history_row(snapshot: HistorySnapshot, observation: HistoryObservation) -> dict[str, object]:
    payload = observation.payload
    raw = snapshot.raw_responses.get(history_capture_key(observation.provider, payload.kind, observation.account_id))
    raw_bytes, raw_sha256, body_size, truncated = _raw_bytes(raw)
    match payload:
        case TokenActivityObservation():
            token_activity = [{"start_date": day.start_date.isoformat(), "tokens": day.tokens} for day in payload.days]
            reset_credits: list[dict[str, object]] = []
            usage_breakdown: list[dict[str, object]] = []
        case ResetCreditsObservation():
            token_activity = []
            usage_breakdown = []
            reset_credits = [
                {
                    "credit_id": credit.credit_id,
                    "reset_type": credit.reset_type,
                    "status": credit.status,
                    "granted_at": credit.granted_at.isoformat(),
                    "expires_at": credit.expires_at.isoformat() if credit.expires_at else None,
                }
                for credit in payload.credits
            ]
        case UsageBreakdownObservation():
            token_activity = []
            reset_credits = []
            usage_breakdown = [
                {**row.model_dump(mode="json"), "balance_unit": payload.balance_unit, "report": payload.kind}
                for row in payload.rows
            ]
        case UsageAttributionObservation():
            token_activity = []
            reset_credits = []
            usage_breakdown = [
                {**row.model_dump(mode="json"), "balance_unit": None, "report": payload.kind} for row in payload.rows
            ]
    event_key = f"{observation.provider}:{observation.account_id}:{payload.kind}:{observation.observed_at.isoformat()}:{raw_sha256}"
    return {
        "event_id": str(uuid.uuid5(uuid.NAMESPACE_URL, f"aiquota:{event_key}")),
        "schema_version": 1,
        "dataset": _DATASET,
        "source": observation.provider,
        "account_id": observation.account_id or "",
        "observed_at": observation.observed_at.isoformat(),
        "ingested_at": snapshot.fetched_at.astimezone(UTC).isoformat(),
        "status_code": raw.status_code if raw else 0,
        "content_type": (raw.content_type or "") if raw else "",
        "raw_body_base64": base64.b64encode(raw_bytes).decode(),
        "raw_body_sha256": raw_sha256,
        "raw_body_size_bytes": body_size,
        "raw_body_truncated": truncated,
        "quota_windows": [],
        "token_activity": token_activity,
        "reset_credits": reset_credits,
        "usage_breakdown": usage_breakdown,
        "normalized_body": observation.model_dump_json(),
        "error": "",
    }


def _window_values(provider: ProviderQuota) -> list[dict[str, object]]:
    result = provider.last_output.result
    if not isinstance(result, FetchSuccess):
        return []
    extra = result.extra_spend
    return [
        {
            "window_name": window.name or "",
            "used_percent": window.used_percent,
            "remaining_percent": max(0.0, 100.0 - window.used_percent),
            "reset_at": window.reset_at.isoformat() if window.reset_at else None,
            "reset_seconds": window.reset_seconds,
            "window_seconds": window.window_seconds,
            "extra_spend_enabled": extra.is_enabled if extra else None,
            "extra_spend_limit_usd": extra.monthly_limit_usd if extra else None,
            "extra_spend_used_usd": extra.used_usd if extra else None,
            "extra_spend_utilization": extra.utilization if extra else None,
        }
        for window in result.windows
    ]


def _window_count(provider: ProviderQuota) -> int:
    result = provider.last_output.result
    return len(result.windows) if isinstance(result, FetchSuccess) else 0


def _raw_bytes(raw: RawUpstreamResponse | None) -> tuple[bytes, str, int, bool]:
    if raw is None:
        content = b""
        return content, hashlib.sha256(content).hexdigest(), 0, False
    if raw.body_base64 is not None:
        content = base64.b64decode(raw.body_base64)
        return (
            content,
            raw.body_sha256 or hashlib.sha256(content).hexdigest(),
            raw.body_size_bytes if raw.body_size_bytes is not None else len(content),
            raw.truncated,
        )
    content = raw.body.encode() if isinstance(raw.body, str) else json.dumps(raw.body, separators=(",", ":")).encode()
    return content, hashlib.sha256(content).hexdigest(), len(content), raw.truncated
