"""The YAML whose image tags Flux image automation sets on the `rendered` branch
(cluster/rendered/README.md § Image pins).

Synthesis drops comments, so the generated manifests carry the placeholder tag `unset`, and the
files written here override it. Each pinned value has a `$imagepolicy` marker naming its
ImagePolicy. The publisher carries the value the branch already holds. A new pin starts as
`SEED_TAG` until the automation's first pass.
"""

from __future__ import annotations

import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from cdk8s import Yaml
from pydantic import BaseModel

from cluster.cdk8s.gitlab.image_automation import GITLAB_REGISTRY, NAMESPACE, package_name

# Not the manifests' `unset`, so a pin that never reaches its image is distinguishable.
SEED_TAG = "unpinned"
# The transformer configuration has no `.yaml` suffix because it is not a Kubernetes manifest.
_TRANSFORMER_CONFIG = "kustomizeconfig"
_PIN = re.compile(r"image-pin/(?P<reference>\S+)$", re.MULTILINE)


class ImageField(BaseModel):
    """A field in a custom resource or ConfigMap that kustomize's `images:` does not reach by default."""

    path: str
    kind: str
    group: str | None = None
    version: str | None = None


CONTAINER_DISK = ImageField(kind="VirtualMachine", path="spec/template/spec/volumes[]/containerDisk/image")
CROSSPLANE_PACKAGE = ImageField(group="pkg.crossplane.io", version="v1", kind="Provider", path="spec/package")


@dataclass(frozen=True)
class TagVariable:
    """A Deployment container's environment variable that receives that container's own image tag."""

    deployment: str
    container: str
    name: str

    def replacement(self) -> dict[str, Any]:
        container = f"spec.template.spec.containers.[name={self.container}]"
        return {
            "source": {
                "kind": "Deployment",
                "name": self.deployment,
                "fieldPath": f"{container}.image",
                "options": {"delimiter": ":", "index": 1},
            },
            "targets": [
                {
                    "select": {"kind": "Deployment", "name": self.deployment},
                    "fieldPaths": [f"{container}.env.[name={self.name}].value"],
                }
            ],
        }


def tag(policy: str) -> str:
    """A value for `write_yaml`: the tag that the ImagePolicy `policy` selects."""
    return f"image-pin/{NAMESPACE}:{policy}:tag"


def write_yaml(path: Path, document: Mapping[str, Any]) -> None:
    """Write `document` with each `tag()` value as a pin line."""
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(
        _PIN.sub(lambda pin: f'{SEED_TAG} # {{"$imagepolicy": "{pin["reference"]}"}}', Yaml.format_objects([document]))
    )


def write_component(
    root: Path,
    directory: str,
    *policies: str,
    image_fields: Sequence[ImageField] = (),
    tag_variable: TagVariable | None = None,
) -> None:
    """Write the Kustomize Component in `directory` that pins the GitLab image of each of `policies`,
    named as in `gitlab/image_automation.py`."""
    component: dict[str, Any] = {
        "apiVersion": "kustomize.config.k8s.io/v1alpha1",
        "kind": "Component",
        "images": [{"name": f"{GITLAB_REGISTRY}/{package_name(policy)}", "newTag": tag(policy)} for policy in policies],
    }
    if image_fields:
        component["configurations"] = [_TRANSFORMER_CONFIG]
    if tag_variable is not None:
        # `images` runs before `replacements` within a Component, so the variable gets the pinned tag.
        component["replacements"] = [tag_variable.replacement()]
    write_yaml(root / directory / "kustomization.yaml", component)
    if image_fields:
        (root / directory / _TRANSFORMER_CONFIG).write_text(
            Yaml.format_objects([{"images": [field.model_dump(exclude_none=True) for field in image_fields]}])
        )
