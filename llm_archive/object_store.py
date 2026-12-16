"""The S3 operations the archiver uses: list folders and objects, read bodies, delete keys."""

from __future__ import annotations

from collections import deque
from collections.abc import Iterable, Iterator, Sequence
from concurrent.futures import Future, ThreadPoolExecutor
from dataclasses import dataclass
from datetime import datetime
from itertools import batched
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client

# S3's DeleteObjects limit.
_DELETE_BATCH = 1000
# GETs in flight. One at a time, each waited ~80 ms on SeaweedFS while the archiver idled at
# ~5 MB/s. Raw events average ~0.4 MB, so the read-ahead stays small. Size the client's
# connection pool (`max_pool_connections`) to match.
CONCURRENCY = 16


@dataclass(frozen=True)
class StoredObject:
    key: str
    size: int
    etag: str
    last_modified: datetime


class DeleteError(RuntimeError):
    pass


class ObjectStore:
    def __init__(self, *, client: S3Client, bucket: str) -> None:
        self._client = client
        self._bucket = bucket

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

    def read(self, key: str) -> bytes:
        # botocore's `StreamingBody.read` is untyped.
        body: bytes = self._client.get_object(Bucket=self._bucket, Key=key)["Body"].read()
        return body

    def read_in_order(self, keys: Sequence[str]) -> Iterator[bytes]:
        """The bodies of `keys`, in order, reading up to `CONCURRENCY` ahead."""
        with ThreadPoolExecutor(max_workers=CONCURRENCY) as pool:
            pending: deque[Future[bytes]] = deque()
            for key in keys:
                pending.append(pool.submit(self.read, key))
                if len(pending) == CONCURRENCY:
                    yield pending.popleft().result()
            while pending:
                yield pending.popleft().result()

    def delete(self, keys: Iterable[str]) -> None:
        for batch in batched(keys, _DELETE_BATCH, strict=False):
            response = self._client.delete_objects(
                Bucket=self._bucket, Delete={"Objects": [{"Key": key} for key in batch], "Quiet": True}
            )
            if errors := response.get("Errors"):
                raise DeleteError(f"{len(errors)} of {len(batch)} deletes failed, first: {errors[0]}")
