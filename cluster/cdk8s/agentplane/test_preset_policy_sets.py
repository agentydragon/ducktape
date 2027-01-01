"""Environment presets bind the Action policy sets their principals are meant to hold."""

from typing import Any

import pytest
import pytest_bazel

from cluster.cdk8s.agentplane import gaffer_archive, staging
from cluster.cdk8s.agentplane.actions_staging_policies import GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET
from cluster.cdk8s.agentplane.app_settings import environment_preset_named
from cluster.cdk8s.agentplane.egress import (
    BASELINE_POLICY,
    BUILDBUDDY_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    INFERENCE_ALL_MODELS_POLICY,
    PUBLIC_INTERNET_POLICY,
)
from cluster.cdk8s.agentplane.mounted_settings import preset_launch_sets
from cluster.cdk8s.testing.manifests import find_resource


def _holders(staging_manifests: list[dict[str, Any]], policy: str) -> set[str]:
    return {preset for preset, sets in preset_launch_sets(staging_manifests).items() if policy in sets}


def test_gitlab_git_writers_have_distinct_project_tokens(staging_manifests: list[dict[str, Any]]) -> None:
    for policy, owners in (
        ("finance-agent-agentplane", {"finance-agent"}),
        ("finance-agent-haku", {"haku"}),
        ("health-insurance-finance-agent", {"finance-agent"}),
    ):
        assert _holders(staging_manifests, policy) == owners


def test_no_launch_preset_grants_public_internet(staging_manifests: list[dict[str, Any]]) -> None:
    assert not _holders(staging_manifests, PUBLIC_INTERNET_POLICY)


def test_baseline_is_bound_to_the_intended_identities(staging_manifests: list[dict[str, Any]]) -> None:
    holders = {
        doc["metadata"]["name"]
        for doc in staging_manifests
        if doc["kind"] == "PolicyBinding" and {"name": BASELINE_POLICY} in doc["spec"]["forProvider"]["policySetRefs"]
    }
    assert holders == {"claude-ai", "finance-agent", "haku", "public-coder"}


def test_staging_no_longer_declares_or_binds_separate_diagnostics_sets(staging_manifests: list[dict[str, Any]]) -> None:
    retired = {"cluster-diagnostics", "k8s-account-shared-diagnostics"}
    for doc in staging_manifests:
        if doc["kind"] == "PolicySet":
            assert doc["metadata"]["name"] not in retired
        if doc["kind"] == "PolicyBinding":
            assert retired.isdisjoint(ref["name"] for ref in doc["spec"]["forProvider"]["policySetRefs"])
    for sets in preset_launch_sets(staging_manifests).values():
        assert retired.isdisjoint(sets)


def test_agents_can_list_alertmanager_alerts(staging_manifests: list[dict[str, Any]]) -> None:
    grants = find_resource(staging_manifests, "PolicySet", BASELINE_POLICY)["spec"]["forProvider"]["grants"]
    assert {
        "http": {
            "hosts": ["monitoring-alertmanager.monitoring.svc.cluster.local"],
            "methods": ["GET"],
            "paths": ["/api/v2/alerts"],
            "clusterInternal": True,
        }
    } in grants
    assert _holders(staging_manifests, BASELINE_POLICY) == {
        "finance-agent",
        "haku",
        "public-coder",
        "public-coder-ducktape",
        "public-coder-ducktape-ssd",
        "public-coder-threads",
    }
    for name in ("claude-ai", "haku"):
        binding = find_resource(staging_manifests, "PolicyBinding", name)
        assert {"name": BASELINE_POLICY} in binding["spec"]["forProvider"]["policySetRefs"]
    proxy = find_resource(staging_manifests, "CiliumNetworkPolicy", "egress-staging-credentials")
    assert {
        "toEndpoints": [
            {
                "matchLabels": {
                    "k8s:io.kubernetes.pod.namespace": "monitoring",
                    "alertmanager": "monitoring",
                    "app.kubernetes.io/name": "alertmanager",
                }
            }
        ],
        "toPorts": [{"ports": [{"port": "9093", "protocol": "TCP"}]}],
    } in proxy["spec"]["egress"]


def test_financial_api_grants_are_limited_to_finance_and_haku(staging_manifests: list[dict[str, Any]]) -> None:
    for policy in ("aiquota-read", "coinbase", "ovh-billing"):
        assert _holders(staging_manifests, policy) == {"finance-agent", "haku"}, policy


