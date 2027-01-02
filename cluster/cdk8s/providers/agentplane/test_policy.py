"""Exercise the generated CRDs through the policy authoring helpers."""

from uuid import UUID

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
        spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(grants=[Rule.storage_pool_read()])),
    )
    binding = PolicyBinding(
        scratch_chart,
        "binding",
        spec=git_owned_policy_binding_spec(
            subject=PolicyBindingSpecForProviderSubject(all_identities=True), policy_sets=["reader"]
        ),
    )
    assert policy.to_json()["spec"]["forProvider"]["grants"] == [{"readStoragePoolInventory": {}}]
    assert binding.to_json()["spec"] == {
        "forProvider": {"subject": {"allIdentities": True}, "policySetRefs": [{"name": "reader"}]},
        "referencePolicies": {"policySets": {"reader": {"resolve": "Always"}}},
    }


def test_own_volume_rule_pins_backend_uid(scratch_chart: Chart) -> None:
    uid = UUID("18a3ce80-7aa0-4538-9f78-7c1f4de972e8")
    policy = PolicySet(
        scratch_chart,
        "test-volume-grant",
        spec=PolicySetSpec(for_provider=PolicySetSpecForProvider(grants=[Rule.manage_own_volumes(pool_uids=[uid])])),
    )
    assert policy.to_json()["spec"]["forProvider"]["grants"] == [
        {"volume": {"operations": ["OPERATION_CREATE", "OPERATION_DELETE"], "poolUids": [str(uid)]}}
    ]


if __name__ == "__main__":
    pytest_bazel.main()
