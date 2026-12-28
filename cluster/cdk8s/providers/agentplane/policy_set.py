"""Typed factories for Agentplane's policy rule variants."""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import Any

from agentplane_m_policyset_crds.works.allegedly.m.agentplane import (
    PolicySetSpecForProviderRules,
    PolicySetSpecForProviderRulesCredentialRef,
    PolicySetSpecForProviderRulesMethods,
    PolicySetSpecForProviderRulesOperations,
    PolicySetSpecForProviderRulesPolicy,
    PolicySetSpecForProviderRulesPolicyType,
    PolicySetSpecForProviderRulesRole,
    PolicySetSpecForProviderRulesRoleKind,
    PolicySetSpecForProviderRulesTargets,
    PolicySetSpecForProviderRulesType,
    PolicySetSpecReferencePolicies,
    PolicySetSpecReferencePoliciesCredentials,
    PolicySetSpecReferencePoliciesCredentialsResolve,
)


def follow_git_credentials(*names: str) -> PolicySetSpecReferencePolicies | None:
    if not names:
        return None
    return PolicySetSpecReferencePolicies(
        credentials={
            name: PolicySetSpecReferencePoliciesCredentials(
                resolve=PolicySetSpecReferencePoliciesCredentialsResolve.ALWAYS
            )
            for name in names
        }
    )


class Rule:
    """`PolicySetSpecForProviderRules`'s variant shapes. The schema's `oneOf` admits only the fields each
    `type` names; build through here rather than the raw generated struct."""

    @staticmethod
    def kubernetes_role_binding(
        *, kind: PolicySetSpecForProviderRulesRoleKind, name: str, namespaces: Sequence[str]
    ) -> PolicySetSpecForProviderRules:
        """Binds the existing Role or ClusterRole `name` in each of `namespaces`."""
        return PolicySetSpecForProviderRules(
            type=PolicySetSpecForProviderRulesType.KUBERNETES_UNDERSCORE_ROLE_UNDERSCORE_BINDING,
            role=PolicySetSpecForProviderRulesRole(kind=kind, name=name),
            namespaces=list(namespaces),
        )

    @staticmethod
    def kubernetes_cluster_role_binding(*, cluster_role: str) -> PolicySetSpecForProviderRules:
        """Binds the existing ClusterRole `cluster_role` cluster-wide."""
        return PolicySetSpecForProviderRules(
            type=PolicySetSpecForProviderRulesType.KUBERNETES_UNDERSCORE_CLUSTER_UNDERSCORE_ROLE_UNDERSCORE_BINDING,
            cluster_role=cluster_role,
        )

    @staticmethod
    def egress(
        *,
        hosts: Sequence[str],
        methods: Sequence[PolicySetSpecForProviderRulesMethods] | None = None,
        paths: Sequence[str] | None = None,
        cluster_internal: bool | None = None,
        credential_ref: PolicySetSpecForProviderRulesCredentialRef | None = None,
    ) -> PolicySetSpecForProviderRules:
        """Lets the subject reach `hosts` through the egress proxy; the other fields narrow it, as
        the CRD's field descriptions say."""
        return PolicySetSpecForProviderRules(
            type=PolicySetSpecForProviderRulesType.EGRESS,
            hosts=list(hosts),
            methods=None if methods is None else list(methods),
            paths=None if paths is None else list(paths),
            cluster_internal=cluster_internal,
            credential_ref=credential_ref,
        )

    @staticmethod
    def action_auto_approve(*, policy: PolicySetSpecForProviderRulesPolicy) -> PolicySetSpecForProviderRules:
        """Has the Action Service auto-approve a request `policy` matches."""
        return PolicySetSpecForProviderRules(
            type=PolicySetSpecForProviderRulesType.ACTION_UNDERSCORE_AUTO_UNDERSCORE_APPROVE, policy=policy
        )

    @staticmethod
    def storage_pool_read() -> PolicySetSpecForProviderRules:
        """Lets the subject look up and list storage pools."""
        return PolicySetSpecForProviderRules(
            type=PolicySetSpecForProviderRulesType.STORAGE_UNDERSCORE_POOL,
            operations=[PolicySetSpecForProviderRulesOperations.READ],
        )

    @staticmethod
    def send_message(*, inbox_tags: Sequence[str]) -> PolicySetSpecForProviderRules:
        """Lets the subject message the Sessions of every Sandbox holding one of `inbox_tags`."""
        return PolicySetSpecForProviderRules(
            type=PolicySetSpecForProviderRulesType.SESSION_UNDERSCORE_INBOX_UNDERSCORE_ACCESS,
            operations=[PolicySetSpecForProviderRulesOperations.SEND_UNDERSCORE_MESSAGE],
            targets=PolicySetSpecForProviderRulesTargets(inbox_tags=list(inbox_tags)),
        )


class AutoApproveIf:
    """`action_auto_approve` rules by policy kind: `exact_actions` (an Action name allowlist),
    `github_repository` (a fixed owner/repository), `github_public_repository` (a live,
    unauthenticated visibility check in place of a fixed owner/repository), and `argument_schema`
    (arguments satisfying a JSON Schema). The schema also defines `home_assistant_entity_control`
    (a Home Assistant service call confined to configured entities and services) -- add a factory
    the day this repo builds one.
    """

    @staticmethod
    def exact_actions(
        *, actions: Mapping[str, Sequence[str]], execution_profile_id: str | None = None
    ) -> PolicySetSpecForProviderRules:
        """Matches the listed Action and exact profile scope."""
        return Rule.action_auto_approve(
            policy=PolicySetSpecForProviderRulesPolicy(
                type=PolicySetSpecForProviderRulesPolicyType.EXACT_UNDERSCORE_ACTIONS,
                actions=actions,
                execution_profile_id=execution_profile_id,
            )
        )

    @staticmethod
    def github_repository(
        *, owner: str, repository: str, actions: Mapping[str, Sequence[str]], execution_profile_id: str | None = None
    ) -> PolicySetSpecForProviderRules:
        """Requires a GitHub MCP call to target `owner`/`repository`."""
        return Rule.action_auto_approve(
            policy=PolicySetSpecForProviderRulesPolicy(
                type=PolicySetSpecForProviderRulesPolicyType.GITHUB_UNDERSCORE_REPOSITORY,
                owner=owner,
                repository=repository,
                actions=actions,
                execution_profile_id=execution_profile_id,
            )
        )

    @staticmethod
    def argument_schema(
        *, actions: Mapping[str, Sequence[str]], schema: dict[str, Any], execution_profile_id: str | None = None
    ) -> PolicySetSpecForProviderRules:
        """Requires a listed Action's arguments to satisfy `schema`."""
        return Rule.action_auto_approve(
            policy=PolicySetSpecForProviderRulesPolicy(
                type=PolicySetSpecForProviderRulesPolicyType.ARGUMENT_UNDERSCORE_SCHEMA,
                actions=actions,
                schema=schema,
                execution_profile_id=execution_profile_id,
            )
        )

    @staticmethod
    def github_public_repository(
        *, actions: Mapping[str, Sequence[str]], execution_profile_id: str | None = None
    ) -> PolicySetSpecForProviderRules:
        """Requires a GitHub MCP call to target a repository a live, unauthenticated lookup
        confirms public."""
        return Rule.action_auto_approve(
            policy=PolicySetSpecForProviderRulesPolicy(
                type=PolicySetSpecForProviderRulesPolicyType.GITHUB_UNDERSCORE_PUBLIC_UNDERSCORE_REPOSITORY,
                actions=actions,
                execution_profile_id=execution_profile_id,
            )
        )
