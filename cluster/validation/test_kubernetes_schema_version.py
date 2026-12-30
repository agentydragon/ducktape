"""The built-in kind schemas kubeconform uses are those of the Kubernetes version the cluster runs."""

from __future__ import annotations

import os
import re
from pathlib import Path

import pygohcl
import pytest_bazel
from more_itertools import one
from python.runfiles import Runfiles


def test_schema_pin_is_the_cluster_kubernetes_version(runfiles: Runfiles) -> None:
    def read(variable: str) -> str:
        return Path(str(runfiles.Rlocation(os.environ[variable]))).read_text()

    cluster = pygohcl.loads(read("TERRAFORM_VARIABLES_RLOCATION"))["variable"]["kubernetes_version"]["default"]
    pinned = one(
        re.findall(
            r"yannh/kubernetes-json-schema/[0-9a-f]+/v([^/]+)/_definitions\.json", read("ARTIFACT_PINS_RLOCATION")
        )
    )

    assert pinned == cluster


if __name__ == "__main__":
    pytest_bazel.main()
