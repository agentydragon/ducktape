"""Schema-validate the generator's output with kubeconform, against pinned schemas."""

from __future__ import annotations

import os
import subprocess
import textwrap
from pathlib import Path

import pytest
import pytest_bazel
from python.runfiles import Runfiles

from cluster.validation.kubeconform_schemas import CORE_LOCATION, CRD_LOCATION, write_schemas


@pytest.fixture(scope="module")
def kubeconform(runfiles: Runfiles, tmp_path_factory: pytest.TempPathFactory) -> list[str | Path]:
    """The kubeconform command line up to the files. It has no remote schema location and does
    not ignore missing schemas: a kind without a pinned schema fails."""
    schemas = tmp_path_factory.mktemp("schemas")
    write_schemas(
        schemas,
        core_definitions=Path(str(runfiles.Rlocation(os.environ["CORE_DEFINITIONS_RLOCATION"]))),
        crds=[Path(str(runfiles.Rlocation(path))) for path in os.environ["CRD_RLOCATIONS"].split()],
    )
    return [
        runfiles.root() / "multitool/tools/kubeconform/kubeconform",
        "-schema-location",
        f"{schemas}/{CORE_LOCATION}",
        "-schema-location",
        f"{schemas}/{CRD_LOCATION}",
    ]


def test_generated_manifests_match_their_schemas(rendered_tree: Path, kubeconform: list[str | Path]) -> None:
    manifests = sorted(rendered_tree.rglob("*.k8s.yaml"))
    assert manifests
    result = subprocess.run(
        [*kubeconform, *manifests], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, check=False
    )
    assert result.returncode == 0, result.stdout


@pytest.mark.parametrize(
    "manifest",
    [
        pytest.param(
            """\
            apiVersion: apps/v1
            kind: Deployment
            metadata:
              name: fake-deployment
            spec:
              replicas: fake-not-a-number
            """,
            id="built-in kind",
        ),
        pytest.param(
            """\
            apiVersion: kustomize.toolkit.fluxcd.io/v1
            kind: Kustomization
            metadata:
              name: fake-kustomization
            spec:
              prune: fake-not-a-boolean
            """,
            id="custom resource",
        ),
        pytest.param(
            """\
            apiVersion: fake.example.invalid/v1
            kind: FakeKindWithoutSchema
            metadata:
              name: fake
            """,
            id="kind without a schema",
        ),
    ],
)
def test_invalid_manifest_is_rejected(manifest: str, kubeconform: list[str | Path], tmp_path: Path) -> None:
    path = tmp_path / "fake.yaml"
    path.write_text(textwrap.dedent(manifest))

    assert subprocess.run([*kubeconform, path], check=False).returncode != 0


if __name__ == "__main__":
    pytest_bazel.main()
