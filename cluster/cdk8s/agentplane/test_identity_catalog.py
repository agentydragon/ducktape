"""Relations the staging policy catalog holds: what each binding, grant and role set names exists,
and the Policy Controller may bind every role a role set names."""

from __future__ import annotations

from collections.abc import Callable
from typing import Any

import pytest
import pytest_bazel
from cdk8s import App
from more_itertools import one

from cluster.cdk8s import agent_access_profiles
from cluster.cdk8s.agent_rbac_test_support import Permission, Rbac, uncovered
from cluster.cdk8s.agentplane import (
    actions,
    binding_delegation,
    egress,
    kubernetes_account_ref,
    mounted_settings,
    policy_controller,
    staging,
)
from cluster.cdk8s.agentplane.actions_staging_policies import COMMON_GITHUB_READ_SET
from cluster.cdk8s.agentplane.egress import BASIC_POLICY, KUBERNETES_HOST
from cluster.cdk8s.api_objects import api_objects_in
from cluster.cdk8s.public_coder import egress as public_coder_egress
from cluster.cdk8s.testing.manifests import find_resource

_RBAC_GROUP = "rbac.authorization.k8s.io"


def _of(docs: list[dict[str, Any]], kind: str) -> list[dict[str, Any]]:
    return [doc for doc in docs if doc["kind"] == kind]


def _names(docs: list[dict[str, Any]], kind: str) -> set[tuple[str, str]]:
    return {(doc["metadata"]["namespace"], doc["metadata"]["name"]) for doc in _of(docs, kind)}


def test_flux_bindings_and_launches_name_rendered_policy_sets(staging_manifests: list[dict[str, Any]]) -> None:
    policy_sets = _names(staging_manifests, "PolicySet")
    bindings = _of(staging_manifests, "PolicyBinding")
    assert bindings
    for binding in bindings:
        namespace = binding["metadata"]["namespace"]
        names = binding["spec"]["forProvider"]["policySets"]
        assert {(namespace, name) for name in names} <= policy_sets, binding["metadata"]
        assert binding["spec"]["referencePolicies"]["policySets"] == {name: {"resolve": "Always"} for name in names}, (
            binding["metadata"]
        )

    config = mounted_settings.app(staging_manifests)
    environments = mounted_settings.environments(staging_manifests)
    namespace = environments["environment_service"]["policy_namespace"]
    for spec in config["sandbox_preset_list"]:
        assert {(namespace, name) for name in spec["policy_sets"]} <= policy_sets, spec["name"]


def test_no_policy_set_carries_a_kubernetes_rule(staging_manifests: list[dict[str, Any]]) -> None:
    assert _of(staging_manifests, "KubernetesRoleSet")
    assert [
        (doc["metadata"]["name"], rule["type"])
        for doc in _of(staging_manifests, "PolicySet")
        for rule in doc["spec"]["forProvider"]["rules"]
        if rule["type"].startswith("kubernetes_")
    ] == []


