"""Typed factories for Agentplane's policy rule variants."""

from __future__ import annotations

from collections.abc import Mapping, Sequence
from typing import Any
from uuid import UUID

from agentplane_m_policyset_crds.works.allegedly.m.agentplane import (
    PolicySetSpecForProviderGrants,
    PolicySetSpecForProviderGrantsAutoApprove,
    PolicySetSpecForProviderGrantsAutoApproveActions,
    PolicySetSpecForProviderGrantsAutoApproveGithubRepository,
    PolicySetSpecForProviderGrantsEnvironment,
    PolicySetSpecForProviderGrantsEnvironmentEnvironments,
    PolicySetSpecForProviderGrantsEnvironmentEnvironmentsBoundIdentity,
    PolicySetSpecForProviderGrantsEnvironmentOperations,
    PolicySetSpecForProviderGrantsHttp,
    PolicySetSpecForProviderGrantsHttpCredentialRef,
    PolicySetSpecForProviderGrantsLlmRoute,
    PolicySetSpecForProviderGrantsSession,
    PolicySetSpecForProviderGrantsSessionOperations,
    PolicySetSpecForProviderGrantsSessionTargetIdentity,
    PolicySetSpecForProviderGrantsVolume,
    PolicySetSpecForProviderGrantsVolumeOperations,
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
    """Construct one typed grant per permission."""

    @staticmethod
    def egress(
        *,
        hosts: Sequence[str],
        methods: Sequence[str] | None = None,
        paths: Sequence[str] | None = None,
        cluster_internal: bool | None = None,
        credential_ref: PolicySetSpecForProviderGrantsHttpCredentialRef | None = None,
    ) -> PolicySetSpecForProviderGrants:
        """Lets the subject reach `hosts` through the egress proxy; the other fields narrow it, as
        the CRD's field descriptions say."""
        return PolicySetSpecForProviderGrants(
            http=PolicySetSpecForProviderGrantsHttp(
                hosts=list(hosts),
                methods=None if methods is None else list(methods),
                paths=None if paths is None else list(paths),
                cluster_internal=cluster_internal,
                credential_ref=credential_ref,
            )
        )

    @staticmethod
    def llm_routes(*, names: Sequence[str]) -> PolicySetSpecForProviderGrants:
        """Lets the subject call the LiteLLM routes `names` through LLM ingress."""
        return PolicySetSpecForProviderGrants(llm_route=PolicySetSpecForProviderGrantsLlmRoute(names=list(names)))

    @staticmethod
    def action_auto_approve(*, policy: PolicySetSpecForProviderGrantsAutoApprove) -> PolicySetSpecForProviderGrants:
        """Has the Action Service auto-approve a request `policy` matches."""
        return PolicySetSpecForProviderGrants(auto_approve=policy)

    @staticmethod
    def storage_pool_read() -> PolicySetSpecForProviderGrants:
        """Lets the subject look up and list storage pools."""
        return PolicySetSpecForProviderGrants(read_storage_pool_inventory={})

    @staticmethod
    def manage_own_volumes(*, pool_uids: Sequence[UUID]) -> PolicySetSpecForProviderGrants:
        """Lets the subject create and delete its own Volumes in these pools, by backend UID."""
        operation = PolicySetSpecForProviderGrantsVolumeOperations
        return PolicySetSpecForProviderGrants(
            volume=PolicySetSpecForProviderGrantsVolume(
                operations=[operation.OPERATION_UNDERSCORE_CREATE, operation.OPERATION_UNDERSCORE_DELETE],
                pool_uids=[str(uid) for uid in pool_uids],
            )
        )

    @staticmethod
    def create_sessions_as_self() -> PolicySetSpecForProviderGrants:
        """Lets the subject open Sessions that run as its own Identity."""
        return PolicySetSpecForProviderGrants(
            session=PolicySetSpecForProviderGrantsSession(
                operations=[PolicySetSpecForProviderGrantsSessionOperations.OPERATION_UNDERSCORE_CREATE],
                target_identity=PolicySetSpecForProviderGrantsSessionTargetIdentity(self=True),
            )
        )

    @staticmethod
    def send_inbox_message(*, identity_uid: UUID) -> PolicySetSpecForProviderGrants:
        """Lets the subject send inbox messages to every Session of the Identity `identity_uid`."""
        return PolicySetSpecForProviderGrants(
            session=PolicySetSpecForProviderGrantsSession(
                operations=[
                    PolicySetSpecForProviderGrantsSessionOperations.OPERATION_UNDERSCORE_SEND_UNDERSCORE_INBOX_UNDERSCORE_MESSAGE
                ],
                target_identity=PolicySetSpecForProviderGrantsSessionTargetIdentity(uid=str(identity_uid)),
            )
        )

    @staticmethod
    def bind_sessions_in_own_environments() -> PolicySetSpecForProviderGrants:
        """Lets the subject place Sessions in Environments bound to its own Identity."""
        return PolicySetSpecForProviderGrants(
            environment=PolicySetSpecForProviderGrantsEnvironment(
                operations=[
                    PolicySetSpecForProviderGrantsEnvironmentOperations.OPERATION_UNDERSCORE_BIND_UNDERSCORE_SESSION
                ],
                environments=[
                    PolicySetSpecForProviderGrantsEnvironmentEnvironments(
                        bound_identity=PolicySetSpecForProviderGrantsEnvironmentEnvironmentsBoundIdentity(self=True)
                    )
                ],
            )
        )

    @staticmethod
    def retained_environment_launch_as_self() -> PolicySetSpecForProviderGrants:
        """Launch and operate Environments bound to the caller's Identity."""
        operation = PolicySetSpecForProviderGrantsEnvironmentOperations
        return PolicySetSpecForProviderGrants(
            environment=PolicySetSpecForProviderGrantsEnvironment(
                operations=[
                    operation.OPERATION_UNDERSCORE_CREATE,
                    operation.OPERATION_UNDERSCORE_READ,
                    operation.OPERATION_UNDERSCORE_RESUME,
                    operation.OPERATION_UNDERSCORE_SUSPEND,
                    operation.OPERATION_UNDERSCORE_DELETE,
                ],
                environments=[
                    PolicySetSpecForProviderGrantsEnvironmentEnvironments(
                        bound_identity=PolicySetSpecForProviderGrantsEnvironmentEnvironmentsBoundIdentity(self=True)
                    )
                ],
            )
        )


def _typed_actions(actions: Mapping[str, Sequence[str]]) -> dict[str, PolicySetSpecForProviderGrantsAutoApproveActions]:
    return {group: PolicySetSpecForProviderGrantsAutoApproveActions(names=names) for group, names in actions.items()}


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
    ) -> PolicySetSpecForProviderGrants:
        """Matches the listed Action and exact profile scope."""
        return Rule.action_auto_approve(
            policy=PolicySetSpecForProviderGrantsAutoApprove(
                exact_actions={}, actions=_typed_actions(actions), execution_profile_id=execution_profile_id
            )
        )

    @staticmethod
    def github_repository(
        *, owner: str, repository: str, actions: Mapping[str, Sequence[str]], execution_profile_id: str | None = None
    ) -> PolicySetSpecForProviderGrants:
        """Requires a GitHub MCP call to target `owner`/`repository`."""
        return Rule.action_auto_approve(
            policy=PolicySetSpecForProviderGrantsAutoApprove(
                github_repository=PolicySetSpecForProviderGrantsAutoApproveGithubRepository(
                    owner=owner, repository=repository
                ),
                actions=_typed_actions(actions),
                execution_profile_id=execution_profile_id,
            )
        )

    @staticmethod
    def argument_schema(
        *, actions: Mapping[str, Sequence[str]], schema: dict[str, Any], execution_profile_id: str | None = None
    ) -> PolicySetSpecForProviderGrants:
        """Requires a listed Action's arguments to satisfy `schema`."""
        return Rule.action_auto_approve(
            policy=PolicySetSpecForProviderGrantsAutoApprove(
                actions=_typed_actions(actions), argument_schema=schema, execution_profile_id=execution_profile_id
            )
        )

    @staticmethod
    def github_public_repository(
        *, actions: Mapping[str, Sequence[str]], execution_profile_id: str | None = None
    ) -> PolicySetSpecForProviderGrants:
        """Requires a GitHub MCP call to target a repository a live, unauthenticated lookup
        confirms public."""
        return Rule.action_auto_approve(
            policy=PolicySetSpecForProviderGrantsAutoApprove(
                github_public_repository={}, actions=_typed_actions(actions), execution_profile_id=execution_profile_id
            )
        )
