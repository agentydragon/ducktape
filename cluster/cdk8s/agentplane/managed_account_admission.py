"""Limit Policy Controller credential writes to the ManagedServiceAccount record that owns them."""

from __future__ import annotations

from cdk8s_plus_34 import k8s
from constructs import Construct

from agentplane.crd_group import GROUP
from agentplane.subjects import ServiceAccountRef
from cluster.cdk8s.agentplane.kubernetes_account_ref import CREDENTIAL_PREFIX


def add_managed_account_admission(
    scope: Construct, *, namespace: str, controller: ServiceAccountRef, accounts_namespace: str
) -> None:
    """Admit credential writes only for the owning PostgreSQL account record."""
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
                        operations=["CREATE", "UPDATE", "DELETE"],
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
                k8s.Variable(name="credential", expression="request.operation == 'DELETE' ? oldObject : object"),
                k8s.Variable(name="ann", expression="variables.credential.metadata.?annotations.orValue({})"),
                k8s.Variable(name="labels", expression="variables.credential.metadata.?labels.orValue({})"),
                k8s.Variable(
                    name="account",
                    expression="variables.ann[?'policy.agentplane.allegedly.works/managed-service-account'].orValue('')",
                ),
                k8s.Variable(
                    name="uid",
                    expression="variables.labels[?'policy.agentplane.allegedly.works/managed-service-account-uid'].orValue('')",
                ),
            ],
            validations=[
                k8s.Validation(
                    expression=(
                        f"request.namespace == '{namespace}'"
                        " && variables.ann[?'policy.agentplane.allegedly.works/intent-source'].orValue('') == 'postgres'"
                        " && variables.labels[?'app.kubernetes.io/managed-by'].orValue('') == 'agentplane-policy-controller'"
                        f" && variables.labels[?'policy.agentplane.allegedly.works/policy-namespace'].orValue('') == '{namespace}'"
                        " && variables.uid.matches('^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$')"
                        " && variables.account != ''"
                        f" && variables.credential.metadata.name == '{CREDENTIAL_PREFIX}' + variables.account"
                        " && size(variables.credential.metadata.?ownerReferences.orValue([])) == 0"
                    ),
                    message="The Policy Controller writes only credentials owned by a PostgreSQL account record.",
                ),
                k8s.Validation(
                    expression=(
                        "request.operation != 'UPDATE'"
                        " || (oldObject.metadata.?annotations.orValue({})[?'policy.agentplane.allegedly.works/intent-source'].orValue('') == 'postgres'"
                        " && oldObject.metadata.?labels.orValue({})[?'policy.agentplane.allegedly.works/managed-service-account-uid'].orValue('') == variables.uid"
                        " && size(oldObject.metadata.?ownerReferences.orValue([])) == 0)"
                    ),
                    message="The Policy Controller cannot take over a foreign credential.",
                ),
                k8s.Validation(
                    expression=(
                        "request.operation == 'DELETE' || ("
                        "has(object.spec.source.kubernetesServiceAccount)"
                        f" && object.spec.source.kubernetesServiceAccount.namespace == '{accounts_namespace}'"
                        " && object.spec.source.kubernetesServiceAccount.name == variables.account)"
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
