"""Cluster-scoped agent RBAC (cluster/generated/agents/shared-rbac): the ClusterRoleBindings that
grant existing agent identities the secret-free cluster-diagnostics-reader and narrow inventory
ClusterRoles.
Namespace-scoped RoleBindings live in per-service agent-rbac/ directories
(cluster/docs/agent_rbac.md).
"""

from __future__ import annotations

from cdk8s import App, Chart
from cdk8s_plus_34 import k8s

from cluster.cdk8s import agent_access_profiles as access
from cluster.cdk8s.manifest_roots import GENERATED_ROOT

NAME = "agent-shared-rbac"
OUTPUT_DIR = f"{GENERATED_ROOT}/agents/shared-rbac"


def chart(app: App) -> Chart:
    chart = Chart(app, NAME, disable_resource_name_hashes=True)
    k8s.KubeClusterRoleBinding(
        chart,
        "cluster-diagnostics-reader",
        metadata=k8s.ObjectMeta(name="agent-cluster-diagnostics-reader"),
        role_ref=access.role_ref("cluster-diagnostics"),
        subjects=[subject.k8s() for subject in access.CLUSTER_DIAGNOSTIC_SUBJECTS],
    )
    # Redundant for Haku, which also holds cluster-diagnostics-reader; kept so the static
    # identities cover the `public-inventory` PolicySet's grants.
    for grant in access.PUBLIC_INVENTORY:
        role_ref = access.role_ref(grant)
        k8s.KubeClusterRoleBinding(
            chart,
            grant,
            metadata=k8s.ObjectMeta(name=role_ref.name),
            role_ref=role_ref,
            subjects=[subject.k8s() for subject in access.profile_subjects(grant)],
        )
    return chart
