"""Write a deployed Agentplane environment's manifests."""

from __future__ import annotations

import posixpath
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from pathlib import Path

from cdk8s import App, Chart
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecHealthChecks

from cluster.cdk8s import flux, image_pins
from cluster.cdk8s.agentplane import egress
from cluster.cdk8s.flux import write_kustomization
from cluster.cdk8s.generation import copy_source_file, write_app

_HEALTH_CHECK_KINDS = ("Namespace", "Cluster", "Database", "Deployment", "Certificate", "Bundle", "Job")


@dataclass(frozen=True)
class ManifestLayout:
    """Where a deployed environment's generated manifests go and how Flux applies them."""

    # The Flux Kustomization's description.
    flux_description: str
    # The root Kustomization's directory and the image-pins Component it
    # includes, repo-relative (manifest_roots.py).
    output_dir: str
    image_pins: str
    # The ImagePolicies of the images the environment runs (gitlab/image_automation.py).
    pinned_images: Sequence[str]
    delivery_output_dir: str
    # Repo-relative files copied into `output_dir`, which the root Kustomization lists beside the generated one.
    extra_resources: Sequence[str]


def environment_health_checks(chart: Chart, namespace: str) -> list[KustomizationSpecHealthChecks]:
    """Derive Flux health-check values from an Agentplane environment chart."""
    checks = flux.health_checks(chart, _HEALTH_CHECK_KINDS)
    # trust-manager writes a Bundle's target ConfigMap, named after the Bundle, asynchronously
    # and outside the artifact, so the Kustomization checks it explicitly.
    return [
        *checks,
        *(
            KustomizationSpecHealthChecks(api_version="v1", kind="ConfigMap", name=check.name, namespace=namespace)
            for check in checks
            if check.kind == "Bundle"
        ),
    ]


def write_environment_manifests(
    root: Path, layout: ManifestLayout, build: Callable[[App], Chart], *more_charts: Callable[[App], Chart]
) -> Chart:
    """Synthesize the environment's chart, then `more_charts`, into `layout.output_dir`'s one
    generated file. Single failure domain by design -- including the CNPG Postgres
    `Cluster` -- accepted for both non-production environments.

    Writes the root Kustomization: the generated file, the layout's `extra_resources`
    and its `image_pins` Component. Returns the environment's chart so the per-environment
    Flux factory can build health checks from these same objects.
    """
    image_pins.write_component(
        root,
        layout.image_pins,
        *layout.pinned_images,
        # Agentplane's part of an environment Pod or VM (environment_pod.py, environment_vm.py).
        image_fields=[
            image_pins.ImageField(kind="ConfigMap", path=f"data/{key}")
            for key in ("pod_tools", "runner_disk", "egress_sidecar", "vm_root")
        ],
    )
    app = App()
    chart = build(app)
    for build_more in more_charts:
        build_more(app)
    write_kustomization(
        root / layout.output_dir,
        resources=[
            write_app(
                root,
                layout.output_dir,
                app,
                # The interception proxy terminates TLS for the namespace; its allowlist is the
                # egress PolicySets, not SNI on its own egress rule.
                unpinned_https_egress={egress.NAME},
            ),
            *(copy_source_file(root, layout.output_dir, source) for source in layout.extra_resources),
        ],
        components=[posixpath.relpath(layout.image_pins, layout.output_dir)],
    )
    return chart
