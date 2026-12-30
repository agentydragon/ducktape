"""The authentik Namespace and the `kustomization.yaml` of the directory it is written into, which
belongs to the Kustomization that owns it."""

from __future__ import annotations

from functools import partial
from pathlib import Path

from cluster.cdk8s.flux import write_kustomization
from cluster.cdk8s.generation import namespace_chart, write_charts
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa, VpaProfile

_OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/authentik"


def write_manifests(root: Path) -> None:
    write_kustomization(
        root / _OUTPUT_DIR,
        resources=[
            write_charts(
                root, _OUTPUT_DIR, partial(namespace_chart, name="authentik", vpa=VpaProfile.requests_only(Vpa.INITIAL))
            ),
            "db/db.k8s.yaml",
            "app",
            "proxy-routes/proxy-routes.k8s.yaml",
        ],
    )
