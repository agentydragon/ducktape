"""Tests for bounding a dedicated Restic cache volume."""

import shutil
from pathlib import Path
from types import SimpleNamespace

import pytest
import pytest_bazel

from ai_session_archive.restic import ResticRepository


@pytest.mark.parametrize(
    ("used_percent", "dedicated", "kept"), [(95, True, False), (50, True, True), (95, False, True)]
)
def test_only_a_nearly_full_dedicated_cache_is_emptied(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch, used_percent: int, dedicated: bool, kept: bool
) -> None:
    cache = tmp_path / "cache"
    cache.mkdir()
    (cache / "cached-index").touch()
    monkeypatch.setattr(shutil, "disk_usage", lambda _: SimpleNamespace(total=100, used=used_percent))
    repository = ResticRepository(
        binary="true", environment={"RESTIC_CACHE_DIR": str(cache)}, dedicated_cache_volume=dedicated
    )

    with (tmp_path / "output").open("wb") as output:
        repository.dump_to("snapshot", "/file", output)

    assert cache.exists() is kept


if __name__ == "__main__":
    pytest_bazel.main()
