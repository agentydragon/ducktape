"""The S3 operations the archiver uses: list folders and objects, stream bodies, delete keys."""

from __future__ import annotations

from collections.abc import Iterable
from dataclasses import dataclass
from datetime import datetime
from itertools import batched
from typing import TYPE_CHECKING

if TYPE_CHECKING:
    from botocore.response import StreamingBody
    from types_boto3_s3.client import S3Client

# S3's DeleteObjects limit.
_DELETE_BATCH = 1000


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

    def open(self, key: str) -> StreamingBody:
        return self._client.get_object(Bucket=self._bucket, Key=key)["Body"]

    def delete(self, keys: Iterable[str]) -> None:
        for batch in batched(keys, _DELETE_BATCH, strict=False):
            response = self._client.delete_objects(
                Bucket=self._bucket, Delete={"Objects": [{"Key": key} for key in batch], "Quiet": True}
            )
            if errors := response.get("Errors"):
                raise DeleteError(f"{len(errors)} of {len(batch)} deletes failed, first: {errors[0]}")
