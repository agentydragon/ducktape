"""The cert-manager Certificate CRD file used by Kubernetes API server fixtures."""

import asyncio
from pathlib import Path

import yaml
from python.runfiles import Runfiles

from agentplane.testing.kubernetes_apiserver import kubernetes_api

_CERTIFICATE_CRD_RUNFILE = "cert_manager_certificate_crd/file/cert-manager.io_certificates.yaml"


async def install_certificate_crd(kubeconfig: Path) -> None:
    """Install the cert-manager definition used by workload-credential tests."""
    path = Runfiles.CreateOrRaise().Rlocation(_CERTIFICATE_CRD_RUNFILE)
    if path is None:
        raise RuntimeError(f"Certificate CRD runfile not found: {_CERTIFICATE_CRD_RUNFILE}")
    definition = yaml.safe_load(await asyncio.to_thread(Path(path).read_text))
    async with kubernetes_api(kubeconfig) as api:
        await api.install_crds(definition)
