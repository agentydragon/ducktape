"""Seal native registration writes during the authority handoff. Not installed by default."""

import json
from collections.abc import Set

from cdk8s_plus_34 import k8s
from constructs import Construct

from agentplane.crd_group import GROUP

POLICY = "agentplane-workload-registration-fence"


def add_workload_registration_fence(scope: Construct, *, namespaces: Set[str]) -> None:
    """Freeze all native registration writes in exactly these namespaces, including GC and status.

    This deliberately has no caller bypass. Certificate and Secret provisioning targets distinct
    resources; it is not fenced here. Keep the policy and binding while PostgreSQL is authoritative.
    """
    if not namespaces or "" in namespaces:
        raise ValueError("a workload registration fence requires explicit namespaces")
    k8s.KubeValidatingAdmissionPolicy(
        scope,
        POLICY,
        metadata=k8s.ObjectMeta(name=POLICY),
        spec=k8s.ValidatingAdmissionPolicySpec(
            failure_policy="Fail",
            match_constraints=k8s.MatchResources(
                resource_rules=[
                    k8s.NamedRuleWithOperations(
                        api_groups=[GROUP],
                        api_versions=["*"],
                        operations=["CREATE", "UPDATE", "DELETE"],
                        resources=["workloadcredentials", "workloadcredentials/*"],
                        scope="Namespaced",
                    )
                ]
            ),
            match_conditions=[
                k8s.MatchCondition(
                    name="registration-namespace", expression=f"request.namespace in {json.dumps(sorted(namespaces))}"
                )
            ],
            validations=[
                k8s.Validation(
                    expression="false", message="Native workload registrations are frozen for the authority handoff."
                )
            ],
        ),
    )
    k8s.KubeValidatingAdmissionPolicyBinding(
        scope,
        f"{POLICY}-binding",
        metadata=k8s.ObjectMeta(name=POLICY),
        spec=k8s.ValidatingAdmissionPolicyBindingSpec(policy_name=POLICY, validation_actions=["Deny"]),
    )
