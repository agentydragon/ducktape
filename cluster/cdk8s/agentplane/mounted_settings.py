"""Agentplane service settings read from the files selected by the rendered Deployments."""

from collections.abc import Sequence
from typing import Any

from agentplane.egress.settings import CONFIG_FILE_ENV as EGRESS_CONFIG_FILE_ENV

# Aliased: every service names its settings file variable `CONFIG_FILE_ENV`.
from agentplane.policy.settings import CONFIG_FILE_ENV as POLICY_CONTROLLER_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane import central_sampler

# Aliased: each module names its constant CONFIG_FILE_ENV, and this module's `actions()`, `app()`, `llm_ingress()`,
# `mcp_edge()` and `github_observer()` readers take the modules' names.
from cluster.cdk8s.agentplane.actions import CONFIG_FILE_ENV as ACTIONS_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane.app import CONFIG_FILE_ENV as APP_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane.control_plane_workload import CONFIG_FILE_ENV as SESSIONS_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane.environment_controller import CONFIG_FILE_ENV as ENVIRONMENTS_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane.github_observer import CONFIG_FILE_ENV as GITHUB_OBSERVER_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane.history_service import CONFIG_FILE_ENV as HISTORY_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane.llm_ingress import CONFIG_FILE_ENV as LLM_INGRESS_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane.mcp_edge import CONFIG_FILE_ENV as MCP_EDGE_CONFIG_FILE_ENV
from cluster.cdk8s.agentplane.threads import CONFIG_FILE_ENV as THREADS_CONFIG_FILE_ENV
from cluster.cdk8s.testing.manifests import mounted_config_text, mounted_config_yaml

type Document = dict[str, Any]


def actions(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "actions", "actions", ACTIONS_CONFIG_FILE_ENV)


def app(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "app", "app", APP_CONFIG_FILE_ENV)


def preset_launch_sets(docs: Sequence[Document]) -> dict[str, list[str]]:
    """Each App launch preset's name -> the PolicySets that the PolicyBindings of the Identity it acts as name."""
    bound: dict[str, list[str]] = {}
    for doc in docs:
        if doc["kind"] == "PolicyBinding" and "identity" in doc["spec"]["forProvider"]["subject"]:
            bound.setdefault(doc["spec"]["forProvider"]["subject"]["identity"]["name"], []).extend(
                ref["name"] for ref in doc["spec"]["forProvider"]["policySetRefs"]
            )
    return {preset["name"]: bound[preset["existing_identity"]] for preset in app(docs)["environment_preset_list"]}


def central_sampler_json(docs: Sequence[Document]) -> str:
    return mounted_config_text(docs, "central-sampler", "central-sampler", central_sampler.CONFIG_FILE_ENV)


def egress(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "egress", "proxy", EGRESS_CONFIG_FILE_ENV)


def environments(docs: Sequence[Document]) -> Document:
    # Disposable clusters can still run a standalone controller.
    standalone = any(doc["kind"] == "Deployment" and doc["metadata"]["name"] == "environments" for doc in docs)
    workload = "environments" if standalone else "controlplane"
    return mounted_config_yaml(docs, workload, workload, ENVIRONMENTS_CONFIG_FILE_ENV)


def github_observer(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "github-observer", "github-observer", GITHUB_OBSERVER_CONFIG_FILE_ENV)


def history(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "history-service", "history-service", HISTORY_CONFIG_FILE_ENV)


def llm_ingress(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "llm-ingress", "ingress", LLM_INGRESS_CONFIG_FILE_ENV)


def mcp_edge(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "mcp-edge", "mcp-edge", MCP_EDGE_CONFIG_FILE_ENV)


def policy_controller(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "policy-controller", "policy-controller", POLICY_CONTROLLER_CONFIG_FILE_ENV)


def sessions(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "controlplane", "controlplane", SESSIONS_CONFIG_FILE_ENV)


def threads(docs: Sequence[Document]) -> Document:
    return mounted_config_yaml(docs, "threads", "threads", THREADS_CONFIG_FILE_ENV)
