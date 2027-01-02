"""Supported Restic JSON and extraction interfaces."""

import json
import logging
import shutil
import subprocess
from collections.abc import Iterator, Mapping
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path, PurePosixPath
from typing import Any, BinaryIO

from python.runfiles import Runfiles

logger = logging.getLogger(__name__)

CACHE_VOLUME_MAX_USED = 0.8


class ResticOutputError(ValueError):
    pass


# Restic's documented exit code for "repository does not exist" (0.17+); for a REST
# repository, also a host that has never uploaded. https://restic.readthedocs.io/en/stable/075_scripting.html#exit-codes
REPOSITORY_MISSING_EXIT_CODE = 10


class ResticCommandError(RuntimeError):
    def __init__(self, arguments: tuple[str, ...], returncode: int, stderr: bytes):
        self.arguments = arguments
        self.returncode = returncode
        self.stderr = stderr.decode("utf-8", errors="replace").strip()
        super().__init__(f"restic {arguments[0]} failed with exit code {returncode}: {self.stderr}")


@dataclass(frozen=True)
class ResticSnapshot:
    id: str
    captured_at: datetime
    parent_id: str | None
    tree_id: str | None
    paths: tuple[str, ...]


@dataclass(frozen=True)
class ResticFile:
    path: str
    file_type: str
    byte_size: int
    modified_at: datetime | None


@dataclass(frozen=True)
class ResticChange:
    path: str
    modifier: str


def find_pinned_restic_binary() -> str:
    """The pinned Restic in Bazel runfiles. The calling target must list `//third_party/restic` in `data`."""
    return str(Runfiles.CreateOrRaise().root() / "ducktape/third_party/restic/restic_bin")


class ResticRepository:
    def __init__(self, *, binary: str, environment: Mapping[str, str], dedicated_cache_volume: bool = False):
        """With `dedicated_cache_volume`, `RESTIC_CACHE_DIR` has its volume to itself and may be emptied."""
        self.binary = binary
        self.environment = dict(environment)
        self._dedicated_cache = Path(self.environment["RESTIC_CACHE_DIR"]) if dedicated_cache_volume else None

    def _make_cache_room(self) -> None:
        # Restic never evicts files the repository still has, and on a full cache volume it retries for
        # minutes instead of reading past the cache (seen with 0.19.1).
        if self._dedicated_cache is None or not self._dedicated_cache.exists():
            return
        usage = shutil.disk_usage(self._dedicated_cache)
        if usage.used > usage.total * CACHE_VOLUME_MAX_USED:
            logger.warning(f"Emptying the Restic cache: {usage.used=} {usage.total=}")
            shutil.rmtree(self._dedicated_cache)

    def _run(self, arguments: tuple[str, ...]) -> bytes:
        self._make_cache_room()
        result = subprocess.run([self.binary, *arguments], env=self.environment, capture_output=True, check=False)
        if result.returncode != 0:
            raise ResticCommandError(arguments, result.returncode, result.stderr)
        return result.stdout

    def list_snapshots(self) -> list[ResticSnapshot]:
        try:
            payload = json.loads(self._run(("snapshots", "--json")))
        except json.JSONDecodeError as exc:
            raise ResticOutputError("restic snapshots returned invalid JSON") from exc
        if not isinstance(payload, list):
            raise ResticOutputError("restic snapshots JSON was not an array")
        snapshots = []
        for item in payload:
            if not isinstance(item, dict):
                raise ResticOutputError("restic snapshots JSON contained a non-object entry")
            try:
                snapshot_id = str(item["id"])
                captured_at = _parse_datetime(item["time"])
                paths = tuple(str(path) for path in item["paths"])
            except (KeyError, TypeError, ValueError) as exc:
                raise ResticOutputError("restic snapshot entry is missing required fields") from exc
            snapshots.append(
                ResticSnapshot(
                    id=snapshot_id,
                    captured_at=captured_at,
                    parent_id=str(item["parent"]) if item.get("parent") else None,
                    tree_id=str(item["tree"]) if item.get("tree") else None,
                    paths=paths,
                )
            )
        return sorted(snapshots, key=lambda row: (row.captured_at, row.id))

    def _json_objects(self, arguments: tuple[str, ...]) -> Iterator[tuple[int, dict[str, Any]]]:
        command = arguments[0]
        for line_number, raw_line in enumerate(self._run(arguments).splitlines(), start=1):
            if not raw_line:
                continue
            try:
                item = json.loads(raw_line)
            except json.JSONDecodeError as exc:
                raise ResticOutputError(f"restic {command} returned invalid JSON on line {line_number}") from exc
            if not isinstance(item, dict):
                raise ResticOutputError(f"restic {command} returned a non-object on line {line_number}")
            yield line_number, item

    def list_files(self, snapshot_id: str, path: str | None = None) -> list[ResticFile]:
        arguments = ("ls", "--json", snapshot_id) if path is None else ("ls", "--json", snapshot_id, path)
        files = []
        for line_number, item in self._json_objects(arguments):
            message_type = item.get("message_type", item.get("struct_type"))
            if message_type == "snapshot":
                continue
            if message_type != "node":
                raise ResticOutputError(
                    f"restic ls returned unknown message type on line {line_number}: {message_type!r}"
                )
            try:
                path = str(item["path"])
                size = int(item.get("size", 0))
                file_type = str(item["type"])
                modified_at = _parse_datetime(item["mtime"]) if item.get("mtime") else None
            except (KeyError, TypeError, ValueError) as exc:
                raise ResticOutputError(f"restic ls node is missing required fields on line {line_number}") from exc
            if size < 0:
                raise ResticOutputError(f"restic ls returned a negative file size on line {line_number}")
            files.append(
                ResticFile(path=str(PurePosixPath(path)), file_type=file_type, byte_size=size, modified_at=modified_at)
            )
        return files

    def diff_snapshots(self, before_snapshot_id: str, after_snapshot_id: str) -> list[ResticChange]:
        changes = []
        for line_number, item in self._json_objects(("diff", "--json", before_snapshot_id, after_snapshot_id)):
            message_type = item.get("message_type")
            if message_type == "statistics":
                continue
            if message_type != "change":
                raise ResticOutputError(
                    f"restic diff returned unknown message type on line {line_number}: {message_type!r}"
                )
            try:
                changes.append(ResticChange(path=str(PurePosixPath(item["path"])), modifier=str(item["modifier"])))
            except (KeyError, TypeError, ValueError) as exc:
                raise ResticOutputError(f"restic diff change is missing required fields on line {line_number}") from exc
        return changes

    def dump_to(self, snapshot_id: str, path: str, destination: BinaryIO) -> None:
        arguments = ("dump", snapshot_id, "--", path)
        self._make_cache_room()
        result = subprocess.run(
            [self.binary, *arguments], env=self.environment, stdout=destination, stderr=subprocess.PIPE, check=False
        )
        if result.returncode != 0:
            raise ResticCommandError(arguments, result.returncode, result.stderr)


def _parse_datetime(value: str) -> datetime:
    try:
        return datetime.fromisoformat(value)
    except (TypeError, ValueError) as exc:
        raise ValueError(f"invalid RFC3339 timestamp: {value!r}") from exc
