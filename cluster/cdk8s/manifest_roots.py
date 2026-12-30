"""The repo-relative trees local Flux Kustomization directories live in.

A directory every file of which the cluster generator writes lives under `GENERATED_ROOT`,
which is not committed (cluster/rendered/README.md). `HAND_WRITTEN_ROOT` holds Flux's own
hand-written bootstrap manifests, and the output of directories that once had a hand-written
file: their path stays, so Flux's `spec.path` does not change. It also holds every
`image-pins` Component (image_pins.py), because Flux image automation writes only there. A
directory under `GENERATED_ROOT` includes its Component across the roots
(cluster/docs/cdk8s_remainder.md § Mixed-directory layout). A Kustomization's directory is
never split across the two.

Dependency-free so `cluster/validation` can walk both without loading cdk8s.
"""

from collections.abc import Iterator
from pathlib import Path

GENERATED_ROOT = "cluster/generated"
HAND_WRITTEN_ROOT = "cluster/k8s"
MANIFEST_ROOTS = (HAND_WRITTEN_ROOT, GENERATED_ROOT)
# Decommissioned or indefinitely suspended third-party apps, kept for manual revival
# (`cluster/AGENTS.md` § Parked). Not a manifest root: Flux applies nothing here.
PARKED_ROOT = "cluster/parked"
TF_GITOPS_ROOT = "tf/gitops"  # tofu-controller Terraform modules (terraform.py)
# The contents of the rendered tree (cluster/rendered), which the Flux sources check out whole.
FLUX_SOURCE_ROOTS = (
    HAND_WRITTEN_ROOT,
    GENERATED_ROOT,
    PARKED_ROOT,
    # The encrypted shared-credential subtree. ai-session-archive's ArtifactGenerator copies
    # only session-backup.yaml from it; without this root that exact-file copy fails.
    "secrets/shared",
    "props/deploy",
    TF_GITOPS_ROOT,
)


def manifest_files(repo_root: Path) -> Iterator[Path]:
    """YAML files and extensionless Kustomize entry points under the Flux manifest roots."""
    for root in MANIFEST_ROOTS:
        for path in (repo_root / root).rglob("*"):
            if (path.suffix in {".yaml", ".yml"} or path.name == "Kustomization") and path.is_file():
                yield path
