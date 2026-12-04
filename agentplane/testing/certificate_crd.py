"""The cert-manager Certificate CRD file used by Kubernetes API server fixtures."""

from pathlib import Path

from python.runfiles import Runfiles

_CERTIFICATE_CRD_RUNFILE = "cert_manager_certificate_crd/file/cert-manager.io_certificates.yaml"


def certificate_crd_path() -> Path:
    """The Certificate CRD definition shipped as a transitive runfile."""
    path = Runfiles.CreateOrRaise().Rlocation(_CERTIFICATE_CRD_RUNFILE)
    if path is None:
        raise RuntimeError(f"Certificate CRD runfile not found: {_CERTIFICATE_CRD_RUNFILE}")
    return Path(path)
