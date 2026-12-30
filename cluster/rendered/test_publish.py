import io
import tarfile
from pathlib import Path
from typing import Any

import pytest
import pytest_bazel

from cluster.rendered import publish
from cluster.rendered.conftest import SourceRepository
from cluster.rendered.publish import (
    COMMENT_MARKER,
    DivergedSourceError,
    FileChange,
    HandEditedBranchError,
    MissingPinsError,
    Published,
    PullRequestRender,
    Skipped,
    changed_committed_files,
    changed_files,
    commit_tar,
    publish_branch,
    publish_pull_request,
    render_comment,
    rendered_source,
)
from testing.git_repo import configure_git_author, git, ref_oid

_BRANCH = "fake-rendered"
_PINNED_ROOT = "cluster/fake-pinned"
_MANIFEST = f"{_PINNED_ROOT}/fake-app/fake-app.k8s.yaml"
_PARKED = "cluster/fake-parked/fake-app/kustomization.yaml"


def _write_tar(path: Path, files: dict[str, str]) -> Path:
    with tarfile.open(path, "w") as tar:
        for name, content in files.items():
            info = tarfile.TarInfo(name)
            info.size = len(content.encode())
            tar.addfile(info, io.BytesIO(content.encode()))
    return path


def _publish(
    repository: SourceRepository,
    tmp_path: Path,
    source: str,
    content: str,
    *,
    replace_hand_edit: bool = False,
    carry_pins: bool = False,
) -> Published | Skipped:
    return publish_branch(
        repository.path,
        remote="origin",
        branch=_BRANCH,
        tar_path=_write_tar(tmp_path / f"rendered-{source}.tar", {_MANIFEST: content}),
        source=source,
        replace_hand_edit=replace_hand_edit,
        carry_pins_under=_PINNED_ROOT if carry_pins else None,
        push_attempts=2,
    )


def _branch_file(repository: SourceRepository, branch: str = _BRANCH) -> str:
    return git(repository.origin, "show", f"{branch}:{_MANIFEST}")


def test_first_publish_creates_branch_recording_its_source(source_repository: SourceRepository, tmp_path: Path) -> None:
    source = source_repository.commit({"fake_generator.py": "one\n"})

    outcome = _publish(source_repository, tmp_path, source, "one\n")

    assert isinstance(outcome, Published)
    assert ref_oid(source_repository.origin, _BRANCH) == outcome.commit
    assert rendered_source(source_repository.path, outcome.commit) == source
    assert _branch_file(source_repository) == "one\n"


