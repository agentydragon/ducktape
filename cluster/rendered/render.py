"""Render the tree Flux reads, on the BuildBuddy runner, and upload it as a tar.

Runs as plain `python3 -m cluster.rendered.render` from the runner's checkout, so it
uses only the standard library. Each rendered commit becomes `rendered-<sha>.tar` in
`$BUILDBUDDY_ARTIFACTS_DIRECTORY`; `publish.py` commits those tars on the GitHub runner.
"""

import argparse
import os
import shutil
import subprocess
from pathlib import Path

_TREE_TARGET = "//cluster/rendered:tree"
_TREE_OUTPUT = "cluster/rendered/tree.tar"


def _git(checkout: Path, *args: str) -> str:
    return subprocess.run(["git", "-C", str(checkout), *args], check=True, capture_output=True, text=True).stdout


def build_tree(checkout: Path) -> Path:
    """Build the rendered tree of the checked-out commit and return its tar."""
    flags = [
        "--config=rbe",
        "--config=ci",
        "--remote_default_exec_properties=container-image=docker://" + os.environ["RBE_CONTAINER_IMAGE"],
    ]
    # The default minimal download leaves the tar on the remote cache only.
    subprocess.run(
        ["bazelisk", "build", *flags, "--remote_download_outputs=toplevel", _TREE_TARGET], cwd=checkout, check=True
    )
    bazel_bin = subprocess.run(
        ["bazelisk", "info", *flags, "bazel-bin"], cwd=checkout, check=True, capture_output=True, text=True
    ).stdout.strip()
    return Path(bazel_bin) / _TREE_OUTPUT


def render_commit(checkout: Path, commit: str, artifacts: Path) -> None:
    _git(checkout, "checkout", "--quiet", "--detach", commit)
    shutil.copyfile(build_tree(checkout), artifacts / f"rendered-{commit}.tar")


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
