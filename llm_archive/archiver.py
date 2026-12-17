"""Archive raw LLM events from S3 into Borg and delete them from the bucket once they verify
against the archive: finished UTC day folders one archive per day (`run`), or a retired prefix as
one archive (`run_prefix`)."""

from __future__ import annotations

import io
import logging
import re
import tarfile
from datetime import UTC, date, datetime, time, timedelta

from pydantic import BaseModel, ConfigDict

from llm_archive.borg import BorgRepository
from llm_archive.object_store import ObjectStore, StoredObject
from llm_archive.settings import PrefixSettings, Settings

logger = logging.getLogger(__name__)

MANIFEST_PATH = "llm-archive-manifest.jsonl"
# Day folders are named for the UTC time Langfuse received each batch, so a folder is complete
# once its day ends. The margin covers uploads still in flight at midnight.
_SETTLE = timedelta(hours=1)
_DAY_FOLDER = re.compile(r"(\d{4})/(\d{2})/(\d{2})/")


class ManifestEntry(BaseModel):
    """One archived object as the bucket listed it."""

    model_config = ConfigDict(frozen=True)

    key: str
    size: int
    etag: str
    last_modified: datetime


class ArchiveMismatchError(RuntimeError):
    pass


class SourceChangedError(RuntimeError):
    pass


def archive_name(label: str, day: date) -> str:
    return f"{label}-{day.isoformat()}"


def day_prefix(prefix: str, day: date) -> str:
    return f"{prefix}{day:%Y/%m/%d}/"


def list_days(store: ObjectStore, prefix: str) -> list[date]:
    return sorted(
        _parse_day(prefix, day)
        for year in store.folders(prefix)
        for month in store.folders(year)
        for day in store.folders(month)
    )


def _parse_day(prefix: str, folder: str) -> date:
    match = _DAY_FOLDER.fullmatch(folder.removeprefix(prefix))
    if match is None:
        raise ValueError(f"not a YYYY/MM/DD/ day folder: {folder=}")
    year, month, day = match.groups()
    return date(int(year), int(month), int(day))


def _tar_member(path: str, size: int, modified: datetime) -> tarfile.TarInfo:
    member = tarfile.TarInfo(path)
    member.size = size
    member.mtime = modified.timestamp()
    return member


def _manifest(objects: list[StoredObject]) -> bytes:
    entries = (ManifestEntry(key=o.key, size=o.size, etag=o.etag, last_modified=o.last_modified) for o in objects)
    return "".join(entry.model_dump_json() + "\n" for entry in entries).encode()


def _verify(borg: BorgRepository, name: str, expected: dict[str, int]) -> None:
    actual = borg.file_sizes(name)
    if actual != expected:
        missing = sorted(expected.keys() - actual.keys())
        extra = sorted(actual.keys() - expected.keys())
        resized = sorted(path for path in expected.keys() & actual.keys() if expected[path] != actual[path])
        raise ArchiveMismatchError(f"{name=} differs from its source: {missing[:3]=} {extra[:3]=} {resized[:3]=}")


def archive_objects(
    *, store: ObjectStore, borg: BorgRepository, name: str, objects: list[StoredObject], now: datetime
) -> None:
    manifest = _manifest(objects)
    with borg.import_tar(name) as stream, tarfile.open(fileobj=stream, mode="w|", format=tarfile.PAX_FORMAT) as tar:
        for obj, body in zip(objects, store.read_in_order([obj.key for obj in objects]), strict=True):
            # tarfile copies exactly the declared size, so a longer body would be cut silently.
            if len(body) != obj.size:
                raise SourceChangedError(f"{obj.key=} read {len(body)} bytes, listed {obj.size}")
            tar.addfile(_tar_member(obj.key, obj.size, obj.last_modified), io.BytesIO(body))
        tar.addfile(_tar_member(MANIFEST_PATH, len(manifest), now), io.BytesIO(manifest))
    _verify(borg, name, {obj.key: obj.size for obj in objects} | {MANIFEST_PATH: len(manifest)})
    logger.info("archived %s: %d objects, %d bytes", name, len(objects), sum(obj.size for obj in objects))


def delete_archived(*, store: ObjectStore, borg: BorgRepository, name: str, prefix: str) -> None:
    """Delete the objects under `prefix` if every one of them is in archive `name` unchanged."""
    raw_manifest = borg.read(name, MANIFEST_PATH)
    manifest = [ManifestEntry.model_validate_json(line) for line in raw_manifest.splitlines()]
    _verify(borg, name, {entry.key: entry.size for entry in manifest} | {MANIFEST_PATH: len(raw_manifest)})
    archived = {entry.key: (entry.size, entry.etag) for entry in manifest}
    current = store.objects(prefix)
    changed = [obj.key for obj in current if archived.get(obj.key) != (obj.size, obj.etag)]
    if changed:
        raise SourceChangedError(
            f"{name=}: {len(changed)} bucket objects are not archived as listed, e.g. {changed[:3]}"
        )
    store.delete(obj.key for obj in current)
    logger.info("deleted %s from the bucket: %d objects", name, len(current))


def run(*, store: ObjectStore, borg: BorgRepository, settings: Settings, now: datetime) -> None:
    """Archive every finished day not yet archived, then, if enabled, delete archived days older
    than the live window. Days go oldest first; the first failure stops the run."""
    archived = borg.archive_names()
    delete_before = now.astimezone(UTC).date() - timedelta(days=settings.live_window_days)
    for day in list_days(store, settings.prefix):
        name = archive_name(settings.label, day)
        prefix = day_prefix(settings.prefix, day)
        if name not in archived:
            if datetime.combine(day + timedelta(days=1), time(), UTC) + _SETTLE > now:
                continue
            archive_objects(store=store, borg=borg, name=name, objects=store.objects(prefix), now=now)
        if settings.delete_source and day < delete_before:
            delete_archived(store=store, borg=borg, name=name, prefix=prefix)


def run_prefix(*, store: ObjectStore, borg: BorgRepository, settings: PrefixSettings, now: datetime) -> None:
    """Archive everything under the prefix into one archive unless it exists, then, if enabled,
    delete what the archive holds. Rerunning resumes after whichever step finished."""
    if settings.archive not in borg.archive_names():
        archive_objects(store=store, borg=borg, name=settings.archive, objects=store.objects(settings.prefix), now=now)
    if settings.delete_source:
        delete_archived(store=store, borg=borg, name=settings.archive, prefix=settings.prefix)
