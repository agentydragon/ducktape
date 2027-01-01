"""Kubernetes RBAC for agent ServiceAccounts and static subjects.

Workload charts own the Roles. The account profiles below select the roles to bind;
the egress proxy's authorization to use those accounts is separate.
"""

from __future__ import annotations

from collections import defaultdict
from dataclasses import dataclass
from typing import Literal

from cdk8s_plus_34 import Group, ISubject, ServiceAccount, k8s
from constructs import Construct

from cluster.cdk8s.namespace_access import NAMESPACE_DIAGNOSTICS
from cluster.cdk8s.plaid_mcp import db, finance_config

RBAC_GROUP = "rbac.authorization.k8s.io"


@dataclass(frozen=True)
class NamespacedRole:
    """A RoleBinding target, including a ClusterRole limited to this namespace."""

    namespace: str
    name: str
    kind: Literal["Role", "ClusterRole"] = "Role"

    def ref(self) -> k8s.RoleRef:
        return k8s.RoleRef(api_group=RBAC_GROUP, kind=self.kind, name=self.name)


@dataclass(frozen=True)
class ClusterRole:
    """A ClusterRoleBinding target."""

    name: str

    def ref(self) -> k8s.RoleRef:
        return k8s.RoleRef(api_group=RBAC_GROUP, kind="ClusterRole", name=self.name)


type BoundRole = NamespacedRole | ClusterRole


@dataclass(frozen=True)
class Subject:
    """One identity, not a union of all the identities used by the same agent."""

    kind: Literal["Group", "ServiceAccount"]
    name: str
    namespace: str | None = None

    def k8s(self) -> k8s.Subject:
        return k8s.Subject(
            kind=self.kind,
            name=self.name,
            namespace=self.namespace,
            api_group=RBAC_GROUP if self.kind == "Group" else None,
        )

    def imported(self, scope: Construct, id: str) -> ISubject:
        if self.kind == "Group":
            return Group.from_name(scope, id, self.name)
        assert self.namespace is not None
        return ServiceAccount.from_service_account_name(scope, id, self.name, namespace_name=self.namespace)


HAKU_OIDC = Subject("Group", "oidc-ksbx-groups:haku")
HAKU_CONSOLE = Subject("Group", "haku:access-profile:haku")
HAKU_SERVICE_ACCOUNT = Subject("ServiceAccount", "haku", "haku-sandbox")
CLAUDE_AI = Subject("ServiceAccount", "claude-ai", "agentplane-staging")
KUBECTL_USERS = Subject("Group", "oidc-ksbx-groups:kubectl-sandbox-users")
HAKU_IDENTITIES = (HAKU_OIDC, HAKU_CONSOLE, HAKU_SERVICE_ACCOUNT)
# These legacy subjects are deliberately not aliases for the Haku profile.
NAMESPACE_READER_SUBJECTS = (*HAKU_IDENTITIES, KUBECTL_USERS, CLAUDE_AI)
CLUSTER_DIAGNOSTIC_SUBJECTS = (KUBECTL_USERS, *HAKU_IDENTITIES, CLAUDE_AI)


def namespace_reader(namespace: str, level: str) -> NamespacedRole:
    return NamespacedRole(namespace, f"agent-readable-namespace-{level}", kind="ClusterRole")


