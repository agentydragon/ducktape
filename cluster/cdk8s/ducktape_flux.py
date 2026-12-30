"""The `ducktape-flux` Namespace every generated Flux Kustomization lives in, the
namespace-local Ducktape GitRepository they and the ArtifactGenerator read, the
read-only diagnostics grant on it for trusted agent identities, and the private Finance
source with the isolated namespace, applier identity and Kustomization that deliver its
spend-policy Secret.

`cluster/k8s/flux/ducktape-flux` is applied by the bootstrap `flux-system` Kustomization,
not by a node in the generated Flux chart.
"""

from __future__ import annotations

from pathlib import Path

from cdk8s import ApiObjectMetadata, App, Chart
from cdk8s_plus_34 import k8s
from flux_gitrepository_crds.io.fluxcd.toolkit.source import (
    GitRepository,
    GitRepositorySpec,
    GitRepositorySpecRef,
    GitRepositorySpecSecretRef,
)
from flux_kustomize.io.fluxcd.toolkit.kustomize import KustomizationSpecSourceRef, KustomizationSpecSourceRefKind

from cluster.cdk8s import agent_access_profiles as access, namespaces
from cluster.cdk8s.flux import DUCKTAPE_SOURCE, NAMESPACE, Kustomization, flux_kustomization
from cluster.cdk8s.generation import write_charts
from cluster.cdk8s.manifest_roots import HAND_WRITTEN_ROOT
from cluster.cdk8s.namespaces import Vpa
from cluster.cdk8s.plaid_mcp import finance_config

OUTPUT_DIR = f"{HAND_WRITTEN_ROOT}/flux/ducktape-flux"
# This repository, for every GitRepository that checks it out.
REPOSITORY = "agentydragon/ducktape"
REPOSITORY_URL = f"https://github.com/{REPOSITORY}.git"
# The source branch. Only sources that read files outside the Flux source roots check it out.
BRANCH = "devel"
# The branch CI renders BRANCH to (cluster/rendered/README.md) and Flux deploys. Image automation
# writes its pins there. The hand-written bootstrap source names it too
# (cluster/k8s/flux/flux-system/gotk-sync.yaml).
RENDERED_BRANCH = "rendered"
_FINANCE_READER_SECRET = "finance-agent-flux"
_FINANCE_SOURCE = "finance-agent"
_SPEND_POLICY_APPLIER = "plaid-spend-config-applier"


