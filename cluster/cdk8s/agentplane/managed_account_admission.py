"""Limit Policy Controller credential writes to the ManagedServiceAccount controlling them."""

from __future__ import annotations

from cdk8s_plus_34 import k8s
from constructs import Construct

from agentplane.crd_group import GROUP
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s.agentplane.kubernetes_account_ref import CREDENTIAL_PREFIX


def add_managed_account_admission(
    scope: Construct, *, namespace: str, controller: ServiceAccountRef, accounts_namespace: str
) -> None:
    """Admit credential writes only for the owning ManagedServiceAccount."""
    name = f"{namespace}-managed-account-use"
    # The objects reach CEL as plain maps: a missing key is an error, so optional fields are read
    # with `?`.
    k8s.KubeValidatingAdmissionPolicy(
        scope,
        "managed-account-use-admission",
        metadata=k8s.ObjectMeta(name=name),
        spec=k8s.ValidatingAdmissionPolicySpec(
            failure_policy="Fail",
            match_constraints=k8s.MatchResources(
                resource_rules=[
                    k8s.NamedRuleWithOperations(
                        api_groups=[GROUP],
                        api_versions=["*"],
                        operations=["CREATE", "UPDATE"],
                        resources=["egresscredentials"],
                    )
                ]
            ),
            match_conditions=[
                k8s.MatchCondition(
                    name="policy-controller",
                    expression=(
                        f"request.userInfo.username == 'system:serviceaccount:{controller.namespace}:{controller.name}'"
                    ),
                )
            ],
            variables=[
                k8s.Variable(name="owners", expression="object.metadata.?ownerReferences.orValue([])"),
                k8s.Variable(
                    name="owned",
                    expression=(
                        "size(variables.owners) == 1"
                        f" && variables.owners[0].apiVersion == '{GROUP}/v1alpha1'"
                        " && variables.owners[0].kind == 'ManagedServiceAccount'"
                        " && variables.owners[0].?controller.orValue(false)"
                    ),
                ),
                # Guarded: read only once `owned` holds.
                k8s.Variable(name="owner", expression="variables.owners[0]"),
            ],
            validations=[
                k8s.Validation(
                    expression=f"variables.owned && object.metadata.name == '{CREDENTIAL_PREFIX}' + variables.owner.name",
                    message=(
                        "The Policy Controller writes only a ManagedServiceAccount's use, named for and"
                        " controlled by that account alone."
                    ),
                ),
                k8s.Validation(
                    expression=(
                        "!variables.owned || request.operation != 'UPDATE'"
                        " || oldObject.metadata.?ownerReferences.orValue([]).exists(r,"
                        " r.uid == variables.owner.uid && r.?controller.orValue(false))"
                    ),
                    message="The Policy Controller never takes over an object its ManagedServiceAccount did not control.",
                ),
                # The CRD pins a kubernetesServiceAccount credential's one target and prunes
                # unknown fields.
                k8s.Validation(
                    expression=(
                        "!variables.owned || ("
                        "has(object.spec.source.kubernetesServiceAccount)"
                        f" && object.spec.source.kubernetesServiceAccount.namespace == '{accounts_namespace}'"
                        " && object.spec.source.kubernetesServiceAccount.name == variables.owner.name)"
                    ),
                    message="A managed account's EgressCredential acts as that account's ServiceAccount.",
                ),
            ],
        ),
    )
    k8s.KubeValidatingAdmissionPolicyBinding(
        scope,
        "managed-account-use-admission-binding",
        metadata=k8s.ObjectMeta(name=name),
        spec=k8s.ValidatingAdmissionPolicyBindingSpec(policy_name=name, validation_actions=["Deny"]),
    )
