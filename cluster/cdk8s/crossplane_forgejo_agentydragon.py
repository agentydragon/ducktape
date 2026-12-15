"""Move the Forgejo SSH-key root from tofu-controller to Crossplane OpenTofu."""

from __future__ import annotations

from cdk8s import App, Chart
from pydantic import BaseModel

from cluster.cdk8s import opentofu
from cluster.cdk8s.manifest_roots import GENERATED_ROOT
from cluster.cdk8s.workstation_git_keys import read_public_keys

NAME = "crossplane-forgejo-agentydragon"
OUTPUT_DIR = f"{GENERATED_ROOT}/{NAME}"
TF_MODULE_NAME = "forgejo-agentydragon"


class Variables(BaseModel):
    public_keys: dict[str, str]


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    opentofu.gitops_workspace(
        chart,
        "workspace",
        name=TF_MODULE_NAME,
        provider_config_name=NAME,
        management_policies=["Observe", "Create", "Update"],
        variables=Variables(public_keys=read_public_keys()),
    )
    return chart
