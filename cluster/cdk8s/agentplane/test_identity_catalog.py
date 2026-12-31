"""Check rendered identities, account access, policy references and credential scope."""

from __future__ import annotations

from typing import Any

import pytest_bazel
from more_itertools import one

from cluster.cdk8s.agentplane import kubernetes_account_ref, mounted_settings, staging
from cluster.cdk8s.agentplane.actions_staging_policies import OPERATOR_ADMIN_SET
from cluster.cdk8s.agentplane.egress import BASIC_POLICY, KUBERNETES_HOST
from cluster.cdk8s.authentik.sso_providers import STAGING_IDENTITY_NAME

_RBAC_GROUP = "rbac.authorization.k8s.io"


def _of(docs: list[dict[str, Any]], kind: str) -> list[dict[str, Any]]:
    return [doc for doc in docs if doc["kind"] == kind]


def _names(docs: list[dict[str, Any]], kind: str) -> set[tuple[str, str]]:
    return {(doc["metadata"]["namespace"], doc["metadata"]["name"]) for doc in _of(docs, kind)}


def test_flux_bindings_name_rendered_policy_sets(staging_manifests: list[dict[str, Any]]) -> None:
    policy_sets = _names(staging_manifests, "PolicySet")
    bindings = _of(staging_manifests, "PolicyBinding")
    assert bindings
    for binding in bindings:
        namespace = binding["metadata"]["namespace"]
        names = [ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]]
        assert {(namespace, name) for name in names} <= policy_sets, binding["metadata"]
        assert binding["spec"]["referencePolicies"]["policySets"] == {name: {"resolve": "Always"} for name in names}, (
            binding["metadata"]
        )


def test_launch_presets_act_as_rendered_identities(staging_manifests: list[dict[str, Any]]) -> None:
    identities = _names(staging_manifests, "Identity")
    namespace = mounted_settings.environments(staging_manifests)["environment_service"]["policy_namespace"]
    for spec in mounted_settings.app(staging_manifests)["environment_preset_list"]:
        assert (namespace, spec["existing_identity"]) in identities, spec["name"]


def test_no_policy_set_carries_a_kubernetes_rule(staging_manifests: list[dict[str, Any]]) -> None:
    assert [
        (doc["metadata"]["name"], key)
        for doc in _of(staging_manifests, "PolicySet")
        for rule in doc["spec"]["forProvider"]["grants"]
        for key in rule
        if key.startswith("kubernetes")
    ] == []


def test_standing_callers_always_use_identity_policies_and_exact_account_grants(
    staging_manifests: list[dict[str, Any]],
) -> None:
    identities = _names(staging_manifests, "Identity")
    credentials = {
        doc["metadata"]["name"]: doc["spec"]["forProvider"]["source"]
        for doc in _of(staging_manifests, "EgressCredential")
    }

    # haku-agent acts as the `haku` preset's account and has none of its own.
    assert "k8s-account-haku-agent" not in credentials
    for name, account_name in (("claude-ai", "claude-ai"), ("haku-agent", "haku")):
        assert (staging.ENV.namespace, name) in identities
        binding = one(doc for doc in _of(staging_manifests, "PolicyBinding") if doc["metadata"]["name"] == name)
        assert binding["spec"]["forProvider"]["subject"] == {"identity": {"name": name}}
        selected = [ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]]
        assert "coinbase" in selected
        account = kubernetes_account_ref.account(staging.ENV.namespace, account_name)
        assert account.credential_name in selected
        assert credentials[account.credential_name] == {
            "kubernetesServiceAccount": {"name": account.name, "namespace": account.namespace}
        }


def test_retained_environment_launch_grant_is_bound_to_claude_ai(staging_manifests: list[dict[str, Any]]) -> None:
    name = "claude-ai-retained-environment-launch"
    holders = [
        doc["spec"]["forProvider"]["subject"]
        for doc in _of(staging_manifests, "PolicyBinding")
        if {"name": name} in doc["spec"]["forProvider"]["policySetRefs"]
    ]
    assert holders == [{"identity": {"name": "claude-ai"}}]
    policy = one(doc for doc in _of(staging_manifests, "PolicySet") if doc["metadata"]["name"] == name)
    grant = one(policy["spec"]["forProvider"]["grants"])["environment"]
    assert grant["environments"] == [{"boundIdentity": {"self": True}}]
    assert {"OPERATION_CREATE", "OPERATION_READ", "OPERATION_RESUME", "OPERATION_SUSPEND", "OPERATION_DELETE"} <= set(
        grant["operations"]
    )


def test_every_standing_registration_names_a_rendered_identity(staging_manifests: list[dict[str, Any]]) -> None:
    """Every standing registration staging declares acts as an Identity the policy namespace renders."""
    policy_namespace = mounted_settings.actions(staging_manifests)["policy_namespace"]
    identities = _names(staging_manifests, "Identity")
    registrations = _of(staging_manifests, "StandingWorkloadRegistration")
    assert registrations
    for registration in registrations:
        assert registration["spec"]["referencePolicies"]["identity"] == {"resolve": "Always"}
        identity = registration["spec"]["forProvider"]["identityName"]
        assert (policy_namespace, identity) in identities, registration["metadata"]


