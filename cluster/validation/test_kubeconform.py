"""Schema-validate the manifests Flux reads with kubeconform, against pinned schemas."""

from __future__ import annotations

import os
import subprocess
import textwrap
from pathlib import Path

import pytest
import pytest_bazel
import yaml
from python.runfiles import Runfiles

from cluster.validation.kubeconform_schemas import CORE_LOCATION, CRD_LOCATION, write_schemas

# Kustomize's own input files, which it consumes and never sends to the cluster.
_KUSTOMIZE_CONFIG = ("kustomize.config.k8s.io/v1beta1/Kustomization", "kustomize.config.k8s.io/v1alpha1/Component")


class _AnyTagLoader(yaml.SafeLoader):
    """Loads application YAML with its own tags (Authentik blueprints' `!Find`) as plain data."""


def _construct_untyped(loader: yaml.SafeLoader, _suffix: str, node: yaml.Node) -> object:
    if isinstance(node, yaml.MappingNode):
        return loader.construct_mapping(node)
    if isinstance(node, yaml.SequenceNode):
        return loader.construct_sequence(node)
    assert isinstance(node, yaml.ScalarNode)
    return loader.construct_scalar(node)


_AnyTagLoader.add_multi_constructor("!", _construct_untyped)


def _is_manifest(path: Path) -> bool:
    """Whether a YAML file holds a Kubernetes object: a document with `apiVersion` and `kind`.
    Other YAML under the Flux source roots is application configuration."""
    return any(
        isinstance(document, dict) and "apiVersion" in document and "kind" in document
        for document in yaml.load_all(path.read_text(), Loader=_AnyTagLoader)
    )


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
        "-skip",
        ",".join(_KUSTOMIZE_CONFIG),
    ]


def test_manifests_match_their_schemas(rendered_tree: Path, kubeconform: list[str | Path]) -> None:
    manifests = sorted(
        path
        for pattern in ("*.yaml", "*.yml")
        for path in rendered_tree.rglob(pattern)
        if path.is_file() and _is_manifest(path)
    )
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
