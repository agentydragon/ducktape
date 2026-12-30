"""Render the tree Flux reads, on the BuildBuddy runner, and upload it as a tar.

Runs as plain `python3 -m cluster.rendered.render` from the runner's checkout, so it
uses only the standard library. Each rendered commit becomes `rendered-<sha>.tar` in
`$BUILDBUDDY_ARTIFACTS_DIRECTORY`; `publish.py` commits those tars on the GitHub runner.
"""

import argparse
import os
import shutil
import subprocess
import tarfile
import tempfile
from pathlib import Path

from cluster.cdk8s.manifest_roots import FLUX_SOURCE_ROOTS, GENERATED_ROOT

_SYNTHESIZED_TARGET = "//cluster/cdk8s:synthesized_manifests"
_SYNTHESIZED_OUTPUT = "cluster/cdk8s/synthesized_manifests"


def _git(checkout: Path, *args: str) -> str:
    return subprocess.run(["git", "-C", str(checkout), *args], check=True, capture_output=True, text=True).stdout


def _is_generated(path: str) -> bool:
    """Whether the generator owns a tracked path, so its committed copy is not an input.

    A generated `kustomization.yaml` beside hand-written files has no distinguishing name;
    the synthesized copy overwrites it.
    """
    return path.startswith(f"{GENERATED_ROOT}/") or path.endswith(".k8s.yaml")


def hand_written_files(checkout: Path) -> list[str]:
    tracked = _git(checkout, "ls-files", "-z", "--", *FLUX_SOURCE_ROOTS).split("\0")
    return [path for path in tracked if path and not _is_generated(path)]


def assemble_tree(*, checkout: Path, synthesized: Path, destination: Path) -> None:
    """Write the hand-written files under the Flux source roots, then the synthesized ones."""
    for path in hand_written_files(checkout):
        target = destination / path
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(checkout / path, target, follow_symlinks=False)
    for source in sorted(synthesized.rglob("*")):
        if source.is_dir():
            continue
        target = destination / source.relative_to(synthesized)
        target.parent.mkdir(parents=True, exist_ok=True)
        # Contents only: Bazel marks every output executable, and no generated file is.
        target.unlink(missing_ok=True)
        shutil.copyfile(source, target)


def _normalized(info: tarfile.TarInfo) -> tarfile.TarInfo:
    info.mtime = 0
    info.uid = info.gid = 0
    info.uname = info.gname = ""
    return info


def write_tar(tree: Path, tar_path: Path) -> None:
    with tarfile.open(tar_path, "w") as tar:
        for path in sorted(tree.rglob("*")):
            if not path.is_dir() or path.is_symlink():
                tar.add(path, arcname=path.relative_to(tree).as_posix(), recursive=False, filter=_normalized)


def synthesize(checkout: Path) -> Path:
    """Build the generator's output tree for the checked-out commit and return its directory."""
    flags = [
        "--config=rbe",
        "--config=ci",
        "--remote_default_exec_properties=container-image=docker://" + os.environ["RBE_CONTAINER_IMAGE"],
    ]
    # The default minimal download leaves the tree on the remote cache only.
    subprocess.run(
        ["bazelisk", "build", *flags, "--remote_download_outputs=toplevel", _SYNTHESIZED_TARGET],
        cwd=checkout,
        check=True,
    )
    bazel_bin = subprocess.run(
        ["bazelisk", "info", *flags, "bazel-bin"], cwd=checkout, check=True, capture_output=True, text=True
    ).stdout.strip()
    return Path(bazel_bin) / _SYNTHESIZED_OUTPUT


def render_commit(checkout: Path, commit: str, artifacts: Path) -> None:
    _git(checkout, "checkout", "--quiet", "--detach", commit)
    with tempfile.TemporaryDirectory() as temp_dir:
        tree = Path(temp_dir)
        assemble_tree(checkout=checkout, synthesized=synthesize(checkout), destination=tree)
        write_tar(tree, artifacts / f"rendered-{commit}.tar")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--with-first-parent",
        action="store_true",
        help="Also render HEAD's first parent: the base of a pull request's merge commit.",
    )
    args = parser.parse_args()

    checkout = Path.cwd()
    artifacts = Path(os.environ["BUILDBUDDY_ARTIFACTS_DIRECTORY"])
    artifacts.mkdir(parents=True, exist_ok=True)
    head = _git(checkout, "rev-parse", "HEAD").strip()
    commits = [head]
    if args.with_first_parent:
        # The runner's clone is shallow. Render the parent first so the checkout ends on HEAD.
        _git(checkout, "fetch", "--quiet", "--depth=2", "--no-tags", "origin", head)
        commits.insert(0, _git(checkout, "rev-parse", f"{head}^1").strip())
    for commit in commits:
        render_commit(checkout, commit, artifacts)


if __name__ == "__main__":
    main()
