"""Staging access for the isolated Dispatcher shadow observer."""

from cdk8s import ApiObjectMetadata
from cdk8s_plus_34 import Role, RoleBinding, RolePolicyRule, ServiceAccount
from constructs import Construct

from cluster.cdk8s import cilium
from cluster.cdk8s.agentplane import database
from cluster.cdk8s.agentplane.environment import Environment
from cluster.cdk8s.api_resource import custom_resource
from cluster.cdk8s.providers.cilium.network_policy import EgressRule, Entity, NetworkPolicy

NAME = "environment-shadow"
LABELS = {"app.kubernetes.io/name": NAME}


def access(scope: Construct, env: Environment) -> ServiceAccount:
    shadow = Construct(scope, NAME)
    meta = ApiObjectMetadata(name=NAME, namespace=env.namespace)
    account = ServiceAccount(shadow, "account", metadata=meta, automount_token=True)
    role = Role(
        shadow,
        "role",
        metadata=meta,
        rules=[
            # KubeVirt launcher lookup lists Pods by Sandbox label.
            RolePolicyRule(resources=[custom_resource("", "pods")], verbs=["get", "list"]),
            RolePolicyRule(resources=[custom_resource("", "persistentvolumeclaims")], verbs=["get"]),
            RolePolicyRule(
                resources=[
                    custom_resource("kubevirt.io", kind) for kind in ("virtualmachines", "virtualmachineinstances")
                ],
                verbs=["get"],
            ),
        ],
    )
    RoleBinding(shadow, "binding", metadata=meta, role=role).add_subjects(account)
    NetworkPolicy(
        shadow,
        "network",
        metadata=meta,
        endpoint_selector=LABELS,
        egress=[cilium.dns_egress(), database.egress(env), EgressRule.to_entities(Entity.KUBE_APISERVER)],
    )
    return account
