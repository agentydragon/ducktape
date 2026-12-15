"""Baseline lookup for visual-review bundles."""

from __future__ import annotations

import logging
from dataclasses import dataclass
from typing import TYPE_CHECKING, Protocol, cast

from botocore.exceptions import ClientError

from devinfra.pr_visuals.metadata import BASELINE_POINTER_PREFIX, REVIEW_PREFIX, BaselineMetadata, BaselinePointer

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client

logger = logging.getLogger(__name__)


class BaselineSource(Protocol):
    """Opaque reader over the published visual-review object store.

    The publisher owns key construction (commit + target + asset); the source is
    just ``key → bytes`` (``None`` when the object is absent), so a fake in tests
    is a plain ``dict[str, bytes]``.
    """

    def fetch(self, key: str) -> bytes | None: ...


def _is_not_found(error: ClientError) -> bool:
    return error.response.get("Error", {}).get("Code") in ("NoSuchKey", "404")


@dataclass(frozen=True)
class S3BaselineSource:
    client: S3Client
    bucket: str

    def fetch(self, key: str) -> bytes | None:
        try:
            body = self.client.get_object(Bucket=self.bucket, Key=key)["Body"].read()
        except ClientError as error:
            if _is_not_found(error):
                return None
            raise
        return cast(bytes, body)


def _baseline_pointer_key(slug: str) -> str:
    """Mutable per-target pointer to the last devel commit that published it.

    A PR's base commit bundle may lack targets that its CI run did not cover.
    The pointer names the newest devel commit whose immutable review bundle
    carries the target, and PR runs use it when the base bundle misses.
    """
    return f"{BASELINE_POINTER_PREFIX}/{slug}.json"


@dataclass(frozen=True)
class ResolvedBaseline:
    commit_sha: str
    metadata: BaselineMetadata
    fallback: bool


def _review_key(commit_sha: str, slug: str, *parts: str) -> str:
    return "/".join((REVIEW_PREFIX, commit_sha, "tests", slug, *parts))


def resolve_baseline(slug: str, base_sha: str | None, source: BaselineSource) -> ResolvedBaseline | None:
    def metadata_at(sha: str) -> BaselineMetadata | None:
        body = source.fetch(_review_key(sha, slug, "metadata.json"))
        if body is None:
            return None
        metadata = BaselineMetadata.model_validate_json(body)
        if not metadata.baseline_eligible:
            return None
        # A parent PR's review can include removals relative to its own baseline.
        # Those entries have no candidate image at the parent commit.
        metadata.assets = [asset for asset in metadata.assets if asset.classification != "removed"]
        return metadata

    if base_sha is not None and (metadata := metadata_at(base_sha)) is not None:
        return ResolvedBaseline(commit_sha=base_sha, metadata=metadata, fallback=False)
    if (body := source.fetch(_baseline_pointer_key(slug))) is not None:
        pointer = BaselinePointer.model_validate_json(body)
        if (metadata := metadata_at(pointer.commit_sha)) is not None:
            return ResolvedBaseline(commit_sha=pointer.commit_sha, metadata=metadata, fallback=True)
    return None


def write_baseline_pointers(slugs: list[str], *, commit_sha: str, bucket: str, client: S3Client) -> None:
    """Point the current protocol's baseline at this commit for every published target.

    Runs on devel pushes after the immutable bundle upload succeeds, so PR runs
    can fall back to the newest devel bundle carrying each target (see
    :func:`_baseline_pointer_key`). Pointers are the bucket's only mutable
    objects — the commit bundles they reference stay immutable.
    """
    for slug in slugs:
        client.put_object(
            Bucket=bucket,
            Key=_baseline_pointer_key(slug),
            Body=BaselinePointer(commit_sha=commit_sha).model_dump_json().encode(),
            CacheControl="no-cache",
            ContentType="application/json",
        )
