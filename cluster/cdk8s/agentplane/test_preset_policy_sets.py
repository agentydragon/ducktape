"""Environment presets bind the Action policy sets their principals are meant to hold."""

import json
from collections import Counter
from typing import Any

import pytest
import pytest_bazel

from cluster.cdk8s.agentplane import gaffer_archive, kubernetes_account_ref, staging
from cluster.cdk8s.agentplane.actions_staging_policies import (
    DUCKTAPE_PR_FAILED_JOBS_SET,
    GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET,
)
from cluster.cdk8s.agentplane.app_settings import environment_preset_named
from cluster.cdk8s.agentplane.egress import (
    BASELINE_POLICY,
    BUILDBUDDY_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    GITHUB_CLONE_POLICY,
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


def test_baseline_grants_and_holders(staging_manifests: list[dict[str, Any]]) -> None:
    legacy = {
        "alertmanager-reads",
        "basic",
        "github-actions-logs",
        "github-clone",
        "github-identity-reads",
        "packages",
        "public-coder-pr-visuals",
        "ssh-reads",
    }

    def grants(policy: str) -> list[str]:
        return [
            json.dumps(rule, sort_keys=True)
            for rule in find_resource(staging_manifests, "PolicySet", policy)["spec"]["forProvider"]["grants"]
        ]

    assert Counter(grants(BASELINE_POLICY)) == Counter(rule for policy in legacy for rule in grants(policy))
    holders = set()
    for doc in staging_manifests:
        if doc["kind"] != "PolicyBinding":
            continue
        sets = {ref["name"] for ref in doc["spec"]["forProvider"]["policySetRefs"]}
        assert (BASELINE_POLICY in sets) == bool(legacy & sets), doc["metadata"]["name"]
        if BASELINE_POLICY in sets:
            assert legacy - {"public-coder-pr-visuals"} <= sets, doc["metadata"]["name"]
            holders.add(doc["metadata"]["name"])
    assert holders == {"claude-ai", "finance-agent", "haku", "haku-agent", "public-coder"}


def test_agents_can_list_alertmanager_alerts(staging_manifests: list[dict[str, Any]]) -> None:
    policy = "alertmanager-reads"
    grant = find_resource(staging_manifests, "PolicySet", policy)["spec"]["forProvider"]["grants"]
    assert grant == [
        {
            "http": {
                "hosts": ["monitoring-alertmanager.monitoring.svc.cluster.local"],
                "methods": ["GET"],
                "paths": ["/api/v2/alerts"],
                "clusterInternal": True,
            }
        }
    ]
    assert _holders(staging_manifests, policy) == {
        "finance-agent",
        "haku",
        "public-coder",
        "public-coder-ducktape",
        "public-coder-ducktape-ssd",
        "public-coder-threads",
    }
    for name in ("claude-ai", "haku-agent"):
        binding = find_resource(staging_manifests, "PolicyBinding", name)
        assert {"name": policy} in binding["spec"]["forProvider"]["policySetRefs"]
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


def test_haku_preset_binds_what_its_account_binding_names(staging_manifests: list[dict[str, Any]]) -> None:
    """The haku preset's Identity covers every Action set the `haku-agent` binding names, plus Haku's one
    write. The haku-agent binding is the reviewed bundle; the preset's Identity has its own binding."""
    binding = find_resource(staging_manifests, "PolicyBinding", "haku-agent")
    preset = preset_launch_sets(staging_manifests)["haku"]
    assert len(preset) == len(set(preset))
    action_sets = {
        doc["metadata"]["name"]
        for doc in staging_manifests
        if doc["kind"] == "PolicySet" and any("autoApprove" in rule for rule in doc["spec"]["forProvider"]["grants"])
    }
    bound = {ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]} & action_sets
    assert DUCKTAPE_PR_FAILED_JOBS_SET not in bound
    assert set(preset) & action_sets == bound | {DUCKTAPE_PR_FAILED_JOBS_SET}


def test_ducktape_presets_keep_fork_and_remote_build_contract(staging_manifests: list[dict[str, Any]]) -> None:
    assert staging.ENV.app is not None
    cfg = staging.ENV.app.config
    launches = preset_launch_sets(staging_manifests)
    expected_policies = {GITHUB_AGENTYDRAGON_AGENT_POLICY, GITHUB_CLONE_POLICY, BUILDBUDDY_POLICY}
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


def test_organization_haiku_route_has_only_the_canary_binding(staging_manifests: list[dict[str, Any]]) -> None:
    route = "anthropic-api/ant-messages/claude-haiku-5-5"
    matching_sets = {
        doc["metadata"]["name"]
        for doc in staging_manifests
        if doc["kind"] == "PolicySet"
        and any(route in grant.get("llmRoute", {}).get("names", []) for grant in doc["spec"]["forProvider"]["grants"])
    }
    assert matching_sets == {"llm-routes-haiku-canary"}
    bindings = [
        doc["spec"]["forProvider"]["subject"]
        for doc in staging_manifests
        if doc["kind"] == "PolicyBinding"
        and any(ref.get("name") in matching_sets for ref in doc["spec"]["forProvider"]["policySetRefs"])
    ]
    assert bindings == [{"identity": {"name": "public-coder"}}]


def test_threads_adds_guidance_to_the_full_ducktape_workspace() -> None:
    assert staging.ENV.app is not None
    cfg = staging.ENV.app.config
    ducktape = cfg.session_presets[environment_preset_named(cfg, "public-coder-ducktape").session_preset]
    threads = cfg.session_presets[environment_preset_named(cfg, "public-coder-threads").session_preset]
    assert threads.setup_script == ducktape.setup_script
    assert threads.instructions.startswith(ducktape.instructions)
    assert "threads__PostThreadMessage" in threads.instructions.removeprefix(ducktape.instructions)


def test_haku_and_claude_account_policy_order(staging_manifests: list[dict[str, Any]]) -> None:
    bindings = {
        doc["metadata"]["name"]: [ref["name"] for ref in doc["spec"]["forProvider"]["policySetRefs"]]
        for doc in staging_manifests
        if doc["kind"] == "PolicyBinding" and doc["metadata"]["name"] in {"haku-agent", "claude-ai"}
    }
    claude_only = {
        "buildbuddy",
        "mimir-reads",
        kubernetes_account_ref.account(staging.ENV.namespace, "claude-ai").credential_name,
    }
    haku_only = {"cluster-diagnostics", "ovh-billing"}
    haku, claude = bindings["haku-agent"], bindings["claude-ai"]
    haku_account_use = kubernetes_account_ref.account(staging.ENV.namespace, "haku").credential_name
    claude_account_use = kubernetes_account_ref.account(staging.ENV.namespace, "claude-ai").credential_name
    assert len(haku) == len(set(haku))
    assert len(claude) == len(set(claude))
    assert set(claude) - set(haku) == claude_only
    assert set(haku) - set(claude) == {haku_account_use} | haku_only
    assert haku[-1] == haku_account_use
    assert claude[-1] == claude_account_use
    assert [policy for policy in claude if policy not in claude_only] == [
        policy for policy in haku if policy != haku_account_use and policy not in haku_only
    ]


def test_postscanmail_is_granted_to_haku_accounts(staging_manifests: list[dict[str, Any]]) -> None:
    for name in ("haku-agent", "claude-ai"):
        binding = find_resource(staging_manifests, "PolicyBinding", name)
        assert "postscanmail-read" in [ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]]
    assert _holders(staging_manifests, "postscanmail-read") == {"haku"}


if __name__ == "__main__":
    pytest_bazel.main()
