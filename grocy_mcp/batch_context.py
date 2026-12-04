"""Retry policy and request helpers shared by the Grocy batch tool groups.

Retried GETs check HTTP status inside each attempt. A mutation can retry only
when the request was never sent. Retrying an ambiguous response can apply the
same purchase twice (the 2026-04-17 stock-inflation incident). Follow-up reads
for purchase receipts run outside the mutation retry loop."""

from __future__ import annotations

import asyncio
import json
import logging
import traceback
from collections.abc import Awaitable, Callable
from dataclasses import dataclass, field
from typing import Any, Literal

import httpx2
from tenacity import AsyncRetrying, retry_if_exception, stop_after_attempt, wait_exponential

from grocy_mcp.client import GrocyClient, resolve_entity_id
from grocy_mcp.grocy_types import EntityType
from grocy_mcp.mcp_types import CreateOk, ServerSettings
from grocy_mcp.request_scoped_openapi import HTTPClientProvider

logger = logging.getLogger(__name__)


class MutationMayHaveAppliedError(Exception):
    """A mutating request ended without an unambiguous success response.

    Grocy may or may not have applied the mutation, so it must never be
    auto-retried — a blind re-send can double-apply it. Surfaced to the caller
    with instructions to verify state before retrying manually.
    """

    def __init__(self, operation: str, reason: str, details: str | None = None) -> None:
        message = (
            f"{operation} {reason}; the mutation may or may not have been applied. "
            "Do NOT retry blindly — that risks double-applying it. Verify current state before retrying manually."
        )
        if details:
            message += f"\n{details}"
        super().__init__(message)


def format_exc(e: Exception) -> str:
    """Format exceptions for tool error payloads.

    For ``HTTPStatusError``, return a compact, user-facing message with:
    HTTP status, method, URL, and Grocy response body (when present).
    For ``MutationMayHaveAppliedError``, return its explanatory message.
    For all other exception types, keep the full traceback.
    """
    if isinstance(e, MutationMayHaveAppliedError):
        return str(e)
    if isinstance(e, httpx2.HTTPStatusError):
        status = e.response.status_code
        reason = e.response.reason_phrase
        method = e.request.method
        url = str(e.request.url)
        summary = f"HTTP {status} {reason} for {method} {url}"
        body = e.response.text.strip()
        if body:
            return f"{summary}\nGrocy response body: {body[:1500]}"
        return summary
    return "".join(traceback.format_exception(e))


def is_retryable(exc: BaseException) -> bool:
    """Whether an exception is transient and worth retrying (reads/GETs)."""
    if isinstance(exc, httpx2.TimeoutException):
        return True
    return isinstance(exc, httpx2.HTTPStatusError) and exc.response.status_code in {429, 500, 502, 503, 504}


def is_retryable_mutation(exc: BaseException) -> bool:
    """Whether the request is known not to have reached Grocy, so it can be retried."""
    return isinstance(exc, (httpx2.ConnectError, httpx2.ConnectTimeout, httpx2.PoolTimeout))


