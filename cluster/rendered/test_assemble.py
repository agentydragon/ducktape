import tarfile
from pathlib import Path

import pytest_bazel

from cluster.rendered.assemble import tree_files, write_tar
from cluster.rendered.conftest import FAKE_COMMITTER, SourceRepository
from cluster.rendered.publish import commit_tar, differing_roots
from testing.git_repo import git

_GENERATED = "cluster/generated/fake-app/fake-app.k8s.yaml"
_GENERATED_KUSTOMIZATION = "cluster/k8s/fake-mixed/kustomization.yaml"
_HAND_WRITTEN = "cluster/k8s/fake-mixed/fake-secret.sops.yaml"
_SCRIPT = "props/deploy/fake-entrypoint.sh"


def _write_files(root: Path, files: dict[str, str]) -> dict[str, Path]:
    written = {}
    for name, content in files.items():
        written[name] = root / name
        written[name].parent.mkdir(parents=True, exist_ok=True)
        written[name].write_text(content)
    return written


def _render(tmp_path: Path, *, hand_written: dict[str, str], synthesized: dict[str, str]) -> Path:
    """Assemble a tar the way `//cluster/rendered:tree` does."""
    _write_files(tmp_path / "synthesized", synthesized)
    tar_path = tmp_path / "rendered.tar"
    write_tar(
        tree_files(
            hand_written=_write_files(tmp_path / "hand-written", hand_written), synthesized=tmp_path / "synthesized"
        ),
        tar_path,
    )
    return tar_path


def test_synthesized_file_replaces_its_committed_copy(tmp_path: Path) -> None:
    tar_path = _render(
        tmp_path,
        hand_written={_HAND_WRITTEN: "hand-written\n", _GENERATED_KUSTOMIZATION: "stale\n"},
        synthesized={_GENERATED: "generated\n", _GENERATED_KUSTOMIZATION: "fresh\n"},
    )

    with tarfile.open(tar_path) as tar:
        contents = {member.name: tar.extractfile(member).read().decode() for member in tar}  # type: ignore[union-attr]
    assert contents == {_HAND_WRITTEN: "hand-written\n", _GENERATED: "generated\n", _GENERATED_KUSTOMIZATION: "fresh\n"}


def test_render_of_up_to_date_commit_matches_committed_trees(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    hand_written = {_HAND_WRITTEN: "hand-written\n", _SCRIPT: "#!/bin/sh\n"}
    synthesized = {_GENERATED: "generated\n", _GENERATED_KUSTOMIZATION: "generated beside hand-written\n"}
    (source_repository.path / _SCRIPT).parent.mkdir(parents=True)
    (source_repository.path / _SCRIPT).touch(mode=0o755)
    source = source_repository.commit(hand_written | synthesized)

    rendered = commit_tar(
        source_repository.path,
        tar_path=_render(tmp_path, hand_written=hand_written, synthesized=synthesized),
        source=source,
        parents=[],
        pins=None,
        committer=FAKE_COMMITTER,
    )

    # Equal trees include the script's executable bit, which the tar does not carry.
    assert differing_roots(source_repository.path, source=source, rendered=rendered) == []
    assert git(source_repository.path, "ls-tree", rendered, _SCRIPT).split()[0] == "100755"


def test_stale_committed_manifest_is_reported_under_its_root(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    source = source_repository.commit({_HAND_WRITTEN: "hand-written\n", _GENERATED: "stale generated\n"})

    rendered = commit_tar(
        source_repository.path,
        tar_path=_render(
            tmp_path, hand_written={_HAND_WRITTEN: "hand-written\n"}, synthesized={_GENERATED: "fresh generated\n"}
        ),
        source=source,
        parents=[],
        pins=None,
        committer=FAKE_COMMITTER,
    )

    assert differing_roots(source_repository.path, source=source, rendered=rendered) == ["cluster/generated"]


def test_tar_depends_only_on_names_and_contents(tmp_path: Path) -> None:
    files = _write_files(tmp_path / "tree", {_HAND_WRITTEN: "fake\n"})
    first, second = tmp_path / "first.tar", tmp_path / "second.tar"

    write_tar(files, first)
    files[_HAND_WRITTEN].touch()
    files[_HAND_WRITTEN].chmod(0o755)
    write_tar(files, second)

    assert first.read_bytes() == second.read_bytes()


if __name__ == "__main__":
    pytest_bazel.main()
