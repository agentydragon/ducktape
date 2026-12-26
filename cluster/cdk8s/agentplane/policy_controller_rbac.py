"""The RBAC granted to the Agentplane Policy Controller for leader election and certificate issuance."""

from __future__ import annotations

from collections.abc import Set

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import ApiResource, Role, RoleBinding, RolePolicyRule, ServiceAccount
from constructs import Construct

from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.agentplane.policy_controller import NAME
from cluster.cdk8s.api_resource import as_api_resource, custom_resource


class PolicyControllerRbac(Construct):
    """Materialize the controller's fixed API access."""

    def __init__(
        self, scope: Construct, id: str, env: Environment, *, account: ServiceAccount, workload_namespaces: Set[str]
    ) -> None:
        super().__init__(scope, id)
        namespace = env.namespace
        role = Role(
            self,
            "role",
            metadata=ApiObjectMetadata(name=NAME, namespace=namespace),
            rules=[
                # Leader election.
                RolePolicyRule(
                    resources=[custom_resource("coordination.k8s.io", "leases")], verbs=["get", "create", "update"]
                ),
                RolePolicyRule(resources=[custom_resource("", "events")], verbs=["create", "patch"]),
            ],
        )
        RoleBinding(
            self, "role-binding", metadata=ApiObjectMetadata(name=NAME, namespace=namespace), role=role
        ).add_subjects(account)
        # The workload-identity issuer: it alone writes workload Certificates, watches their
        # readiness, and deletes Secrets cert-manager issued for superseded or revoked registrations.
        for workload_namespace in sorted(workload_namespaces):
            issuer_role = Role(
                self,
                f"workload-credentials-role-{workload_namespace}",
                metadata=ApiObjectMetadata(name=f"{NAME}-workload-credentials", namespace=workload_namespace),
                rules=[
                    RolePolicyRule(
                        resources=[custom_resource("cert-manager.io", "certificates")],
                        verbs=["create", "get", "list", "watch", "delete"],
                    ),
                    RolePolicyRule(resources=[as_api_resource(ApiResource.SECRETS)], verbs=["get", "list", "delete"]),
                ],
            )
            RoleBinding(
                self,
                f"workload-credentials-role-binding-{workload_namespace}",
                metadata=ApiObjectMetadata(name=f"{NAME}-workload-credentials", namespace=workload_namespace),
                role=issuer_role,
            ).add_subjects(account)
