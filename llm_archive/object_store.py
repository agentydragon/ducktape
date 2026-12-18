"""The S3 operations the archiver uses: list folders and objects, read bodies, delete keys."""

from __future__ import annotations

import io
import time
from collections import deque
from collections.abc import Callable, Iterable, Iterator, Sequence
from dataclasses import dataclass
from datetime import datetime
from itertools import batched
from typing import TYPE_CHECKING, Any

from s3transfer.futures import TransferFuture
from s3transfer.manager import TransferConfig, TransferManager
from s3transfer.subscribers import BaseSubscriber

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client

# S3's DeleteObjects limit.
_DELETE_BATCH = 1000
# GETs in flight. One at a time, each waited ~80 ms on SeaweedFS while the archiver idled at
# ~5 MB/s. Raw events average ~0.4 MB, so the read-ahead stays small. Size the client's
# connection pool (`max_pool_connections`) to match.
CONCURRENCY = 16
# Above any raw event, so s3transfer reads each object with one GET rather than parallel ranged
# GETs, which would add seeks on the source HDDs.
_SINGLE_GET_THRESHOLD = 5 * 1024**3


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
        self, *, client: S3Client, bucket: str, max_read_bytes_per_second: int, get_limiter: RateLimiter | None
    ) -> None:
        """`max_read_bytes_per_second` caps object bytes read; `get_limiter`, if set, meters GETs started."""
        self._client = client
        self._bucket = bucket
        self._max_read_bytes_per_second = max_read_bytes_per_second
        self._get_limiter = get_limiter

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
            pending: deque[tuple[TransferFuture, io.BytesIO]] = deque()
            for obj in objects:
                if self._get_limiter is not None:
                    self._get_limiter.acquire(1)
                body = io.BytesIO()
                future = transfers.download(self._bucket, obj.key, body, subscribers=[_ListedObject(obj)])
                pending.append((future, body))
                if len(pending) == CONCURRENCY:
                    yield _body(*pending.popleft())
            while pending:
                yield _body(*pending.popleft())

    def delete(self, keys: Iterable[str]) -> None:
        for batch in batched(keys, _DELETE_BATCH, strict=False):
            response = self._client.delete_objects(
                Bucket=self._bucket, Delete={"Objects": [{"Key": key} for key in batch], "Quiet": True}
            )
            if errors := response.get("Errors"):
                raise DeleteError(f"{len(errors)} of {len(batch)} deletes failed, first: {errors[0]}")


def _body(future: TransferFuture, body: io.BytesIO) -> bytes:
    future.result()
    return body.getvalue()
