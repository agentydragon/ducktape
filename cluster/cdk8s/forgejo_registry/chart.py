"""The ducktape-ci Forgejo registry tenant: the Inline Workspace provisioning it
(tf/gitops/forgejo-images). The pull-credentials `ExternalSecret` every generated directory shares
is in `pull_credentials`.

Hand-written beside the generated output: `registry-creds.sops.yaml`, the tenant's
canonical registry credential.
"""

from cdk8s import App, Chart

from cluster.cdk8s import namespaces, opentofu
from cluster.cdk8s.forgejo_registry import pull_credentials
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa

NAME = "forgejo-images"
OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/forgejo-images"


WORKSPACE_NAME = "crossplane-forgejo-images"
WORKSPACE_DIR = f"{OUTPUT_DIR}/{WORKSPACE_NAME}"
KUBERNETES_IDENTITY = "opentofu-forgejo-images"


def workspace_chart(app: App) -> Chart:
    chart = Chart(app, WORKSPACE_NAME, disable_resource_name_hashes=True)
    identity = opentofu.kubernetes_service_account(chart, KUBERNETES_IDENTITY)
    for namespace, names in (("forgejo", ["forgejo-admin-password"]), (NAME, [pull_credentials.SECRET_NAME])):
        opentofu.secret_access(chart, f"{namespace}-secrets", identity=identity, namespace=namespace, read=names)
    opentofu.gitops_workspace(
        chart,
        "workspace",
        name=NAME,
        provider_config_name=WORKSPACE_NAME,
        management_policies=["Observe", "Create", "Update"],
        kubernetes_identity=KUBERNETES_IDENTITY,
    )
    return chart


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    namespaces.namespace(
        chart,
        "namespace",
        name=NAME,
        vpa=Vpa.RECOMMEND,
        annotations={
            "description": (
                "Holds the shared credential for the ducktape-ci Forgejo registry tenant"
                " (CI-pushed in-cluster images) and its provisioning Terraform."
            )
        },
    )
    return chart
