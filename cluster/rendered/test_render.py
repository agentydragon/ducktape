import stat
import tarfile
from pathlib import Path

import pytest_bazel

from cluster.rendered.conftest import SourceRepository
from cluster.rendered.publish import commit_tar, differing_roots
from cluster.rendered.render import assemble_tree, write_tar
from testing.git_repo import git

_GENERATED = "cluster/generated/fake-app/fake-app.k8s.yaml"
_GENERATED_BESIDE_HAND_WRITTEN = "cluster/k8s/fake-mixed/fake-mixed.k8s.yaml"
_HAND_WRITTEN = "cluster/k8s/fake-mixed/fake-secret.sops.yaml"
_SCRIPT = "props/deploy/fake-entrypoint.sh"


def _write_synthesized(root: Path, files: dict[str, str]) -> Path:
    for name, content in files.items():
        target = root / name
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(content)
        # Bazel marks its outputs executable.
        target.chmod(0o555)
    return root


def test_assembled_tree_holds_hand_written_and_synthesized_files(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    source_repository.commit(
        {
            _HAND_WRITTEN: "hand-written\n",
            _GENERATED: "stale generated\n",
            # Committed, but no longer written by the generator.
            "cluster/generated/fake-removed/fake-removed.k8s.yaml": "removed\n",
            "cluster/cdk8s/fake_generator.py": "outside the Flux source roots\n",
        }
    )
    synthesized = _write_synthesized(tmp_path / "synthesized", {_GENERATED: "fresh generated\n"})
    tree = tmp_path / "tree"

    assemble_tree(checkout=source_repository.path, synthesized=synthesized, destination=tree)

    assert {path.relative_to(tree).as_posix(): path.read_text() for path in tree.rglob("*") if path.is_file()} == {
        _HAND_WRITTEN: "hand-written\n",
        _GENERATED: "fresh generated\n",
    }


def test_render_of_up_to_date_commit_matches_committed_trees(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    files = {
        _HAND_WRITTEN: "hand-written\n",
        _GENERATED: "generated\n",
        _GENERATED_BESIDE_HAND_WRITTEN: "generated beside hand-written\n",
        _SCRIPT: "#!/bin/sh\n",
    }
    (source_repository.path / _SCRIPT).parent.mkdir(parents=True)
    (source_repository.path / _SCRIPT).touch(mode=0o755)
    source = source_repository.commit(files)
    synthesized = _write_synthesized(
        tmp_path / "synthesized", {name: files[name] for name in (_GENERATED, _GENERATED_BESIDE_HAND_WRITTEN)}
    )
    tree = tmp_path / "tree"
    assemble_tree(checkout=source_repository.path, synthesized=synthesized, destination=tree)
    tar_path = tmp_path / "rendered.tar"
    write_tar(tree, tar_path)

    rendered = commit_tar(source_repository.path, tar_path=tar_path, source=source, parents=[], pins=None)

    assert differing_roots(source_repository.path, source=source, rendered=rendered) == []
    assert stat.S_IMODE((tree / _GENERATED).stat().st_mode) & 0o111 == 0
    assert git(source_repository.path, "ls-tree", rendered, _SCRIPT).split()[0] == "100755"


def test_stale_committed_manifest_is_reported_under_its_root(
    source_repository: SourceRepository, tmp_path: Path
) -> None:
    source = source_repository.commit({_HAND_WRITTEN: "hand-written\n", _GENERATED: "stale generated\n"})
    synthesized = _write_synthesized(tmp_path / "synthesized", {_GENERATED: "fresh generated\n"})
    tree = tmp_path / "tree"
    assemble_tree(checkout=source_repository.path, synthesized=synthesized, destination=tree)
    tar_path = tmp_path / "rendered.tar"
    write_tar(tree, tar_path)

    rendered = commit_tar(source_repository.path, tar_path=tar_path, source=source, parents=[], pins=None)

    assert differing_roots(source_repository.path, source=source, rendered=rendered) == ["cluster/generated"]


def test_tar_is_reproducible(tmp_path: Path) -> None:
    tree = tmp_path / "tree"
    (tree / "cluster/k8s").mkdir(parents=True)
    (tree / "cluster/k8s/fake.yaml").write_text("fake\n")
    first, second = tmp_path / "first.tar", tmp_path / "second.tar"

    write_tar(tree, first)
    (tree / "cluster/k8s/fake.yaml").touch()
    write_tar(tree, second)

    assert first.read_bytes() == second.read_bytes()
    with tarfile.open(first) as tar:
        assert tar.getnames() == ["cluster/k8s/fake.yaml"]


if __name__ == "__main__":
    pytest_bazel.main()
