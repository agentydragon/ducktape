"""The S3 operations the archiver uses: list folders and objects, read bodies, delete keys."""

from __future__ import annotations

import io
import logging
import time
from collections import deque
from collections.abc import Callable, Iterable, Iterator, Sequence
from dataclasses import dataclass
from datetime import datetime
from itertools import batched
from typing import TYPE_CHECKING, Any

# Renamed: botocore's `ConnectionError` would shadow the builtin.
from botocore.exceptions import ClientError, ConnectionError as BotocoreConnectionError, HTTPClientError
from s3transfer.exceptions import RetriesExceededError
from s3transfer.futures import TransferFuture
from s3transfer.manager import TransferConfig, TransferManager
from s3transfer.subscribers import BaseSubscriber
from tenacity import RetryCallState, Retrying, retry_if_exception, stop_after_attempt, wait_exponential

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client

logger = logging.getLogger(__name__)

# S3's DeleteObjects limit.
_DELETE_BATCH = 1000
# GETs in flight. One at a time, each waited ~80 ms on SeaweedFS while the archiver idled at
# ~5 MB/s. Raw events average ~0.4 MB, so the read-ahead stays small. Size the client's
# connection pool (`max_pool_connections`) to match.
CONCURRENCY = 16
# Above any raw event, so s3transfer reads each object with one GET rather than parallel ranged
# GETs, which would add seeks on the source HDDs.
_SINGLE_GET_THRESHOLD = 5 * 1024**3
# Rereads of one object after botocore's and s3transfer's own quick retries give up. SeaweedFS
# volume servers dropping off the master during a vacuum made GETs fail for ~15 min (2026-12-17);
# 2 s doubling to 5 min over 10 attempts waits ~13 min in all.
_READ_ATTEMPTS = 10
_READ_WAIT = wait_exponential(multiplier=1, min=2, max=300)


@dataclass(frozen=True)
class StoredObject:
    key: str
    size: int
    etag: str
    last_modified: datetime


class DeleteError(RuntimeError):
    pass


class RateLimiter:
    """A token bucket refilling at `per_second` units and holding up to one second's worth.
    `acquire` may overdraw it, so an amount larger than the bucket waits out its debt instead of
    blocking forever. Meters GETs started, which s3transfer cannot cap."""

    def __init__(
        self,
        *,
        per_second: int,
        clock: Callable[[], float] = time.monotonic,
        sleep: Callable[[float], None] = time.sleep,
    ) -> None:
        self._rate = per_second
        self._clock = clock
        self._sleep = sleep
        self._available = float(per_second)
        self._updated = clock()

    def acquire(self, amount: int) -> None:
        now = self._clock()
        self._available = min(self._rate, self._available + (now - self._updated) * self._rate) - amount
        self._updated = now
        if self._available < 0:
            self._sleep(-self._available / self._rate)


class _ListedObject(BaseSubscriber):
    """Gives a download the object's listed size and ETag, so s3transfer skips its HeadObject."""

    def __init__(self, obj: StoredObject) -> None:
        self._obj = obj

    def on_queued(self, future: TransferFuture, **kwargs: Any) -> None:
        future.meta.provide_transfer_size(self._obj.size)
        future.meta.provide_object_etag(self._obj.etag)


