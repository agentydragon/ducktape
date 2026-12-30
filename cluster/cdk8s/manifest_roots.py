"""The repo-relative trees local Flux Kustomization directories live in.

A directory every file of which the cluster generator writes lives under `GENERATED_ROOT`,
which is not committed (cluster/rendered/README.md). A directory with a
hand-written file committed in place (a SOPS secret, an `image-pins` component, a
hand-written `kustomization.yaml`) lives under `HAND_WRITTEN_ROOT`, generated files beside it.
So does one whose inputs have moved beside their generator (`generation.copy_source_file`):
its output path stays, so Flux's `spec.path` does not change. A Kustomization's
directory is never split across the two; one whose only hand-written file would be its
`image-pins` Component lives under `GENERATED_ROOT` and includes the Component, a directory
of its own under `HAND_WRITTEN_ROOT`, across the roots (cluster/docs/cdk8s_remainder.md
§ Mixed-directory layout).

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
# Every directory Flux reads from this repository: the `ducktape` GitRepository's sparse
# checkout (ducktape_flux.py) and the contents of the rendered tree (cluster/rendered).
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
