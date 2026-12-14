"""Sandbox presets bind the Action policy sets their principals are meant to hold."""

from typing import Any

import pytest
import pytest_bazel

from cluster.cdk8s.agentplane import gaffer_archive, kubernetes_account_ref, staging
from cluster.cdk8s.agentplane.actions_staging_policies import (
    DUCKTAPE_PR_FAILED_JOBS_SET,
    GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET,
)
from cluster.cdk8s.agentplane.egress import (
    BASIC_POLICY,
    BUILDBUDDY_POLICY,
    GITHUB_AGENTYDRAGON_AGENT_POLICY,
    GITHUB_CLONE_POLICY,
    PUBLIC_INTERNET_POLICY,
)
from cluster.cdk8s.testing.manifests import find_resource


@pytest.mark.parametrize("identity_catalog", [False, True])
def test_gitlab_git_writers_have_distinct_project_tokens(identity_catalog: bool) -> None:
    app = staging.environment(identity_catalog=identity_catalog).app
    assert app is not None
    for policy, owners in (("finance-agent-agentplane", {"finance-agent"}), ("finance-agent-haku", {"haku"})):
        assert {name for name, preset in app.config.sandbox_presets.items() if policy in preset.policy_sets} == owners


@pytest.mark.parametrize("identity_catalog", [False, True])
def test_no_launch_preset_grants_public_internet(identity_catalog: bool) -> None:
    env = staging.environment(identity_catalog=identity_catalog)
    assert env.app is not None
    for name, preset in env.app.config.sandbox_presets.items():
        assert PUBLIC_INTERNET_POLICY not in preset.policy_sets, name


@pytest.mark.parametrize("identity_catalog", [False, True])
def test_financial_api_grants_are_limited_to_finance_and_haku(identity_catalog: bool) -> None:
    env = staging.environment(identity_catalog=identity_catalog)
    assert env.app is not None
    suffix = "" if identity_catalog else "-identity"
    for policy in ("aiquota-read", f"coinbase{suffix}", f"ovh-billing{suffix}", f"plaid-diagnostics{suffix}"):
        holders = {name for name, preset in env.app.config.sandbox_presets.items() if policy in preset.policy_sets}
        assert holders == {"finance-agent", "haku"}, policy


@pytest.mark.parametrize("identity_catalog", [False, True])
def test_plaid_postgres_is_granted_only_to_finance_preset(identity_catalog: bool) -> None:
    config = staging.environment(identity_catalog=identity_catalog).app
    assert config is not None
    assert {
        name for name, preset in config.config.sandbox_presets.items() if "plaid-postgres-read" in preset.policy_sets
    } == {"finance-agent"}


@pytest.mark.parametrize("identity_catalog", [False, True])
def test_public_coder_presets_can_read_gaffer_archives(identity_catalog: bool) -> None:
    env = staging.environment(identity_catalog=identity_catalog)
    assert env.app is not None
    holders = {
        name for name, preset in env.app.config.sandbox_presets.items() if gaffer_archive.NAME in preset.policy_sets
    }
    assert holders == {"public-coder", "public-coder-ducktape", "public-coder-ducktape-ssd"}


def test_gaffer_write_policies_are_finance_agent_only() -> None:
    assert staging.ENV.app is not None
    cfg = staging.ENV.app.config
    assert {
        name
        for name, preset in cfg.sandbox_presets.items()
        if GAFFER_PRIVATE_BRANCH_AND_PR_CREATION_SET in preset.policy_sets
    } == {"finance-agent"}


def test_haku_preset_binds_what_its_account_binding_names(staging_manifests: list[dict[str, Any]]) -> None:
    """The Haku preset covers every Action set the `haku-agent` binding names, plus Haku's one
    write. The binding is the reviewed bundle; a launch's Identity has its own binding, so the
    preset spells out what that Sandbox receives."""
    binding = find_resource(staging_manifests, "PolicyBinding", "haku-agent")
    assert staging.ENV.app is not None
    preset = staging.ENV.app.config.sandbox_presets["haku"].policy_sets
    assert len(preset) == len(set(preset))
    action_sets = {
        doc["metadata"]["name"]
        for doc in staging_manifests
        if doc["kind"] == "PolicySet"
        and any(rule["type"] == "action_auto_approve" for rule in doc["spec"]["forProvider"]["rules"])
    }
    bound = set(binding["spec"]["forProvider"]["policySets"]) & action_sets
    assert DUCKTAPE_PR_FAILED_JOBS_SET not in bound
    assert set(preset) & action_sets == bound | {BASIC_POLICY, DUCKTAPE_PR_FAILED_JOBS_SET}