def chart(app: App) -> Chart:
    chart = Chart(app, NAMESPACE, disable_resource_name_hashes=True)
    # A control-plane boundary only: managed workloads retain their own namespaces.
    namespaces.namespace(chart, "namespace", name=NAMESPACE, vpa=Vpa.RECOMMEND, labels={"name": NAMESPACE})
    # Isolate Finance Flux's Secret-create capability from namespaces containing
    # Ducktape-owned workloads. Finance cannot create namespaces or other resources.
    namespaces.namespace(
        chart,
        "finance-spend-config-namespace",
        name=finance_config.POLICY_SOURCE.namespace,
        vpa=Vpa.DISABLED,
        labels={"name": finance_config.POLICY_SOURCE.namespace},
        annotations={
            "description": "Isolated target for the private Finance spend-policy Secret; namespace and access are Ducktape-owned."
        },
    )
    spend_policy_role = "plaid-spend-config-applier"
    k8s.KubeRole(
        chart,
        "finance-spend-config-applier-role",
        metadata=k8s.ObjectMeta(
            name=spend_policy_role,
            namespace=finance_config.POLICY_SOURCE.namespace,
            annotations={
                "description": (
                    "Allows Finance Flux to create Secrets of any name only in the isolated finance-spend-config "
                    "namespace and get, patch, or update only the named spend-policy Secret; no deletes or other "
                    "resource kinds."
                )
            },
        ),
        rules=[
            # RBAC cannot name-restrict create; the dedicated namespace is the boundary.
            k8s.PolicyRule(api_groups=[""], resources=["secrets"], verbs=["create"]),
            k8s.PolicyRule(
                api_groups=[""],
                resources=["secrets"],
                resource_names=[finance_config.POLICY_SOURCE.name],
                verbs=["get", "patch", "update"],
            ),
        ],
    )
    k8s.KubeRoleBinding(
        chart,
        "finance-spend-config-applier-binding",
        metadata=k8s.ObjectMeta(name=spend_policy_role, namespace=finance_config.POLICY_SOURCE.namespace),
        role_ref=k8s.RoleRef(api_group="rbac.authorization.k8s.io", kind="Role", name=spend_policy_role),
        subjects=[k8s.Subject(kind="ServiceAccount", name=_SPEND_POLICY_APPLIER, namespace=NAMESPACE)],
    )
    # GitLab reflects the read-only project token into ducktape-flux.
    GitRepository(
        chart,
        "finance-agent-source",
        metadata=ApiObjectMetadata(name=_FINANCE_SOURCE, namespace=NAMESPACE),
        spec=GitRepositorySpec(
            interval="5m",
            ref=GitRepositorySpecRef(branch="main"),
            sparse_checkout=["config/plaid-spend/"],
            secret_ref=GitRepositorySpecSecretRef(name=_FINANCE_READER_SECRET),
            url="https://gitlab.allegedly.works/agentydragon/finance-agent.git",
        ),
    )

    k8s.KubeServiceAccount(
        chart,
        "plaid-spend-config-applier",
        metadata=k8s.ObjectMeta(name=_SPEND_POLICY_APPLIER, namespace=NAMESPACE),
        automount_service_account_token=False,
    )
    GitRepository(
        chart,
        "source",
        metadata=ApiObjectMetadata(name=DUCKTAPE_SOURCE.name, namespace=DUCKTAPE_SOURCE.namespace),
        # The `github` Receiver (cluster/generated/flux-webhook) reconciles this source within seconds of
        # every push, so polling is only the net for a lost delivery. flux-system's source carries the
        # same interval (cluster/k8s/flux/flux-system/gotk-sync.yaml); keep the two in step.
        spec=GitRepositorySpec(interval="30m", ref=GitRepositorySpecRef(branch=RENDERED_BRANCH), url=REPOSITORY_URL),
    )
    # Only the two public control-plane CRDs in this namespace. In particular no access to
    # the controller-only SOPS key Secret, ConfigMaps, Pods, logs, exec, or writes.
    diagnostics_role = access.FLUX_READER
    k8s.KubeRole(
        chart,
        "reader",
        metadata=k8s.ObjectMeta(
            name=diagnostics_role.name,
            namespace=diagnostics_role.namespace,
            annotations={"description": "Read-only public Ducktape Flux diagnostics."},
        ),
        rules=[
            k8s.PolicyRule(
                api_groups=["kustomize.toolkit.fluxcd.io"], resources=["kustomizations"], verbs=["get", "list", "watch"]
            ),
            k8s.PolicyRule(
                api_groups=["source.toolkit.fluxcd.io"], resources=["gitrepositories"], verbs=["get", "list", "watch"]
            ),
        ],
    )
    k8s.KubeRoleBinding(
        chart,
        "haku-ducktape-flux-reader",
        metadata=k8s.ObjectMeta(
            name="haku-ducktape-flux-reader",
            namespace=diagnostics_role.namespace,
            annotations={"description": "Binds the Haku OIDC group to public Ducktape Flux diagnostics."},
        ),
        role_ref=diagnostics_role.ref(),
        subjects=[subject.k8s() for subject in access.HAKU_IDENTITIES],
    )
    return chart


def plaid_spend_policy(chart: Chart) -> Kustomization:
    """Reconcile the private Finance policy Secret into its isolated namespace."""
    return flux_kustomization(
        chart,
        "plaid-spend-policy",
        KustomizationSpecSourceRef(
            kind=KustomizationSpecSourceRefKind.GIT_REPOSITORY, name=_FINANCE_SOURCE, namespace=NAMESPACE
        ),
        path="./config/plaid-spend",
        interval="5m",
        retry_interval="1m",
        timeout="2m",
        prune=False,
        target_namespace=finance_config.POLICY_SOURCE.namespace,
        service_account_name=_SPEND_POLICY_APPLIER,
        description=(
            "Reconciles the private Finance spend-policy Secret into the isolated finance-spend-config namespace. "
            "The impersonated service account can create Secrets of any name there and can get, patch, or update "
            "only the named policy Secret; it cannot delete resources, create namespaces, or manage other resource "
            "kinds. Ducktape owns the namespace and the Secret copy consumed by the app."
        ),
    )


def write_manifests(root: Path) -> None:
    write_charts(root, OUTPUT_DIR, chart)