def test_only_reviewed_sets_apply_to_all_identities(staging_manifests: list[dict[str, Any]]) -> None:
    expected: dict[str, list[dict[str, Any]]] = {"storage-pool-read": [{"readStoragePoolInventory": {}}]}
    shared = []
    identities = _names(staging_manifests, "Identity")
    for binding in _of(staging_manifests, "PolicyBinding"):
        subject = binding["spec"]["forProvider"]["subject"]
        if subject == {"allIdentities": True}:
            assert "identity" not in binding["spec"]["referencePolicies"]
            name = one(binding["spec"]["forProvider"]["policySetRefs"])["name"]
            shared.append(name)
            policy = one(doc for doc in _of(staging_manifests, "PolicySet") if doc["metadata"]["name"] == name)
            assert policy["spec"]["forProvider"]["grants"] == expected[name]
            continue
        assert set(subject) == {"identity"}, binding["metadata"]["name"]
        if binding["metadata"]["name"] == OPERATOR_ADMIN_SET:
            # This recipient is created by the separate Authentik Workspace.
            assert subject == {"identity": {"name": STAGING_IDENTITY_NAME}}
            assert binding["spec"]["referencePolicies"]["identity"] == {"resolve": "IfNotPresent"}
            continue
        assert (binding["metadata"]["namespace"], subject["identity"]["name"]) in identities, binding["metadata"]
        assert binding["spec"]["referencePolicies"]["identity"] == {"resolve": "Always"}, binding["metadata"]
    assert sorted(shared) == sorted(expected)


def test_only_the_operator_binding_references_admin_grants(staging_manifests: list[dict[str, Any]]) -> None:
    admin_sets = {
        (doc["metadata"]["namespace"], doc["metadata"]["name"])
        for doc in _of(staging_manifests, "PolicySet")
        if any("admin" in grant for grant in doc["spec"]["forProvider"]["grants"])
    }
    assert admin_sets == {(staging.ENV.namespace, OPERATOR_ADMIN_SET)}
    holders = [
        (doc["metadata"]["namespace"], doc["metadata"]["name"])
        for doc in _of(staging_manifests, "PolicyBinding")
        if any(
            (doc["metadata"]["namespace"], ref["name"]) in admin_sets
            for ref in doc["spec"]["forProvider"]["policySetRefs"]
        )
    ]
    assert holders == [(staging.ENV.namespace, OPERATOR_ADMIN_SET)]


def test_policy_sets_follow_only_rendered_credentials(staging_manifests: list[dict[str, Any]]) -> None:
    credentials = _names(staging_manifests, "EgressCredential")
    for resource in _of(staging_manifests, "PolicySet"):
        spec = resource["spec"]
        names = {
            rule["credentialRef"]["name"]
            for grant in spec["forProvider"]["grants"]
            for rule in grant.values()
            if "credentialRef" in rule
        }
        namespace = resource["metadata"]["namespace"]
        assert spec.get("referencePolicies", {}).get("credentials", {}) == {
            name: {"resolve": "Always"} for name in names if (namespace, name) in credentials
        }, resource["metadata"]


def test_api_server_is_reached_only_as_rendered_accounts(staging_manifests: list[dict[str, Any]]) -> None:
    """`basic` holds no API server rule; every rule that does acts as an account the platform renders
    and is its account's one-rule use set. Every launch holds the shared account's use set.
    test_agent_rbac checks the proxy's effective impersonation permissions."""
    docs = staging_manifests
    policy_sets = {
        doc["metadata"]["name"]: [value for grant in doc["spec"]["forProvider"]["grants"] for value in grant.values()]
        for doc in _of(docs, "PolicySet")
    }
    assert not [rule for rule in policy_sets[BASIC_POLICY] if KUBERNETES_HOST in rule.get("hosts", [])]
    credentials = {
        doc["metadata"]["name"]: doc["spec"]["forProvider"]["source"] for doc in _of(docs, "EgressCredential")
    }
    accounts = _names(docs, "ServiceAccount")
    account_sets = set()
    for name, rules in policy_sets.items():
        for rule in rules:
            if KUBERNETES_HOST not in rule.get("hosts", []):
                continue
            source = credentials[rule["credentialRef"]["name"]]
            assert set(source) == {"kubernetesServiceAccount"}, name
            account = source["kubernetesServiceAccount"]
            assert (account["namespace"], account["name"]) in accounts, name
            assert (name, rules) == (rule["credentialRef"]["name"], [rule])
            account_sets.add(name)
    launches = mounted_settings.preset_launch_sets(docs)
    # Every preset's Identity holds the shared diagnostics account's use set.
    assert all(account_sets & set(sets) for sets in launches.values()), launches


if __name__ == "__main__":
    pytest_bazel.main()
