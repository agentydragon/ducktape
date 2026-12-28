"""Exercise the generated CRDs through the policy authoring helpers."""

import pytest_bazel
from agentplane_m_policybinding_crds.works.allegedly.m.agentplane import (
    PolicyBinding,
    PolicyBindingSpecForProviderSubject,
)
from agentplane_m_policyset_crds.works.allegedly.m.agentplane import PolicySet, PolicySetSpec, PolicySetSpecForProvider
from cdk8s import Chart

from cluster.cdk8s.providers.agentplane.policy_binding import git_owned_policy_binding_spec
from cluster.cdk8s.providers.agentplane.policy_set import Rule


def test_all_identities_resolves_only_the_set(scratch_chart: Chart) -> None:
    policy = PolicySet(
        scratch_chart,
        "reader",
        spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(rules=[Rule.storage_pool_read()])),
    )
    binding = PolicyBinding(
        scratch_chart,
        "binding",
        spec=git_owned_policy_binding_spec(
            subject=PolicyBindingSpecForProviderSubject(all_identities=True), policy_sets=["reader"]
        ),
    )
    assert policy.to_json()["spec"]["forProvider"]["rules"] == [{"type": "storage_pool", "operations": ["read"]}]
    assert binding.to_json()["spec"] == {
        "forProvider": {"subject": {"allIdentities": True}, "policySets": ["reader"]},
        "referencePolicies": {"policySets": {"reader": {"resolve": "Always"}}},
    }


if __name__ == "__main__":
    pytest_bazel.main()
