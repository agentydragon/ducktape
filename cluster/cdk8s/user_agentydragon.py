"""The agentydragon user Namespace and the SOPS-encrypted Atuin password.

The Secret stays hand-written: `nix/home/modules/atuin.nix` decrypts the same file.
"""

from __future__ import annotations

from cdk8s import App, Chart

from cluster.cdk8s import namespaces
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa

NAME = "user-agentydragon"
NAMESPACE = "agentydragon"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/user-agentydragon"
ATUIN_PASSWORD_FILE = "cluster/cdk8s/atuin-user-password.sops.yaml"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.RECOMMEND)
    return chart
