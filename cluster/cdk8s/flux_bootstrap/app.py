"""The directory the bootstrap `flux-system` Kustomization applies (`gotk-sync.yaml`): Flux itself,
the generated Kustomization graph, and the sources that graph reads.

The YAML here is hand-written because OpenTofu also applies `gotk-*.yaml` from the checkout to an
empty cluster (cluster/terraform/main/flux.tf), before Flux can read the rendered branch.
"""

from pathlib import Path

from cluster.cdk8s import ducktape_flux, flux_sources
from cluster.cdk8s.flux import write_kustomization
from cluster.cdk8s.generation import copy_source_file, manifest_file
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT

OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/flux"
_FLUX_DIR = "flux-system"


def write_manifests(root: Path) -> None:
    for name in (
        "ducktape-automation-github-app.sops.yaml",
        "gotk-components.yaml",
        "gotk-sync.yaml",
        "kustomization.yaml",
    ):
        copy_source_file(root, f"{OUTPUT_DIR}/{_FLUX_DIR}", f"cluster/cdk8s/flux_bootstrap/{name}")
    write_kustomization(
        root / OUTPUT_DIR,
        resources=[
            "kustomizations.k8s.yaml",
            f"{_FLUX_DIR}/",
            *(
                f"{Path(directory).relative_to(OUTPUT_DIR)}/{manifest_file(directory)}"
                for directory in (ducktape_flux.OUTPUT_DIR, flux_sources.OUTPUT_DIR)
            ),
        ],
    )