class ObjectStore:
    def __init__(
        self,
        *,
        client: S3Client,
        bucket: str,
        max_read_bytes_per_second: int,
        get_limiter: RateLimiter | None,
        sleep: Callable[[float], None] = time.sleep,
    ) -> None:
        """`max_read_bytes_per_second` caps object bytes read; `get_limiter`, if set, meters GETs started.
        `sleep` waits between rereads of an object whose read failed transiently."""
        self._client = client
        self._bucket = bucket
        self._max_read_bytes_per_second = max_read_bytes_per_second
        self._get_limiter = get_limiter
        self._sleep = sleep

    def folders(self, prefix: str) -> list[str]:
        """Full key prefixes of the direct `/`-delimited children of `prefix`."""
        pages = self._client.get_paginator("list_objects_v2").paginate(
            Bucket=self._bucket, Prefix=prefix, Delimiter="/"
        )
        return [common["Prefix"] for page in pages for common in page.get("CommonPrefixes", [])]

    def objects(self, prefix: str) -> list[StoredObject]:
        pages = self._client.get_paginator("list_objects_v2").paginate(Bucket=self._bucket, Prefix=prefix)
        return [
            StoredObject(key=item["Key"], size=item["Size"], etag=item["ETag"], last_modified=item["LastModified"])
            for page in pages
            for item in page.get("Contents", [])
        ]

    def read_in_order(self, objects: Sequence[StoredObject]) -> Iterator[bytes]:
        """The bodies of `objects`, in order, reading up to `CONCURRENCY` ahead. s3transfer holds
        all of them together to `max_read_bytes_per_second`."""
        config = TransferConfig(
            max_request_concurrency=CONCURRENCY,
            multipart_threshold=_SINGLE_GET_THRESHOLD,
            max_bandwidth=self._max_read_bytes_per_second,
        )
        with TransferManager(self._client, config) as transfers:
            pending: deque[tuple[StoredObject, TransferFuture, io.BytesIO]] = deque()
            for obj in objects:
                pending.append((obj, *self._start(transfers, obj)))
                if len(pending) == CONCURRENCY:
                    yield self._body(transfers, *pending.popleft())
            while pending:
                yield self._body(transfers, *pending.popleft())

    def _start(self, transfers: TransferManager, obj: StoredObject) -> tuple[TransferFuture, io.BytesIO]:
        if self._get_limiter is not None:
            self._get_limiter.acquire(1)
        body = io.BytesIO()
        return transfers.download(self._bucket, obj.key, body, subscribers=[_ListedObject(obj)]), body

    def _body(self, transfers: TransferManager, obj: StoredObject, future: TransferFuture, body: io.BytesIO) -> bytes:
        """The body `future` reads, rereading `obj` after transient failures."""
        retrying = Retrying(
            retry=retry_if_exception(_is_transient),
            stop=stop_after_attempt(_READ_ATTEMPTS),
            wait=_READ_WAIT,
            sleep=self._sleep,
            before_sleep=lambda state: _log_retry(obj, state),
            reraise=True,
        )
        for attempt in retrying:
            with attempt:
                if attempt.retry_state.attempt_number > 1:
                    future, body = self._start(transfers, obj)
                future.result()
        if retrying.statistics["attempt_number"] > 1:
            logger.info("read %s on attempt %d", obj.key, retrying.statistics["attempt_number"])
        return body.getvalue()

    def delete(self, keys: Iterable[str]) -> None:
        for batch in batched(keys, _DELETE_BATCH, strict=False):
            response = self._client.delete_objects(
                Bucket=self._bucket, Delete={"Objects": [{"Key": key} for key in batch], "Quiet": True}
            )
            if errors := response.get("Errors"):
                raise DeleteError(f"{len(errors)} of {len(batch)} deletes failed, first: {errors[0]}")


def _is_transient(error: BaseException) -> bool:
    match error:
        # s3transfer's own rereads of a body cut off mid-stream all failed.
        case RetriesExceededError() | BotocoreConnectionError() | HTTPClientError():
            return True
        case ClientError():
            return int(error.response.get("ResponseMetadata", {}).get("HTTPStatusCode", 0)) >= 500
        case _:
            return False


def _log_retry(obj: StoredObject, state: RetryCallState) -> None:
    assert state.outcome is not None
    assert state.next_action is not None
    error = state.outcome.exception()
    logger.warning(
        "reading %s failed (attempt %d of %d), retrying in %.0f s: %r",
        obj.key,
        state.attempt_number,
        _READ_ATTEMPTS,
        state.next_action.sleep,
        # s3transfer's wrapper says only "Max Retries Exceeded".
        error.last_exception if isinstance(error, RetriesExceededError) else error,
    )
