"""The repo-relative trees local Flux Kustomization directories live in.

The generator writes both roots; neither is committed (cluster/rendered/README.md). New directories
go in `GENERATED_ROOT`. `cluster/k8s` has a constant for each thing that keeps it there. A directory
under `GENERATED_ROOT` includes its image-pin Component across the roots
(cluster/docs/cdk8s_remainder.md § Mixed-directory layout). Otherwise a Kustomization's directory is
never split across the two.

Dependency-free so `cluster/validation` can walk both without loading cdk8s.
"""

from collections.abc import Iterator
from pathlib import Path

GENERATED_ROOT = "cluster/generated"
# Every image-pin Component (image_pins.py): Flux image automation writes only under this path.
IMAGE_PINS_ROOT = "cluster/k8s"
# What the bootstrap `flux-system` Kustomization applies; its `spec.path` is in flux_bootstrap/gotk-sync.yaml.
FLUX_ROOT = "cluster/k8s/flux"
# Kustomization directories from before `GENERATED_ROOT`. They stay because moving one changes a
# live `spec.path`.
LEGACY_ROOT = "cluster/k8s"
MANIFEST_ROOTS = (LEGACY_ROOT, GENERATED_ROOT)
# Decommissioned or indefinitely suspended third-party apps, kept for manual revival
# (`cluster/AGENTS.md` § Parked). Not a manifest root: Flux applies nothing here.
PARKED_ROOT = "cluster/parked"
TF_GITOPS_ROOT = "tf/gitops"  # tofu-controller Terraform modules (terraform.py)


def manifest_files(repo_root: Path) -> Iterator[Path]:
    """YAML files and extensionless Kustomize entry points under the Flux manifest roots."""
    for root in MANIFEST_ROOTS:
        for path in (repo_root / root).rglob("*"):
            if (path.suffix in {".yaml", ".yml"} or path.name == "Kustomization") and path.is_file():
                yield path
