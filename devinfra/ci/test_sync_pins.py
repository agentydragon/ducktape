import io
import zipfile
from dataclasses import dataclass
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import Mock

import pytest
import pytest_bazel
from github.GithubException import GithubException

from devinfra.ci import sync_pins
from devinfra.ci.artifacts import Artifact, Pin, Sources
from devinfra.ci.sync_pins import missing_wheel_imports, release_is_on_devel


@dataclass
class FakeComparison:
    status: str


class FakeRepo:
    def __init__(self, statuses: dict[str, str]) -> None:
        self.statuses = statuses
        self.compared: list[tuple[str, str]] = []
        self.refs: dict[str, SimpleNamespace] = {}
        self.annotated_tags: dict[str, SimpleNamespace] = {}

    def compare(self, base: str, head: str) -> FakeComparison:
        self.compared.append((base, head))
        return FakeComparison(self.statuses[base])

    def get_git_ref(self, ref: str) -> SimpleNamespace:
        return SimpleNamespace(object=self.refs[ref])

    def get_git_tag(self, sha: str) -> SimpleNamespace:
        return SimpleNamespace(object=self.annotated_tags[sha])


def test_git_tag_controls_ancestry_and_caches_comparison_by_commit() -> None:
    repo = FakeRepo({"feature": "diverged", "old-devel": "ahead"})
    reachable: dict[str, bool] = {}
    feature = "release/example/sha256-aaaaaaaaaaaa"
    old_devel = "release/example/sha256-bbbbbbbbbbbb"
    other_artifact = "release/other-example/sha256-cccccccccccc"
    blob = "release/example/sha256-dddddddddddd"
    repo.refs = {
        f"tags/{feature}": SimpleNamespace(type="commit", sha="feature"),
        f"tags/{old_devel}": SimpleNamespace(type="tag", sha="outer-tag"),
        f"tags/{other_artifact}": SimpleNamespace(type="commit", sha="old-devel"),
        f"tags/{blob}": SimpleNamespace(type="blob", sha="blob"),
    }
    repo.annotated_tags = {
        "outer-tag": SimpleNamespace(type="tag", sha="inner-tag"),
        "inner-tag": SimpleNamespace(type="commit", sha="old-devel"),
    }
    assert not release_is_on_devel(repo, feature, "current-devel", reachable)
    assert release_is_on_devel(repo, old_devel, "current-devel", reachable)
    assert release_is_on_devel(repo, other_artifact, "current-devel", reachable)
    assert not release_is_on_devel(repo, blob, "current-devel", reachable)
    assert repo.compared == [("feature", "current-devel"), ("old-devel", "current-devel")]


