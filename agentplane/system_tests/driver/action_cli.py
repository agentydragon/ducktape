"""Shared by system scenarios that exercise the Environment Action CLI."""

from __future__ import annotations

import json
import shlex
from typing import Any
from uuid import uuid4

from google.protobuf import json_format
from more_itertools import one

from agentplane.action_service.api import action_service_pb2
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_RUNTIME_CONTAINER

# The environment disk mounts the CLI at this path (agentplane/env/images/BUILD.bazel).
CLI = "/run/agentplane/environment/bin/agentplane"
# The fixture's service groups offer each Action under this profile and an Action Service one.
CALLER_PROFILE = "fixture-caller"


def json_command(*args: str) -> str:
    return shlex.join([CLI, "--json", *args])


def submission(
    group: str, action: str, arguments: dict[str, Any], *, profile: str | None, title: str, wait: bool
) -> list[str]:
    """The `agentplane` arguments that submit one Action request under a fresh key. `profile` is None for an
    unprofiled Action."""
    return [
        "actions",
        "submit",
        f"{group}/{action}",
        *(["--profile", profile] if profile is not None else []),
        "--title",
        title,
        "--arguments",
        json.dumps(arguments),
        "--key",
        str(uuid4()),
        *(["--wait"] if wait else []),
    ]


async def submit_from_shell(
    cluster: Cluster,
    view: environment_service_pb2.EnvironmentDescriptor,
    group: str,
    action: str,
    arguments: dict[str, Any],
    *,
    title: str,
) -> action_service_pb2.ActionRequest:
    """Submit one caller-profile Action from `view`'s Environment shell, with no model turn, and wait for its result."""
    output = await cluster.exec(
        view.kubernetes_diagnostics.pod.name,
        CLI,
        "--json",
        *submission(group, action, arguments, profile=CALLER_PROFILE, title=title, wait=True),
        container=ENVIRONMENT_RUNTIME_CONTAINER,
    )
    return json_format.Parse(
        one(line for line in output.splitlines() if line.startswith("{")), action_service_pb2.ActionRequest()
    )