def test_ducktape_presets_keep_fork_and_remote_build_contract() -> None:
    assert staging.ENV.app is not None
    cfg = staging.ENV.app.config
    expected_policies = {GITHUB_AGENTYDRAGON_AGENT_POLICY, GITHUB_CLONE_POLICY, BUILDBUDDY_POLICY}
    for name in ("public-coder-ducktape", "public-coder-ducktape-ssd"):
        preset = cfg.sandbox_presets[name]
        assert expected_policies <= set(preset.policy_sets), name
        thread = cfg.thread_presets[preset.thread_preset]
        assert "agent-fork" in thread.setup_script, name
        assert "remote.pushDefault" in thread.setup_script, name
        assert "buildbuddy.remote-bazel-remote-name" in thread.setup_script, name
    assert cfg.sandbox_presets["public-coder-ducktape"].template == staging.POD_TEMPLATE
    assert cfg.sandbox_presets["public-coder-ducktape-ssd"].template == staging.SSD_POD_TEMPLATE


@pytest.mark.parametrize("policy_set", ["quest-scheduler-read", "thrive-read"])
def test_read_policy_grants(staging_manifests: list[dict[str, Any]], policy_set: str) -> None:
    for name in ("haku-agent", "claude-ai"):
        binding = find_resource(staging_manifests, "PolicyBinding", name)
        assert policy_set in binding["spec"]["forProvider"]["policySets"]
    assert staging.ENV.app is not None
    assert {
        name for name, preset in staging.ENV.app.config.sandbox_presets.items() if policy_set in preset.policy_sets
    } == {"haku"}


def test_haku_and_claude_account_policy_order(staging_manifests: list[dict[str, Any]]) -> None:
    bindings = {
        doc["metadata"]["name"]: doc["spec"]["forProvider"]["policySets"]
        for doc in staging_manifests
        if doc["kind"] == "PolicyBinding" and doc["metadata"]["name"] in {"haku-agent", "claude-ai"}
    }
    claude_only = {
        "buildbuddy",
        "mimir-reads",
        "orchestration-presets",
        kubernetes_account_ref.account(staging.ENV.namespace, "claude-ai").credential_name,
    }
    haku, claude = bindings["haku-agent"], bindings["claude-ai"]
    haku_account_use = kubernetes_account_ref.account(staging.ENV.namespace, "haku-agent").credential_name
    claude_account_use = kubernetes_account_ref.account(staging.ENV.namespace, "claude-ai").credential_name
    assert len(haku) == len(set(haku))
    assert len(claude) == len(set(claude))
    assert set(claude) - set(haku) == claude_only
    assert set(haku) - set(claude) == {haku_account_use, "postscanmail-read"}
    assert haku[-1] == haku_account_use
    assert claude[-1] == claude_account_use
    assert [policy for policy in claude if policy not in claude_only] == [
        policy for policy in haku if policy not in {haku_account_use, "postscanmail-read"}
    ]


def test_postscanmail_is_granted_to_haku_only(staging_manifests: list[dict[str, Any]]) -> None:
    for name, granted in (("haku-agent", True), ("claude-ai", False)):
        binding = find_resource(staging_manifests, "PolicyBinding", name)
        assert ("postscanmail-read" in binding["spec"]["forProvider"]["policySets"]) is granted
    assert staging.ENV.app is not None
    assert {
        name
        for name, preset in staging.ENV.app.config.sandbox_presets.items()
        if "postscanmail-read" in preset.policy_sets
    } == {"haku"}


if __name__ == "__main__":
    pytest_bazel.main()
