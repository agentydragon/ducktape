"""Fixtures for the rendered-branch tools: a source repository with a remote."""

from dataclasses import dataclass
from pathlib import Path

import pytest

from testing.git_repo import git, init_git_repo, ref_oid

FAKE_COMMITTER = "Fake Publisher <publisher@example.invalid>"


@dataclass(frozen=True)
class SourceRepository:
    """A working repository whose `origin` is a bare repository beside it."""

    path: Path
    origin: Path

    def commit(self, files: dict[str, str], *, message: str = "Fake source change") -> str:
        for name, content in files.items():
            target = self.path / name
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(content)
        git(self.path, "add", "--all")
        git(self.path, "commit", "--quiet", "--message", message)
        return ref_oid(self.path)


@pytest.fixture
def source_repository(tmp_path: Path) -> SourceRepository:
    origin = tmp_path / "origin.git"
    origin.mkdir()
    git(origin, "init", "--quiet", "--bare")
    path = tmp_path / "source"
    path.mkdir()
    init_git_repo(path)
    git(path, "remote", "add", "origin", str(origin))
    return SourceRepository(path=path, origin=origin)
