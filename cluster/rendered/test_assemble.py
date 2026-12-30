import tarfile
from pathlib import Path

import pytest
import pytest_bazel

from cluster.rendered.assemble import tree_files, write_tar

_GENERATED = "cluster/generated/fake-app/fake-app.k8s.yaml"
_HAND_WRITTEN = "secrets/fake-secret.yaml"


def _write_files(root: Path, files: dict[str, str]) -> dict[str, Path]:
    written = {}
    for name, content in files.items():
        written[name] = root / name
        written[name].parent.mkdir(parents=True, exist_ok=True)
        written[name].write_text(content)
    return written


def test_tar_holds_generated_and_hand_written_files_at_their_paths(tmp_path: Path) -> None:
    _write_files(tmp_path / "synthesized", {_GENERATED: "generated\n"})
    hand_written = _write_files(tmp_path / "hand-written", {_HAND_WRITTEN: "hand-written\n"})
    tar_path = tmp_path / "rendered.tar"

    write_tar(tree_files(hand_written=hand_written, synthesized=tmp_path / "synthesized"), tar_path)

    with tarfile.open(tar_path) as tar:
        contents = {member.name: tar.extractfile(member).read().decode() for member in tar}  # type: ignore[union-attr]
    assert contents == {_GENERATED: "generated\n", _HAND_WRITTEN: "hand-written\n"}


def test_file_with_two_sources_is_rejected(tmp_path: Path) -> None:
    _write_files(tmp_path / "synthesized", {_GENERATED: "generated\n"})
    hand_written = _write_files(tmp_path / "hand-written", {_GENERATED: "hand-written\n"})

    with pytest.raises(ValueError, match="both generated and hand-written"):
        tree_files(hand_written=hand_written, synthesized=tmp_path / "synthesized")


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