@pytest.mark.parametrize("policy", ["dashboard-spend-read", INFERENCE_ALL_MODELS_POLICY])
def test_policy_requires_an_explicit_grant(staging_manifests: list[dict[str, Any]], policy: str) -> None:
    find_resource(staging_manifests, "PolicySet", policy)
    assert not _holders(staging_manifests, policy)
    for doc in staging_manifests:
        if doc["kind"] == "PolicyBinding":
            assert policy not in doc["spec"]["forProvider"].get("policySets", []), doc["metadata"]["name"]


def test_plaid_postgres_is_granted_only_to_finance_and_haku_presets(staging_manifests: list[dict[str, Any]]) -> None:
    assert _holders(staging_manifests, "plaid-postgres-read") == {"finance-agent", "haku"}


def test_public_coder_presets_can_read_gaffer_archives(staging_manifests: list[dict[str, Any]]) -> None:
    assert _holders(staging_manifests, gaffer_archive.NAME) == {
        "public-coder",
        "public-coder-ducktape",
        "public-coder-ducktape-ssd",
        "public-coder-threads",
    }


def test_gaffer_write_policies_are_finance_agent_only(staging_manifests: list[dict[str, Any]]) -> None:
    assert _holders(staging_manifests, GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET) == {"finance-agent"}


def test_haku_preset_keeps_downloads_and_its_two_llm_routes(staging_manifests: list[dict[str, Any]]) -> None:
    binding = find_resource(staging_manifests, "PolicyBinding", "haku")
    assert binding["spec"]["forProvider"]["subject"] == {"identityName": "haku"}
    selected = [ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]]
    assert "github-downloads" in selected
    assert {policy for policy in selected if policy.startswith("llm-routes-")} == {
        "llm-routes-anthropic",
        "llm-routes-local",
    }


def test_ducktape_presets_keep_fork_and_remote_build_contract(staging_manifests: list[dict[str, Any]]) -> None:
    assert staging.ENV.app is not None
    cfg = staging.ENV.app.config
    launches = preset_launch_sets(staging_manifests)
    expected_policies = {GITHUB_AGENTYDRAGON_AGENT_POLICY, BASELINE_POLICY, BUILDBUDDY_POLICY}
    for name in ("public-coder-ducktape", "public-coder-ducktape-ssd", "public-coder-threads"):
        preset = environment_preset_named(cfg, name)
        assert expected_policies <= set(launches[name]), name
        session = cfg.session_presets[preset.session_preset]
        assert "agent-fork" in session.setup_script, name
        assert "remote.pushDefault" in session.setup_script, name
        assert "buildbuddy.remote-bazel-remote-name" in session.setup_script, name
    assert environment_preset_named(cfg, "public-coder-ducktape").workspace.pool_name == "hdd-local"
    ssd = environment_preset_named(cfg, "public-coder-ducktape-ssd")
    assert ssd.workspace.pool_name == ssd.harness_store.pool_name == "ssd-local"


def test_staging_grants_no_organization_haiku_route(staging_manifests: list[dict[str, Any]]) -> None:
    route = "anthropic-api/ant-messages/claude-haiku-5-5"
    matching_sets = {
        doc["metadata"]["name"]
        for doc in staging_manifests
        if doc["kind"] == "PolicySet"
        and any(route in grant.get("llmRoute", {}).get("names", []) for grant in doc["spec"]["forProvider"]["grants"])
    }
    assert not matching_sets
    assert not any(
        doc["kind"] == "PolicySet" and doc["metadata"]["name"] == "llm-routes-haiku-canary" for doc in staging_manifests
    )
    bindings = [
        doc["spec"]["forProvider"]["subject"]
        for doc in staging_manifests
        if doc["kind"] == "PolicyBinding"
        and any(ref.get("name") == "llm-routes-haiku-canary" for ref in doc["spec"]["forProvider"]["policySetRefs"])
    ]
    assert not bindings


def test_threads_adds_guidance_to_the_full_ducktape_workspace() -> None:
    assert staging.ENV.app is not None
    cfg = staging.ENV.app.config
    ducktape = cfg.session_presets[environment_preset_named(cfg, "public-coder-ducktape").session_preset]
    threads = cfg.session_presets[environment_preset_named(cfg, "public-coder-threads").session_preset]
    assert threads.setup_script == ducktape.setup_script
    assert threads.instructions.startswith(ducktape.instructions)
    assert "threads__PostThreadMessage" in threads.instructions.removeprefix(ducktape.instructions)


def test_postscanmail_is_granted_to_haku_accounts(staging_manifests: list[dict[str, Any]]) -> None:
    for name in ("haku", "claude-ai"):
        binding = find_resource(staging_manifests, "PolicyBinding", name)
        assert "postscanmail-read" in [ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]]
    assert _holders(staging_manifests, "postscanmail-read") == {"haku"}


if __name__ == "__main__":
    pytest_bazel.main()