def test_standing_callers_always_use_identity_policies_and_exact_account_grants(
    staging_manifests: list[dict[str, Any]],
) -> None:
    expected_role_set_rules = {
        "coinbase": [
            {
                "namespaces": [staging.ENV.namespace],
                "role": {"kind": "Role", "name": "claude-ai-coinbase-reader"},
                "type": "role_binding",
            }
        ],
        "plaid-diagnostics": [
            {
                "namespaces": ["plaid-mcp"],
                "role": {"kind": "Role", "name": "plaid-finance-diagnostics-reader"},
                "type": "role_binding",
            }
        ],
    }
    identities = _names(staging_manifests, "Identity")
    role_sets = {
        doc["metadata"]["name"]: doc["spec"]["forProvider"]["rules"]
        for doc in _of(staging_manifests, "KubernetesRoleSet")
    }
    credentials = {
        doc["metadata"]["name"]: doc["spec"]["forProvider"]["source"]
        for doc in _of(staging_manifests, "EgressCredential")
    }
    grants = _of(staging_manifests, "ServiceAccountGrant")

    # haku-agent acts as the `haku` preset's account and has none of its own.
    assert "k8s-account-haku-agent" not in credentials
    for name, account_name in (("claude-ai", "claude-ai"), ("haku-agent", "haku")):
        assert (staging.ENV.namespace, name) in identities
        binding = one(doc for doc in _of(staging_manifests, "PolicyBinding") if doc["metadata"]["name"] == name)
        assert binding["spec"]["forProvider"]["subject"] == {"identity": {"name": name}}
        selected = binding["spec"]["forProvider"]["policySets"]
        assert "coinbase-identity" in selected
        account = kubernetes_account_ref.account(staging.ENV.namespace, account_name)
        assert account.credential_name in selected
        assert credentials[account.credential_name] == {
            "kubernetesServiceAccount": {"name": account.name, "namespace": account.namespace}
        }
        grant = one(
            doc
            for doc in grants
            if doc["spec"]["forProvider"]["serviceAccount"] == {"name": account.name, "namespace": account.namespace}
        )
        if name == "claude-ai":
            expected_role_sets = {*expected_role_set_rules, agent_access_profiles.CLAUDE_AI_STATIC_ROLE_SET}
            assert set(grant["spec"]["forProvider"]["roleSets"]) == expected_role_sets
        assert {name: role_sets[name] for name in expected_role_set_rules} == expected_role_set_rules


def test_openclaw_identity_and_grants(staging_manifests: list[dict[str, Any]]) -> None:
    """The paused OpenClaw backend keeps its reviewed Identity grants in either policy rendering."""
    identity = public_coder_egress.OPENCLAW.identity
    assert (staging.ENV.namespace, identity) in _names(staging_manifests, "Identity")
    assert {
        binding["metadata"]["name"]: binding["spec"]["forProvider"]["policySets"]
        for binding in _of(staging_manifests, "PolicyBinding")
        if binding["metadata"]["namespace"] == staging.ENV.namespace
        and binding["spec"]["forProvider"]["subject"] == {"identity": {"name": identity}}
    } == {
        public_coder_egress.POLICY: [
            public_coder_egress.POLICY,
            egress.INFERENCE_EXPERIMENTS_POLICY,
            egress.PUBLIC_INTERNET_POLICY,
        ],
        "public-coder-openclaw-actions": [COMMON_GITHUB_READ_SET],
    }
    policy = find_resource(staging_manifests, "PolicySet", public_coder_egress.POLICY, namespace=staging.ENV.namespace)
    actions_host = actions.service(staging.ENV.namespace).fqdn
    [rule] = [rule for rule in policy["spec"]["forProvider"]["rules"] if actions_host in rule.get("hosts", [])]
    assert "credentialRef" not in rule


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


def test_every_binding_follows_a_rendered_identity(staging_manifests: list[dict[str, Any]]) -> None:
    bindings = _of(staging_manifests, "PolicyBinding")
    assert bindings
    identities = _names(staging_manifests, "Identity")
    for binding in bindings:
        subject = binding["spec"]["forProvider"]["subject"]
        assert set(subject) == {"identity"}, binding["metadata"]["name"]
        assert (binding["metadata"]["namespace"], subject["identity"]["name"]) in identities, binding["metadata"]
        assert binding["spec"]["referencePolicies"]["identity"] == {"resolve": "Always"}, binding["metadata"]