def test_newer_source_advances_branch_on_top_of_previous_render(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    first = _publish(source_repository, tmp_path, source_repository.commit({"fake_generator.py": "one\n"}), "one\n")
    newer = source_repository.commit({"fake_generator.py": "two\n"})

    outcome = _publish(source_repository, tmp_path, newer, "two\n")

    assert isinstance(first, Published)
    assert isinstance(outcome, Published)
    assert ref_oid(source_repository.origin, f"{_BRANCH}^") == first.commit
    assert _branch_file(source_repository) == "two\n"


def test_rerun_and_older_source_leave_branch_alone(source_repository: SourceRepository, tmp_path: Path) -> None:
    older = source_repository.commit({"fake_generator.py": "one\n"})
    newer = source_repository.commit({"fake_generator.py": "two\n"})
    published = _publish(source_repository, tmp_path, newer, "two\n")
    assert isinstance(published, Published)

    assert isinstance(_publish(source_repository, tmp_path, newer, "two\n"), Skipped)
    assert isinstance(_publish(source_repository, tmp_path, older, "one\n"), Skipped)
    assert ref_oid(source_repository.origin, _BRANCH) == published.commit


def test_source_off_the_rendered_line_is_rejected(source_repository: SourceRepository, tmp_path: Path) -> None:
    root = source_repository.commit({"fake_generator.py": "one\n"})
    _publish(source_repository, tmp_path, source_repository.commit({"fake_generator.py": "two\n"}), "two\n")
    git(source_repository.path, "checkout", "--quiet", "-b", "fake-side", root)
    side = source_repository.commit({"fake_generator.py": "side\n"})

    with pytest.raises(DivergedSourceError):
        _publish(source_repository, tmp_path, side, "side\n")


def test_hand_edit_blocks_publishing_until_replaced(source_repository: SourceRepository, tmp_path: Path) -> None:
    _publish(source_repository, tmp_path, source_repository.commit({"fake_generator.py": "one\n"}), "one\n")
    _push_to_branch(source_repository, tmp_path, "hand edit\n")
    newer = source_repository.commit({"fake_generator.py": "two\n"})

    with pytest.raises(HandEditedBranchError):
        _publish(source_repository, tmp_path, newer, "two\n")
    assert _branch_file(source_repository) == "hand edit\n"

    assert isinstance(_publish(source_repository, tmp_path, newer, "two\n", replace_hand_edit=True), Published)
    assert _branch_file(source_repository) == "two\n"


def _pin(tag: str, *, extra: str = "") -> str:
    return f'images:\n  - name: fake-image\n    newTag: {tag} # {{"$imagepolicy": "fake-ns:fake-image:tag"}}\n{extra}'


def _push_to_branch(repository: SourceRepository, tmp_path: Path, content: str) -> None:
    """Commit straight to the rendered branch, as the image automation or an operator does."""
    clone = tmp_path / "fake-branch-writer"
    git(tmp_path, "clone", "--quiet", "--branch", _BRANCH, str(repository.origin), str(clone))
    git(clone, "config", "user.name", "Fake Writer")
    git(clone, "config", "user.email", "writer@example.invalid")
    (clone / _MANIFEST).write_text(content)
    git(clone, "commit", "--quiet", "--all", "--message", "Fake branch commit")
    git(clone, "push", "--quiet", "origin", _BRANCH)


def test_render_keeps_the_pin_the_automation_wrote_on_the_branch(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    _publish(source_repository, tmp_path, source_repository.commit({"fake_generator.py": "one\n"}), _pin("fake-seed"))
    _push_to_branch(source_repository, tmp_path, _pin("fake-bumped"))
    newer = source_repository.commit({"fake_generator.py": "two\n"})

    outcome = _publish(source_repository, tmp_path, newer, _pin("fake-seed", extra="changed: true\n"), carry_pins=True)

    assert isinstance(outcome, Published)
    assert _branch_file(source_repository) == _pin("fake-bumped", extra="changed: true\n")


def test_pin_outside_the_automation_path_keeps_the_source_value(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    files = {_MANIFEST: _pin("fake-seed"), _PARKED: _pin("fake-parked")}
    first = source_repository.commit({"fake_generator.py": "one\n"})
    publish_branch(
        source_repository.path,
        remote="origin",
        branch=_BRANCH,
        tar_path=_write_tar(tmp_path / "fake-first.tar", files),
        source=first,
        replace_hand_edit=False,
        carry_pins_under=None,
        push_attempts=1,
    )
    _push_to_branch(source_repository, tmp_path, _pin("fake-bumped"))
    newer = source_repository.commit({"fake_generator.py": "two\n"})

    publish_branch(
        source_repository.path,
        remote="origin",
        branch=_BRANCH,
        tar_path=_write_tar(tmp_path / "fake-newer.tar", files),
        source=newer,
        replace_hand_edit=False,
        carry_pins_under=_PINNED_ROOT,
        push_attempts=1,
    )

    assert _branch_file(source_repository) == _pin("fake-bumped")
    assert git(source_repository.origin, "show", f"{_BRANCH}:{_PARKED}") == _pin("fake-parked")


def test_pin_new_to_the_branch_takes_the_source_value(source_repository: SourceRepository, tmp_path: Path) -> None:
    _publish(source_repository, tmp_path, source_repository.commit({"fake_generator.py": "one\n"}), "one\n")
    newer = source_repository.commit({"fake_generator.py": "two\n"})

    _publish(source_repository, tmp_path, newer, _pin("fake-seed"), carry_pins=True)

    assert _branch_file(source_repository) == _pin("fake-seed")


def test_missing_branch_is_not_created_from_seeds(source_repository: SourceRepository, tmp_path: Path) -> None:
    source = source_repository.commit({"fake_generator.py": "one\n"})

    with pytest.raises(MissingPinsError):
        _publish(source_repository, tmp_path, source, _pin("fake-seed"), carry_pins=True)

    assert not git(source_repository.origin, "branch", "--list", _BRANCH).strip()


def test_pin_bump_on_the_current_render_needs_no_new_render(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    source = source_repository.commit({"fake_generator.py": "one\n"})
    _publish(source_repository, tmp_path, source, _pin("fake-seed"))
    _push_to_branch(source_repository, tmp_path, _pin("fake-bumped"))

    assert isinstance(_publish(source_repository, tmp_path, source, _pin("fake-seed"), carry_pins=True), Skipped)
    assert _branch_file(source_repository) == _pin("fake-bumped")


def test_edit_beside_a_pin_bump_still_blocks_publishing(source_repository: SourceRepository, tmp_path: Path) -> None:
    _publish(source_repository, tmp_path, source_repository.commit({"fake_generator.py": "one\n"}), _pin("fake-seed"))
    _push_to_branch(source_repository, tmp_path, _pin("fake-bumped", extra="hand: edit\n"))
    newer = source_repository.commit({"fake_generator.py": "two\n"})

    with pytest.raises(HandEditedBranchError):
        _publish(source_repository, tmp_path, newer, _pin("fake-seed"), carry_pins=True)


def test_push_that_loses_to_a_concurrent_bump_is_decided_again(
    source_repository: SourceRepository, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    _publish(source_repository, tmp_path, source_repository.commit({"fake_generator.py": "one\n"}), _pin("fake-seed"))
    newer = source_repository.commit({"fake_generator.py": "two\n"})
    real_commit_tar = publish.commit_tar
    bumped = False

    def commit_then_lose_the_race(*args: Any, **kwargs: Any) -> str:
        # The automation pushes after the publisher read the tip and before it pushes.
        nonlocal bumped
        commit = real_commit_tar(*args, **kwargs)
        if not bumped:
            bumped = True
            _push_to_branch(source_repository, tmp_path, _pin("fake-bumped"))
        return commit

    monkeypatch.setattr(publish, "commit_tar", commit_then_lose_the_race)

    outcome = _publish(source_repository, tmp_path, newer, _pin("fake-seed", extra="changed: true\n"), carry_pins=True)

    assert isinstance(outcome, Published)
    assert _branch_file(source_repository) == _pin("fake-bumped", extra="changed: true\n")


def test_pull_request_branch_holds_head_render_over_base_render(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    base = source_repository.commit({"fake_generator.py": "one\n"})
    head = source_repository.commit({"fake_generator.py": "two\n"})
    _write_tar(tmp_path / f"rendered-{base}.tar", {_MANIFEST: "one\n", "cluster/k8s/fake-removed.yaml": "gone\n"})
    _write_tar(tmp_path / f"rendered-{head}.tar", {_MANIFEST: "one\ntwo\n"})

    render = publish_pull_request(source_repository.path, remote="origin", number=7, tar_dir=tmp_path, head_source=head)
    # A new push replaces the branch.
    assert (
        publish_pull_request(source_repository.path, remote="origin", number=7, tar_dir=tmp_path, head_source=head)
        == render
    )

    assert render.base_source == base
    assert ref_oid(source_repository.origin, "rendered-pr/7") == render.head_commit
    assert ref_oid(source_repository.origin, "rendered-pr/7^") == render.base_commit
    assert changed_files(source_repository.path, render.base_commit, render.head_commit) == [
        FileChange(path=_MANIFEST, added=1, deleted=0),
        FileChange(path="cluster/k8s/fake-removed.yaml", added=0, deleted=1),
    ]


def test_merge_commit_missing_from_the_clone_is_fetched(source_repository: SourceRepository, tmp_path: Path) -> None:
    base = source_repository.commit({"fake_generator.py": "one\n"})
    head = source_repository.commit({"fake_generator.py": "two\n"})
    git(source_repository.path, "push", "--quiet", "origin", f"{head}:refs/heads/fake-merge")
    # A clone of the base branch alone, as the publisher has for a fork's pull request.
    git(source_repository.path, "push", "--quiet", "origin", f"{base}:refs/heads/fake-base")
    clone = tmp_path / "base-clone"
    git(
        tmp_path,
        "clone",
        "--quiet",
        "--single-branch",
        "--branch",
        "fake-base",
        str(source_repository.origin),
        str(clone),
    )
    configure_git_author(clone)
    _write_tar(tmp_path / f"rendered-{base}.tar", {_MANIFEST: "one\n"})
    _write_tar(tmp_path / f"rendered-{head}.tar", {_MANIFEST: "two\n"})

    render = publish_pull_request(clone, remote="origin", number=8, tar_dir=tmp_path, head_source=head)

    assert ref_oid(source_repository.origin, "rendered-pr/8") == render.head_commit
    assert rendered_source(clone, render.head_commit) == head


@pytest.mark.parametrize("name", ["/fake-absolute.yaml", "cluster/../../fake-escape.yaml"])
def test_tar_path_outside_the_tree_is_rejected(source_repository: SourceRepository, tmp_path: Path, name: str) -> None:
    source = source_repository.commit({"fake_generator.py": "one\n"})

    with pytest.raises(ValueError, match="unsafe path"):
        commit_tar(
            source_repository.path,
            tar_path=_write_tar(tmp_path / "fake.tar", {name: "x\n"}),
            source=source,
            parents=[],
            pins=None,
        )


def test_committed_file_the_render_lacks_is_reported(source_repository: SourceRepository, tmp_path: Path) -> None:
    root = publish.FLUX_SOURCE_ROOTS[0]
    committed = {
        f"{root}/fake-app/fake-kept.yaml": "kept\n",
        f"{root}/fake-app/fake-unlisted.yaml": "unlisted\n",
        # Bazel packaging, which the render leaves out.
        f"{root}/fake-app/BUILD.bazel": "fake\n",
        "fake-outside-the-roots.yaml": "outside\n",
    }
    source = source_repository.commit(committed)
    rendered = commit_tar(
        source_repository.path,
        tar_path=_write_tar(
            tmp_path / "fake.tar",
            {
                f"{root}/fake-app/fake-kept.yaml": "kept\n",
                # Generated output that is not committed.
                f"{root}/fake-app/fake-generated.k8s.yaml": "generated\n",
            },
        ),
        source=source,
        parents=[],
        pins=None,
    )

    assert changed_committed_files(source_repository.path, source=source, rendered=rendered) == [
        f"{root}/fake-app/fake-unlisted.yaml"
    ]


def test_comment_links_the_compare_view_of_the_two_renders() -> None:
    body = render_comment(
        repository="fake-owner/fake-repo",
        render=PullRequestRender(
            base_source="c" * 40, base_commit="b" * 40, head_source="d" * 40, head_commit="a" * 40
        ),
        changes=[FileChange(path=_MANIFEST, added=1, deleted=0)],
        diff="+two\n",
        committed_differences=[],
    )

    assert body.startswith(COMMENT_MARKER)
    assert f"https://github.com/fake-owner/fake-repo/compare/{'b' * 40}...{'a' * 40}" in body


if __name__ == "__main__":
    pytest_bazel.main()
