"""Environment presets bind the Action policy sets their principals are meant to hold."""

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
    BUILDBUDDY_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    GITHUB_CLONE_POLICY,
    INFERENCE_ALL_MODELS_POLICY,
    PUBLIC_INTERNET_POLICY,
)
from cluster.cdk8s.testing.manifests import find_resource


def test_gitlab_git_writers_have_distinct_project_tokens() -> None:
    app = staging.ENV.app
    assert app is not None
    for policy, owners in (
        ("finance-agent-agentplane", {"finance-agent"}),
        ("finance-agent-haku", {"haku"}),
        ("health-insurance-finance-agent", {"finance-agent"}),
    ):
        assert {
            preset.name for preset in app.config.environment_preset_list if policy in preset.new_identity.policy_sets
        } == owners


def test_no_launch_preset_grants_public_internet() -> None:
    env = staging.ENV
    assert env.app is not None
    for preset in env.app.config.environment_preset_list:
        assert PUBLIC_INTERNET_POLICY not in preset.new_identity.policy_sets, preset.name


def test_financial_api_grants_are_limited_to_finance_and_haku() -> None:
    env = staging.ENV
    assert env.app is not None
    for policy in ("aiquota-read", "coinbase", "ovh-billing"):
        holders = {
            preset.name
            for preset in env.app.config.environment_preset_list
            if policy in preset.new_identity.policy_sets
        }
        assert holders == {"finance-agent", "haku"}, policy


@pytest.mark.parametrize("policy", ["dashboard-spend-read", INFERENCE_ALL_MODELS_POLICY])
def test_policy_requires_an_explicit_grant(staging_manifests: list[dict[str, Any]], policy: str) -> None:
    find_resource(staging_manifests, "PolicySet", policy)
    assert staging.ENV.app is not None
    for preset in staging.ENV.app.config.environment_preset_list:
        assert policy not in preset.new_identity.policy_sets, preset.name
    for doc in staging_manifests:
        if doc["kind"] == "PolicyBinding":
            assert policy not in doc["spec"]["forProvider"].get("policySets", []), doc["metadata"]["name"]


def test_plaid_postgres_is_granted_only_to_finance_and_haku_presets() -> None:
    config = staging.ENV.app
    assert config is not None
    assert {
        preset.name
        for preset in config.config.environment_preset_list
        if "plaid-postgres-read" in preset.new_identity.policy_sets
    } == {"finance-agent", "haku"}


def test_public_coder_presets_can_read_gaffer_archives() -> None:
    env = staging.ENV
    assert env.app is not None
    holders = {
        preset.name
        for preset in env.app.config.environment_preset_list
        if gaffer_archive.NAME in preset.new_identity.policy_sets
    }
    assert holders == {"public-coder", "public-coder-ducktape", "public-coder-ducktape-ssd", "public-coder-threads"}


def test_gaffer_write_policies_are_finance_agent_only() -> None:
    assert staging.ENV.app is not None
    cfg = staging.ENV.app.config
    assert {
        preset.name
        for preset in cfg.environment_preset_list
        if GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET in preset.new_identity.policy_sets
    } == {"finance-agent"}


def test_haku_preset_binds_what_its_account_binding_names(staging_manifests: list[dict[str, Any]]) -> None:
    """The Haku preset covers every Action set the `haku-agent` binding names, plus Haku's one
    write. The binding is the reviewed bundle; a launch's Identity has its own binding, so the
    preset spells out what that Environment receives."""
    binding = find_resource(staging_manifests, "PolicyBinding", "haku-agent")
    assert staging.ENV.app is not None
    preset = environment_preset_named(staging.ENV.app.config, "haku").new_identity.policy_sets
    assert len(preset) == len(set(preset))
    action_sets = {
        doc["metadata"]["name"]
        for doc in staging_manifests
        if doc["kind"] == "PolicySet" and any("autoApprove" in rule for rule in doc["spec"]["forProvider"]["grants"])
    }
    bound = {ref["name"] for ref in binding["spec"]["forProvider"]["policySetRefs"]} & action_sets
    assert DUCKTAPE_PR_FAILED_JOBS_SET not in bound
    assert set(preset) & action_sets == bound | {DUCKTAPE_PR_FAILED_JOBS_SET}


def test_ducktape_presets_keep_fork_and_remote_build_contract() -> None:
    assert staging.ENV.app is not None
    cfg = staging.ENV.app.config
    expected_policies = {GITHUB_AGENTYDRAGON_AGENT_POLICY, GITHUB_CLONE_POLICY, BUILDBUDDY_POLICY}
    for name in ("public-coder-ducktape", "public-coder-ducktape-ssd", "public-coder-threads"):
        preset = environment_preset_named(cfg, name)
        assert expected_policies <= set(preset.new_identity.policy_sets), name
        session = cfg.session_presets[preset.session_preset]
        assert "agent-fork" in session.setup_script, name
        assert "remote.pushDefault" in session.setup_script, name
        assert "buildbuddy.remote-bazel-remote-name" in session.setup_script, name
    assert environment_preset_named(cfg, "public-coder-ducktape").workspace.pool_name == "hdd-local"
    ssd = environment_preset_named(cfg, "public-coder-ducktape-ssd")
    assert ssd.workspace.pool_name == ssd.harness_store.pool_name == "ssd-local"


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
    assert staging.ENV.app is not None
    assert {
        preset.name
        for preset in staging.ENV.app.config.environment_preset_list
        if "postscanmail-read" in preset.new_identity.policy_sets
    } == {"haku"}


if __name__ == "__main__":
    pytest_bazel.main()