def test_every_grant_follows_rendered_role_sets_and_names_a_rendered_account(
    staging_manifests: list[dict[str, Any]],
) -> None:
    grants = _of(staging_manifests, "ServiceAccountGrant")
    assert grants
    role_sets = _names(staging_manifests, "KubernetesRoleSet")
    accounts = _names(staging_manifests, "ServiceAccount")
    for grant in grants:
        namespace = grant["metadata"]["namespace"]
        names = grant["spec"]["forProvider"]["roleSets"]
        assert {(namespace, name) for name in names} <= role_sets, grant["metadata"]
        assert grant["spec"]["referencePolicies"]["roleSets"] == {name: {"resolve": "Always"} for name in names}, grant[
            "metadata"
        ]
        account = grant["spec"]["forProvider"]["serviceAccount"]
        assert (account["namespace"], account["name"]) in accounts, grant["metadata"]


def test_policy_sets_follow_only_rendered_credentials(staging_manifests: list[dict[str, Any]]) -> None:
    credentials = _names(staging_manifests, "EgressCredential")
    for resource in _of(staging_manifests, "PolicySet"):
        spec = resource["spec"]
        names = {rule["credentialRef"]["name"] for rule in spec["forProvider"]["rules"] if "credentialRef" in rule}
        namespace = resource["metadata"]["namespace"]
        assert spec.get("referencePolicies", {}).get("credentials", {}) == {
            name: {"resolve": "Always"} for name in names if (namespace, name) in credentials
        }, resource["metadata"]


def test_api_server_is_reached_only_as_rendered_accounts(staging_manifests: list[dict[str, Any]]) -> None:
    """`basic` holds no API server rule; every rule that does acts as an account the platform renders
    and is its account's one-rule use set. Every launch holds the shared account's use set.
    test_agent_rbac checks the proxy's effective impersonation permissions."""
    docs = staging_manifests
    policy_sets = {doc["metadata"]["name"]: doc["spec"]["forProvider"]["rules"] for doc in _of(docs, "PolicySet")}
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
    presets = mounted_settings.app(docs)["sandbox_preset_list"]
    # Every preset grants the shared diagnostics account's use set.
    assert all(account_sets & set(spec["policy_sets"]) for spec in presets), presets


@pytest.fixture(scope="module")
def external_delegation(scratch_app_factory: Callable[[], App]) -> list[dict[str, Any]]:
    app = scratch_app_factory()
    charts = binding_delegation.external_charts(staging.ENV, staging.ASSIGNABLE_GRANTS)
    return [obj.to_json() for build in charts.values() for obj in api_objects_in(build(app))]


def test_external_delegation_is_separate_from_the_app(
    staging_manifests: list[dict[str, Any]], external_delegation: list[dict[str, Any]]
) -> None:
    # An absent external namespace must not fail the app Kustomization's apply.
    for kind in ("Role", "RoleBinding"):
        assert _names(staging_manifests, kind).isdisjoint(_names(external_delegation, kind))


def test_controller_may_bind_every_role_a_role_set_names(
    staging_manifests: list[dict[str, Any]], external_delegation: list[dict[str, Any]]
) -> None:
    rbac = Rbac([*staging_manifests, *external_delegation])
    subject = {("ServiceAccount", policy_controller.NAME, staging.ENV.namespace)}
    direct = rbac.subjects(subject)
    bindable = {
        permission
        for permission in direct
        if permission.api_group == _RBAC_GROUP
        and permission.verb == "bind"
        and permission.resource in {"roles", "clusterroles"}
    }
    assert all(permission.name is not None for permission in bindable), "bind grants must name their roles"
    needed = {
        Permission(role.namespace, _RBAC_GROUP, "roles" if role.kind == "Role" else "clusterroles", "bind", role.name)
        for name in rbac.role_sets
        for role in rbac.set_roles(name)
    }
    assert needed
    assert not uncovered(needed, bindable)
    # Other namespaces delegate exactly the named Roles assigned by the catalog.
    assert {p for p in Rbac(external_delegation).subjects(subject) if p.verb in {"bind", "*"}} == {
        p for p in needed if p.resource == "roles" and p.namespace != staging.ENV.namespace
    }


if __name__ == "__main__":
    pytest_bazel.main()