# Keep staging first to preserve binding order.
_NAMESPACE_READERS = tuple(
    namespace_reader(namespace, level)
    for namespace in ("agentplane-staging", *sorted(NAMESPACE_DIAGNOSTICS.keys() - {"agentplane-staging"}))
    for level in NAMESPACE_DIAGNOSTICS[namespace].levels
)
NODE_READER = ClusterRole("public-coder-agent-node-reader")
CLUSTER_METADATA_READER = ClusterRole("public-coder-agent-cluster-metadata-reader")
PUBLIC_INVENTORY = (NODE_READER, CLUSTER_METADATA_READER)
CLUSTER_READER = ClusterRole("cluster-diagnostics-reader")
# These GETs expose the entire object, including any inline cloud-init. Remove the
# affected binding before either template starts embedding credentials.
CPAP_GATEWAY = NamespacedRole("cpap-sync", "cpap-gateway-reader")
BUILDBUDDY_POOL = NamespacedRole("buildbuddy-executor", "buildbuddy-kvm-pool-reader")
NETWORK_CONFIG = NamespacedRole("kube-system", "agent-network-config-reader")
HAKU_SANDBOX = NamespacedRole("haku-sandbox", "haku-sandbox-admin")
PLAID_DIAGNOSTICS = NamespacedRole(db.NAMESPACE, db.FINANCE_DIAGNOSTICS_READER)
SPEND_POLICY = NamespacedRole(db.NAMESPACE, finance_config.FINANCE_CONFIG_READER)
OVH_BILLING = NamespacedRole("agentplane-staging", "ovh-billing-reader")
COINBASE = NamespacedRole("agentplane-staging", "claude-ai-coinbase-reader")
SANDBOX_READER = NamespacedRole("agentplane-staging", "claude-ai-sandbox-reader")
HAKU_CONSOLE_READER = NamespacedRole("haku-console", "agent-haku-console-metadata-reader")
CLICKHOUSE = NamespacedRole("clickhouse", "agent-clickhouse-diagnostics-reader")
FLUX_READER = NamespacedRole("ducktape-flux", "ducktape-flux-reader")
POLICY_READER = NamespacedRole("agentplane-staging", "agentplane-policy-reader")

SHARED_DIAGNOSTICS = (*_NAMESPACE_READERS, HAKU_CONSOLE_READER, CLICKHOUSE, FLUX_READER, POLICY_READER)
_CLUSTER_DIAGNOSTICS: tuple[BoundRole, ...] = (CLUSTER_READER, CPAP_GATEWAY, BUILDBUDDY_POOL, NETWORK_CONFIG)
_PUBLIC_ROLES: tuple[BoundRole, ...] = (*SHARED_DIAGNOSTICS, *PUBLIC_INVENTORY, *_CLUSTER_DIAGNOSTICS)
_HAKU_ROLES: tuple[BoundRole, ...] = (*SHARED_DIAGNOSTICS, *_CLUSTER_DIAGNOSTICS, HAKU_SANDBOX, COINBASE, OVH_BILLING)
ACCOUNT_ROLES: dict[str, tuple[BoundRole, ...]] = {
    "shared-diagnostics": _PUBLIC_ROLES,
    "finance-agent": (*_PUBLIC_ROLES, COINBASE, OVH_BILLING, SPEND_POLICY, PLAID_DIAGNOSTICS),
    "haku": (*_HAKU_ROLES, PLAID_DIAGNOSTICS),
    # The dedicated claude-ai account has the cluster reader but omits the two namespaced KubeVirt readers.
    # The claude-ai Identity can use both readers through the shared-diagnostics account in baseline.
    "claude-ai": (
        COINBASE,
        PLAID_DIAGNOSTICS,
        CLUSTER_READER,
        *_NAMESPACE_READERS,
        SANDBOX_READER,
        HAKU_CONSOLE_READER,
        CLICKHOUSE,
        POLICY_READER,
    ),
}


def bind_static_role(scope: Construct, role: NamespacedRole, subjects: tuple[Subject, ...]) -> None:
    k8s.KubeRoleBinding(
        scope,
        role.name,
        metadata=k8s.ObjectMeta(name=role.name, namespace=role.namespace),
        role_ref=role.ref(),
        subjects=[subject.k8s() for subject in subjects],
    )


def bind_accounts(scope: Construct, namespace: str) -> None:
    """Group the proxy accounts by role and scope, keeping deployed binding names."""
    holders: defaultdict[BoundRole, list[k8s.Subject]] = defaultdict(list)
    for account, roles in sorted(ACCOUNT_ROLES.items()):
        subject = Subject("ServiceAccount", account, namespace).k8s()
        for role in dict.fromkeys(roles):
            holders[role].append(subject)
    for role, subjects in holders.items():
        name = f"agentplane-accounts-{role.name}"
        if isinstance(role, NamespacedRole):
            k8s.KubeRoleBinding(
                scope,
                f"{role.namespace}-{name}",
                metadata=k8s.ObjectMeta(name=name, namespace=role.namespace),
                role_ref=role.ref(),
                subjects=subjects,
            )
        else:
            k8s.KubeClusterRoleBinding(
                scope, name, metadata=k8s.ObjectMeta(name=name), role_ref=role.ref(), subjects=subjects
            )
