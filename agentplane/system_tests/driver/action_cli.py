"""Shared by system scenarios that exercise the Environment Action CLI."""

from __future__ import annotations

import json
import shlex
from typing import Any
from uuid import uuid4

from more_itertools import one

from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import ENVIRONMENT_RUNTIME_CONTAINER

# The environment disk mounts the CLI at this path (agentplane/env/images/BUILD.bazel).
CLI = "/run/agentplane/environment/bin/agentplane"
# Retained for history waits and negative tests for old CLI submissions.
CALLER_PROFILE = "fixture-caller"


def json_command(*args: str) -> str:
    return shlex.join([CLI, *args])


def submission(group: str, action: str, arguments: dict[str, Any], *, profile: str | None, title: str) -> list[str]:
    """Submit one Action request through the unary RPC with a fresh key."""
    return [
        "rpc",
        "actions",
        "SubmitActionRequest",
        json.dumps(
            {
                "action": {"group": group, "name": action},
                "title": title,
                "arguments": arguments,
                "idempotencyKey": str(uuid4()),
                **({"executionProfileId": profile} if profile is not None else {}),
            }
        ),
    ]


async def assert_retired_submission(
    cluster: Cluster,
    view: environment_service_pb2.EnvironmentDescriptor,
    group: str,
    action: str,
    arguments: dict[str, Any],
) -> None:
    """A retired profile must not fall back to the remaining service profile."""
    command = json_command(*submission(group, action, arguments, profile=CALLER_PROFILE, title="Legacy caller profile"))
    output = await cluster.exec(
        view.kubernetes_diagnostics.pod.name,
        "sh",
        "-c",
        f"{command} 2>&1 && exit 1; exit 0",
        container=ENVIRONMENT_RUNTIME_CONTAINER,
    )
    error = json.loads(one(line for line in output.splitlines() if line.startswith("{")))["error"]
    assert error["code"] == "INVALID_ARGUMENT", error
    assert "call the RPC directly" in error["message"], error


# Environment descriptor stubs import protobuf directly.
# gazelle:include_dep @pypi//protobuf
