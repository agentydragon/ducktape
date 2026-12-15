"""Remove prunable Bazel output bases under their Bazel lock."""

import errno
import fcntl
import logging
import os
import shutil
import stat
import uuid
from collections.abc import Iterator, Sequence
from contextlib import contextmanager
from pathlib import Path

from devinfra.gc.output_base_gc import (
    QUARANTINE_PREFIX,
    MetadataError,
    PrunableBase,
    file_identity,
    inspect_output_base,
    mount_points,
    retry_rmtree_after_permission_error,
)
from devinfra.gc.output_base_report import inspection_reason
from devinfra.gc.removal import Failed, RemovalResult, Removed, Skipped

logger = logging.getLogger(__name__)


@contextmanager
def _bazel_lock(base: Path, *, uid: int) -> Iterator[int]:
    lock_path = base / "lock"
    try:
        fd = os.open(lock_path, os.O_RDWR | os.O_CLOEXEC | os.O_NOFOLLOW)
    except OSError as error:
        raise MetadataError(f"cannot open lock: {error.strerror}") from error
    try:
        metadata = os.fstat(fd)
        if not stat.S_ISREG(metadata.st_mode) or metadata.st_uid != uid:
            raise MetadataError("lock is not a regular file owned by the current user")
        try:
            fcntl.lockf(fd, fcntl.LOCK_EX | fcntl.LOCK_NB, 1, 0, os.SEEK_SET)
        except OSError as error:
            if error.errno in (errno.EACCES, errno.EAGAIN):
                raise MetadataError("Bazel lock is busy") from error
            raise
        metadata = os.fstat(fd)
        path_metadata = lock_path.lstat()
        if metadata.st_nlink == 0 or file_identity(metadata) != file_identity(path_metadata):
            raise MetadataError("lock changed while it was being acquired")
        yield fd
    finally:
        os.close(fd)


def delete_prunable_base(
    candidate: PrunableBase,
    *,
    uid: int | None = None,
    proc_root: Path = Path("/proc"),
    mountinfo_path: Path = Path("/proc/self/mountinfo"),
) -> RemovalResult[Path]:
    """Revalidate `candidate` under its Bazel lock, quarantine it, then remove the quarantine.

    Independent of every other base (each has its own lock file), so callers may run several at
    once.
    """
    uid = os.getuid() if uid is None else uid
    logger.info("Deleting output base %s", candidate.path)
    quarantine: Path | None = None
    try:
        with _bazel_lock(candidate.path, uid=uid):
            fresh = inspect_output_base(
                candidate.path,
                uid=uid,
                points=mount_points(mountinfo_path=mountinfo_path),
                layout=candidate.layout,
                proc_root=proc_root,
            )
            if not isinstance(fresh, PrunableBase):
                return Skipped(candidate.path, inspection_reason(fresh))
            if fresh.identity != candidate.identity or fresh.workspace != candidate.workspace:
                return Skipped(candidate.path, "output-base identity or workspace changed")

            quarantine = candidate.path.parent / f"{QUARANTINE_PREFIX}{candidate.path.name}-{uuid.uuid4().hex}"
            candidate.path.rename(quarantine)
            (quarantine / "lock").unlink()
        assert quarantine is not None
        shutil.rmtree(quarantine, onexc=retry_rmtree_after_permission_error)
        return Removed(candidate.path)
    except MetadataError as error:
        return Skipped(candidate.path, str(error))
    except RuntimeError as error:
        if quarantine is None:
            return Skipped(candidate.path, str(error))
        return Failed(candidate.path, str(error), quarantine)
    except OSError as error:
        return Failed(candidate.path, str(error), quarantine)


def delete_prunable_bases(
    candidates: Sequence[PrunableBase],
    *,
    uid: int | None = None,
    proc_root: Path = Path("/proc"),
    mountinfo_path: Path = Path("/proc/self/mountinfo"),
) -> list[RemovalResult[Path]]:
    return [
        delete_prunable_base(candidate, uid=uid, proc_root=proc_root, mountinfo_path=mountinfo_path)
        for candidate in candidates
    ]
