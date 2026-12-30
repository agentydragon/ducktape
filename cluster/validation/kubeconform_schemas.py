"""Kubeconform schemas built from pinned inputs, so validation needs no network."""

from __future__ import annotations

import json
import shutil
from collections.abc import Iterable
from pathlib import Path

import yaml

# Kubeconform fills these in per resource. A kind missing from the first falls through to the second.
CORE_LOCATION = "core/{{.ResourceKind}}{{.KindSuffix}}.json"
CRD_LOCATION = "crd/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json"


def write_schemas(root: Path, *, core_definitions: Path, crds: Iterable[Path]) -> None:
    """Write schemas under `root` at the paths `CORE_LOCATION` and `CRD_LOCATION` name.

    `core_definitions` is the `_definitions.json` of a Kubernetes release; `crds` are files of
    `CustomResourceDefinition` documents, each version of which becomes one schema.
    """
    core = root / "core"
    core.mkdir(parents=True)
    shutil.copyfile(core_definitions, core / "_definitions.json")
    for name, definition in json.loads(core_definitions.read_text())["definitions"].items():
        for gvk in definition.get("x-kubernetes-group-version-kind", []):
            # Kubeconform's KindSuffix: the group's first segment, absent for the core group.
            group = gvk["group"].split(".")[0]
            suffix = f"-{group}-{gvk['version']}" if group else f"-{gvk['version']}"
            (core / f"{gvk['kind'].lower()}{suffix}.json").write_text(
                json.dumps({"$ref": f"_definitions.json#/definitions/{name}"})
            )

    for crd_file in crds:
        for document in yaml.safe_load_all(crd_file.read_text()):
            if not document or document.get("kind") != "CustomResourceDefinition":
                continue
            spec = document["spec"]
            directory = root / "crd" / spec["group"]
            directory.mkdir(parents=True, exist_ok=True)
            for version in spec["versions"]:
                (directory / f"{spec['names']['kind'].lower()}_{version['name']}.json").write_text(
                    json.dumps(version["schema"]["openAPIV3Schema"])
                )