@dataclass
class BatchContext:
    """Settings, request concurrency limit and retry policy shared by the batch tool groups."""

    settings: ServerSettings
    client_provider: HTTPClientProvider[GrocyClient]
    sem: asyncio.Semaphore = field(init=False)

    def __post_init__(self) -> None:
        self.sem = asyncio.Semaphore(self.settings.max_concurrent_requests)

    def check_batch_size(self, items: list[Any] | set[Any], label: str) -> None:
        if len(items) > self.settings.max_batch_size:
            raise ValueError(f"batch too large: {len(items)} {label} exceeds maximum of {self.settings.max_batch_size}")

    async def _retry[T](self, fn: Callable[[], Awaitable[T]], *, mutation: bool = False, describe: str = "") -> T:
        retry_predicate = is_retryable_mutation if mutation else is_retryable
        async with self.sem:
            try:
                async for attempt in AsyncRetrying(
                    retry=retry_if_exception(retry_predicate),
                    stop=stop_after_attempt(1 + self.settings.max_retries),
                    wait=wait_exponential(multiplier=self.settings.retry_base_delay, exp_base=2),
                    reraise=True,
                ):
                    with attempt:
                        return await fn()
            except httpx2.HTTPStatusError as e:
                if mutation and e.response.status_code >= 500:
                    raise MutationMayHaveAppliedError(describe, "received an HTTP server error", format_exc(e)) from e
                raise
            except httpx2.TransportError as e:
                # Read, write, and protocol errors can happen after a write was applied.
                if mutation and not is_retryable_mutation(e) and not isinstance(e, httpx2.UnsupportedProtocol):
                    raise MutationMayHaveAppliedError(describe, f"ended with {type(e).__name__}", str(e)) from e
                raise
            except json.JSONDecodeError as e:
                if mutation:
                    body = e.doc.strip()
                    body_context = f"\nGrocy response body: {body[:1500]}" if body else ""
                    raise MutationMayHaveAppliedError(
                        describe,
                        "received a successful response with invalid JSON",
                        body_context.removeprefix("\n") or None,
                    ) from e
                raise
        raise AssertionError("unreachable")

    async def get_with_retry(
        self, client: GrocyClient, path: str, *, params: dict[str, str | list[str]] | None = None
    ) -> httpx2.Response:
        async def get() -> httpx2.Response:
            response = await client.get(path, params=params)
            return response.raise_for_status()

        return await self._retry(get)

    async def retry_mutation[T](self, fn: Callable[[], Awaitable[T]], *, describe: str) -> T:
        return await self._retry(fn, mutation=True, describe=describe)

    async def write_no_content(
        self,
        client: GrocyClient,
        method: Literal["POST", "PUT", "DELETE"],
        path: str,
        *,
        body: dict[str, Any] | None = None,
        describe: str | None = None,
    ) -> None:
        async def send() -> None:
            response = await client.request(method, path, json=body)
            response.raise_for_status()

        await self.retry_mutation(send, describe=describe or f"{method} {path}")

    async def ordered_batch[T, R](
        self, items: list[T], label: str, worker: Callable[[T], Awaitable[R]], error: Callable[[T, Exception], R]
    ) -> list[R]:
        self.check_batch_size(items, label)

        async def _one(item: T) -> R:
            try:
                return await worker(item)
            except Exception as exc:
                return error(item, exc)

        return await asyncio.gather(*(_one(item) for item in items))

    async def resolve_id(self, client: GrocyClient, entity_type: EntityType, ref: int | str) -> int:
        return resolve_entity_id(entity_type, ref, await client.entities_by_id(entity_type))

    async def best_effort[T](self, label: str, fn: Callable[[], Awaitable[T]]) -> T | None:
        try:
            async with self.sem:
                return await fn()
        except Exception:
            logger.warning("best-effort follow-up failed: %s", label, exc_info=True)
            return None

    async def create_object(
        self, client: httpx2.AsyncClient, path: str, body: dict[str, Any], *, describe: str
    ) -> CreateOk:
        async def _do() -> CreateOk:
            r = await client.post(path, json=body)
            r.raise_for_status()
            raw_id = r.json().get("created_object_id")
            return CreateOk(created_object_id=int(raw_id) if raw_id is not None else None)

        return await self.retry_mutation(_do, describe=describe)

    async def linked_row(self, client: GrocyClient, kind: EntityType, raw_id: object) -> dict[str, Any]:
        if not isinstance(raw_id, (int, str)) or isinstance(raw_id, bool):
            return {}
        try:
            object_id = int(raw_id)
            if object_id > 0:
                async with self.sem:
                    response = await client.get(f"/objects/{kind}/{object_id}")
                    response.raise_for_status()
                row = response.json()
                if isinstance(row, dict) and str(row.get("id")) == str(object_id):
                    return row
        except httpx2.HTTPError, ValueError:
            pass  # Linked names are optional. Keep the shopping row.
        return {}
