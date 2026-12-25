"""The image's layers serve pg_squeeze where CNPG looks: `lib/` and `share/extension/`."""

import os
import posixpath
import tarfile

import pytest
import pytest_bazel
from python.runfiles import Runfiles


def _image_entries() -> dict[str, tarfile.TarInfo]:
    runfiles = Runfiles.CreateOrRaise()
    entries: dict[str, tarfile.TarInfo] = {}
    for layer in ("PACKAGE_LAYER", "LAYOUT_LAYER"):
        with tarfile.open(runfiles.Rlocation(os.environ[layer])) as tar:
            entries |= {posixpath.normpath(entry.name): entry for entry in tar.getmembers()}
    return entries


def _resolve(entries: dict[str, tarfile.TarInfo], path: str) -> tarfile.TarInfo:
    """The entry `path` names inside the mounted image, following relative links."""
    parts = path.split("/")
    for depth in range(1, len(parts) + 1):
        prefix = "/".join(parts[:depth])
        entry = entries.get(prefix)
        if entry is not None and entry.issym():
            target = posixpath.join(posixpath.dirname(prefix), entry.linkname, *parts[depth:])
            return _resolve(entries, posixpath.normpath(target))
    return entries[path]


@pytest.mark.parametrize("path", ["lib/pg_squeeze.so", "share/extension/pg_squeeze.control"])
def test_cnpg_reads_extension_file(path: str) -> None:
    assert _resolve(_image_entries(), path).isfile()


if __name__ == "__main__":
    pytest_bazel.main()