def test_indeterminate_ancestry_aborts_pin_sync(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    tag = "release/example/sha256-aaaaaaaaaaaa"
    release = SimpleNamespace(tag_name=tag, created_at=1, draft=False, prerelease=False, target_commitish="devel")
    repo = SimpleNamespace(
        get_releases=lambda: [release],
        get_branch=lambda _: SimpleNamespace(commit=SimpleNamespace(sha="devel")),
        get_git_ref=lambda _: SimpleNamespace(object=SimpleNamespace(type="commit", sha="release-commit")),
        compare=Mock(side_effect=GithubException(503, {"message": "Service unavailable"}, {})),
    )
    source = tmp_path / "pins.json"
    original_pins = Sources(pins={}).model_dump_json()
    source.write_text(original_pins)
    monkeypatch.setattr(sync_pins, "Github", lambda **_: SimpleNamespace(get_repo=lambda _: repo))
    monkeypatch.setattr(sync_pins, "ARTIFACTS", [Artifact(pkg="example", filename="example.whl")])
    monkeypatch.setattr(sync_pins, "sources_path", lambda: source)
    monkeypatch.setenv("GH_TOKEN", "test-token")

    with pytest.raises(GithubException, match="503"):
        sync_pins.main()

    assert source.read_text() == original_pins


def _wheel(files: dict[str, str]) -> bytes:
    result = io.BytesIO()
    with zipfile.ZipFile(result, "w") as archive:
        for path, text in files.items():
            archive.writestr(path, text)
    return result.getvalue()


@pytest.mark.parametrize(
    ("util_files", "hook_source", "expected"),
    [
        ({"util/otel.py": ""}, "from util.otel import JsonlSpanExporter", []),
        ({"util/otel/__init__.py": ""}, "from util.otel import JsonlSpanExporter", []),
        ({}, "from util.otel import JsonlSpanExporter", ["ducktape-git-hooks imports util.otel"]),
        ({}, "from util import otel", ["ducktape-git-hooks imports util.otel"]),
        ({}, "import logging", []),
    ],
)
def test_util_pin_waits_for_released_wheel_consumers(
    util_files: dict[str, str], hook_source: str, expected: list[str]
) -> None:
    hooks = _wheel({"devinfra/precommit/git_hook.py": hook_source})
    assert missing_wheel_imports(_wheel(util_files), hooks) == expected


@pytest.mark.parametrize(
    ("new_util", "new_hooks", "util_has_otel", "hooks_import_otel", "hooks_available", "advance"),
    [
        (True, False, False, True, True, False),  # Existing hooks block removal of util.otel.
        (False, True, False, True, True, False),  # New hooks cannot add an unavailable import.
        (True, True, True, True, True, True),  # Both pins advance when the proposed pair is compatible.
        (True, True, False, False, True, True),  # A migrated hooks wheel allows util.otel removal.
        (True, False, True, False, False, False),  # Missing hooks wheel blocks the util update.
    ],
)
def test_pin_sync_never_publishes_incompatible_wheel_set(
    monkeypatch: pytest.MonkeyPatch,
    tmp_path: Path,
    new_util: bool,
    new_hooks: bool,
    util_has_otel: bool,
    hooks_import_otel: bool,
    hooks_available: bool,
    advance: bool,
) -> None:
    # Hooks precede util in the real artifact inventory.
    filenames = {name: f"{name}.whl" for name in ("ducktape-git-hooks", "ducktape-util", "unrelated")}

    def release(name: str, revision: str) -> SimpleNamespace:
        digest = revision * 12
        return SimpleNamespace(
            tag_name=f"release/{name}/sha256-{digest}",
            url_tag=f"release%2F{name}%2Fsha256-{digest}",
            created_at=int(revision),
            draft=False,
            prerelease=False,
            target_commitish="some-branch",
        )

    old_util = release("ducktape-util", "1")
    old_hooks = release("ducktape-git-hooks", "1")
    latest_util = release("ducktape-util", "2") if new_util else old_util
    latest_hooks = release("ducktape-git-hooks", "2") if new_hooks else old_hooks
    old_unrelated = release("unrelated", "1")
    latest_unrelated = release("unrelated", "2")
    releases = [old_util, latest_util, old_unrelated, latest_unrelated]
    # A missing release listing must still check the currently pinned hooks wheel.
    if new_hooks:
        releases.extend([old_hooks, latest_hooks])
    repo = SimpleNamespace(
        get_releases=lambda: releases,
        get_branch=lambda _: SimpleNamespace(commit=SimpleNamespace(sha="devel")),
        get_git_ref=lambda ref: SimpleNamespace(object=SimpleNamespace(type="commit", sha=ref[-1])),
        compare=lambda _base, _head: SimpleNamespace(status="ahead"),
    )
    monkeypatch.setattr(sync_pins, "Github", lambda **_: SimpleNamespace(get_repo=lambda _: repo))
    monkeypatch.setattr(
        sync_pins, "ARTIFACTS", [Artifact(pkg=name, filename=filename) for name, filename in filenames.items()]
    )
    monkeypatch.setattr(sync_pins, "url_sha256", lambda _: "sha256")
    monkeypatch.setenv("GH_TOKEN", "test-token")
    monkeypatch.setenv("GITHUB_OUTPUT", str(tmp_path / "github-output"))

    def url(release: SimpleNamespace, name: str) -> str:
        return f"https://github.com/agentydragon/ducktape/releases/download/{release.url_tag}/{filenames[name]}"

    source = tmp_path / "pins.json"
    source.write_text(
        Sources(
            pins={
                "ducktape-util": Pin(url=url(old_util, "ducktape-util"), sha256="old"),
                **(
                    {"ducktape-git-hooks": Pin(url=url(old_hooks, "ducktape-git-hooks"), sha256="old")}
                    if hooks_available
                    else {}
                ),
                "unrelated": Pin(url=url(old_unrelated, "unrelated"), sha256="old"),
            }
        ).model_dump_json()
    )
    monkeypatch.setattr(sync_pins, "sources_path", lambda: source)
    wheels = {
        url(latest_util, "ducktape-util"): _wheel({"util/otel.py": ""} if util_has_otel else {}),
        url(latest_hooks, "ducktape-git-hooks"): _wheel(
            {"devinfra/precommit/git_hook.py": "from util.otel import JsonlSpanExporter" if hooks_import_otel else ""}
        ),
    }
    monkeypatch.setattr(sync_pins, "download_wheel", lambda url: wheels[url])

    sync_pins.main()

    pins = Sources.model_validate_json(source.read_text()).pins
    assert pins["ducktape-util"].url == url(latest_util if advance else old_util, "ducktape-util")
    if hooks_available:
        assert pins["ducktape-git-hooks"].url == url(latest_hooks if advance else old_hooks, "ducktape-git-hooks")
    else:
        assert "ducktape-git-hooks" not in pins
    assert pins["unrelated"].url == url(latest_unrelated, "unrelated")


if __name__ == "__main__":
    pytest_bazel.main()
