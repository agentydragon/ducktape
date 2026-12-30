"""Shared fixtures for cluster validation tests."""

from __future__ import annotations

import tarfile
from pathlib import Path

import pytest
from python.runfiles import Runfiles


@pytest.fixture(scope="session")
def rendered_tree(tmp_path_factory: pytest.TempPathFactory) -> Path:
    """The tree Flux deploys (`//cluster/rendered:tree`), unpacked at its repository-relative
    paths: the hand-written files under the Flux source roots with the generator's output."""
    root = tmp_path_factory.mktemp("rendered-tree")
    with tarfile.open(str(Runfiles.CreateOrRaise().root() / "ducktape/cluster/rendered/tree.tar")) as tar:
        tar.extractall(root, filter="data")
    return root


@pytest.fixture(scope="session")
def k8s_dir(rendered_tree: Path) -> Path:
    return rendered_tree / "cluster/k8s"
