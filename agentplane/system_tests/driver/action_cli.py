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


async def assert_retired_submission(
    cluster: Cluster,
    view: environment_service_pb2.EnvironmentDescriptor,
    group: str,
    action: str,
    arguments: dict[str, Any],
) -> None:
    """A stale CLI must not accidentally submit under the sole remaining service profile."""
    command = json_command(
        *submission(group, action, arguments, profile=CALLER_PROFILE, title="Legacy caller profile", wait=False)
    )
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
