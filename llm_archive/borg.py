"""The pinned Borg CLI: list archives, import a tar stream as an archive, read archive contents."""

from __future__ import annotations

import subprocess
import tempfile
from collections.abc import Generator
from contextlib import contextmanager, suppress
from pathlib import Path
from typing import IO, Any

from pydantic import BaseModel
from python.runfiles import Runfiles

# ~4 KiB average chunks. Agent loops re-send the whole conversation on every call, so the
# archived events repeat each other at message granularity: on a sample of raw Langfuse
# events this deduplicated ~50x, against ~3x at Borg's default ~2 MiB chunks.
CHUNKER_PARAMS = "buzhash,10,16,12,4095"
COMPRESSION = "zstd,10"


def find_pinned_borg_binary() -> str:
    """The pinned Borg in Bazel runfiles. The calling target must list `//third_party/borg` in `data`."""
    return str(Runfiles.CreateOrRaise().root() / "ducktape/third_party/borg/borg_bin")


class BorgError(RuntimeError):
    def __init__(self, arguments: tuple[str, ...], returncode: int, stderr: bytes):
        self.arguments = arguments
        self.returncode = returncode
        self.stderr = stderr.decode("utf-8", errors="replace").strip()
        super().__init__(f"borg {arguments[0]} failed with exit code {returncode}: {self.stderr}")


class _Archive(BaseModel):
    name: str


class _ArchiveList(BaseModel):
    archives: list[_Archive]


class _Item(BaseModel):
    type: str
    path: str
    size: int


class BorgRepository:
    def __init__(self, *, binary: str, location: Path) -> None:
        self._binary = binary
        self._location = location

    def _archive(self, name: str) -> str:
        return f"{self._location}::{name}"

    @contextmanager
    def _process(self, arguments: tuple[str, ...], **popen: Any) -> Generator[subprocess.Popen[bytes]]:
        """Borg, stopped with SIGTERM if the block raises: Borg then rolls back and releases the
        repository lock, which SIGKILL would leave behind for the next run to time out on."""
        with subprocess.Popen([self._binary, *arguments], **popen) as process:
            try:
                yield process
            except BaseException:
                process.terminate()
                process.wait()
                # Unwritten input would otherwise raise BrokenPipeError on close, masking the cause.
                if process.stdin is not None:
                    with suppress(BrokenPipeError):
                        process.stdin.close()
                raise

    def _run(self, *arguments: str) -> bytes:
        with self._process(arguments, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as process:
            stdout, stderr = process.communicate()
        if process.returncode != 0:
            raise BorgError(arguments, process.returncode, stderr)
        return stdout

    def create_if_missing(self) -> None:
        """Create the repository, unencrypted, unless its directory exists. The parent must exist,
        so an unmounted volume fails instead of silently receiving a fresh repository."""
        if self._location.exists():
            return
        if not self._location.parent.is_dir():
            raise FileNotFoundError(f"repository parent is not a directory: {self._location.parent=}")
        # Unencrypted: the source bucket is plaintext, and a key would be one more thing to lose.
        self._run("init", "--encryption", "none", str(self._location))

    def archive_names(self) -> set[str]:
        listing = _ArchiveList.model_validate_json(self._run("list", "--json", str(self._location)))
        return {archive.name for archive in listing.archives}

    def file_sizes(self, archive: str) -> dict[str, int]:
        """Size of every regular file in `archive`, by path."""
        items = (
            _Item.model_validate_json(line)
            for line in self._run("list", "--json-lines", self._archive(archive)).splitlines()
        )
        return {item.path: item.size for item in items if item.type == "-"}

    def read(self, archive: str, path: str) -> bytes:
        return self._run("extract", "--stdout", self._archive(archive), path)

    @contextmanager
    def import_tar(self, archive: str) -> Generator[IO[bytes]]:
        """A stream that becomes `archive` once the block exits cleanly.

        An exception in the block stops Borg before its input ends, so a partial tar stream is
        never committed as an archive.
        """
        arguments = (
            "import-tar",
            "--chunker-params",
            CHUNKER_PARAMS,
            "--compression",
            COMPRESSION,
            self._archive(archive),
            "-",
        )
        # Borg's stderr goes to a file: a pipe could fill while we block writing its stdin.
        with (
            tempfile.TemporaryFile() as stderr,
            self._process(arguments, stdin=subprocess.PIPE, stderr=stderr) as process,
        ):
            if process.stdin is None:
                raise RuntimeError("Popen(stdin=PIPE) returned no stdin")
            yield process.stdin
            process.stdin.close()
            if (returncode := process.wait()) != 0:
                stderr.seek(0)
                raise BorgError(arguments, returncode, stderr.read())
