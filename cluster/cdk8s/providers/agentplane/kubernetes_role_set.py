"""Typed factories for Agentplane's KubernetesRoleSet rule variants."""

from __future__ import annotations

from collections.abc import Sequence

from agentplane_m_kubernetesroleset_crds.works.allegedly.m.agentplane import (
    KubernetesRoleSetSpecForProviderRules,
    KubernetesRoleSetSpecForProviderRulesRole,
    KubernetesRoleSetSpecForProviderRulesRoleKind,
    KubernetesRoleSetSpecForProviderRulesType,
)


class KubernetesRule:
    """`KubernetesRoleSetSpecForProviderRules`'s variant shapes; the schema admits only the fields each `type`
    names."""

    @staticmethod
    def role_binding(
        *, kind: KubernetesRoleSetSpecForProviderRulesRoleKind, name: str, namespaces: Sequence[str]
    ) -> KubernetesRoleSetSpecForProviderRules:
        """Binds the existing Role or ClusterRole `name` in each of `namespaces`."""
        return KubernetesRoleSetSpecForProviderRules(
            type=KubernetesRoleSetSpecForProviderRulesType.ROLE_UNDERSCORE_BINDING,
            role=KubernetesRoleSetSpecForProviderRulesRole(kind=kind, name=name),
            namespaces=list(namespaces),
        )

    @staticmethod
    def cluster_role_binding(*, cluster_role: str) -> KubernetesRoleSetSpecForProviderRules:
        """Binds the existing ClusterRole `cluster_role` cluster-wide."""
        return KubernetesRoleSetSpecForProviderRules(
            type=KubernetesRoleSetSpecForProviderRulesType.CLUSTER_UNDERSCORE_ROLE_UNDERSCORE_BINDING,
            cluster_role=cluster_role,
        )
