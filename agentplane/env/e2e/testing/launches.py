"""Runner configuration for the pinned binaries under Bazel, wired to a scripted upstream."""

from __future__ import annotations

import os
from collections.abc import Sequence
from pathlib import Path

from google.protobuf import duration_pb2, json_format, struct_pb2
from python.runfiles import Runfiles

from agentplane.controlplane.environments.testing.environmentcluster.identity import EnvironmentIdentity
from agentplane.env import config_pb2
from agentplane.env.e2e.testing.config import EnvironmentLaunch, NativeLaunch, RunnerTestConfig
from agentplane.env.execution_limits import (
    STANDARD_MAX_OPEN_CONNECTIONS,
    STANDARD_MAX_OUTSTANDING_CALLS_PER_CONNECTION,
    standard_codex_readiness,
    standard_execution_limits,
    standard_executor_health,
    standard_executor_readiness,
    standard_executor_shutdown,
)
from agentplane.env.native.claude.testing import model as claude_model
from agentplane.env.native.codex.testing import model as codex_model
from agentplane.proto import session_pb2

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

CLAUDE_BINARY = "claude_code_cli_linux_x64/claude"
CODEX_BINARY = "agentplane_codex_cli_linux_x64/bin/codex"
RUNTIME_BINARY = "ducktape/agentplane/env/runtime/cmd/agentplane-environment-runtime_/agentplane-environment-runtime"
EXECUTION_BINARY = (
    "ducktape/agentplane/env/runtime/execution/cmd/agentplane-execution-service_/agentplane-execution-service"
)
TOKEN = "test-key"
# A failed model request must fail the turn promptly; these match `agentplane/env/native/codex/scenarios.py`.
CODEX_RETRY_CONFIG = {
    "model_providers.agentplane.request_max_retries": 0,
    "model_providers.agentplane.stream_max_retries": 2,
}

PLATFORM_INSTRUCTIONS = "Test platform guidance."

# The Runtime requires these; tests use staging's values.
RUNTIME_DEADLINES = config_pb2.RuntimeDeadlines(
    session_startup=duration_pb2.Duration(seconds=90),
    command_startup=duration_pb2.Duration(seconds=30),
    command_message=duration_pb2.Duration(seconds=5),
    command_fence=duration_pb2.Duration(seconds=90),
    session_watch_write_timeout=duration_pb2.Duration(seconds=10),
)
EXECUTOR_TRANSPORT = config_pb2.ExecutorTransport(native_send_timeout=duration_pb2.Duration(seconds=10))


def write_launch(path: Path, environment_identity: EnvironmentIdentity) -> None:
    """Write the Environment launch file the Environment controller would."""
    launch = config_pb2.Launch(
        environment=config_pb2.EnvironmentIdentity(
            control_uri=environment_identity.control_uri, name=environment_identity.name, uid=environment_identity.uid
        )
    )
    path.write_bytes(launch.SerializeToString())


def write_configuration(path: Path, config: config_pb2.Configuration) -> None:
    path.write_text(json_format.MessageToJson(config, preserving_proto_field_name=True))


def _codex_retry_config() -> struct_pb2.Struct:
    values = struct_pb2.Struct()
    values.update(CODEX_RETRY_CONFIG)
    return values


def spec(harness: session_pb2.Harness, cwd: Path, environment_identity: EnvironmentIdentity) -> session_pb2.SessionSpec:
    if harness == session_pb2.HARNESS_CLAUDE:
        model = claude_model.MODEL
    elif harness == session_pb2.HARNESS_CODEX:
        model = codex_model.MODEL
    else:
        raise ValueError(f"unsupported {harness=}")
    return session_pb2.SessionSpec(
        placement=session_pb2.SessionPlacement(
            environment_hosted=session_pb2.EnvironmentHostedPlacement(
                environment_uid=environment_identity.uid, harness=harness
            )
        ),
        cwd=str(cwd),
        model=model,
        reasoning_effort=codex_model.EFFORT,
    )


def environment(home: Path) -> dict[str, str]:
    home.mkdir(exist_ok=True)
    return {
        "HOME": str(home),
        "NO_PROXY": "127.0.0.1,localhost",
        # Native tool subprocesses inherit this deliberately minimal env; standard utilities stay
        # available under hermetic RBE execution.
        "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
    }


def config(
    harness: session_pb2.Harness,
    endpoint: str,
    *,
    environment_identity: EnvironmentIdentity,
    state_dir: Path,
    home: Path,
    executor_url: str | None = None,
    executor_socket: Path | None = None,
) -> RunnerTestConfig:
    return RunnerTestConfig(
        state_dir=state_dir,
        launch=EnvironmentLaunch(
            environment_identity=environment_identity, platform_instructions=PLATFORM_INSTRUCTIONS
        ),
        harness_environment=environment(home),
        claude=claude_launch(endpoint) if harness == session_pb2.HARNESS_CLAUDE else None,
        codex=codex_launch(endpoint) if harness == session_pb2.HARNESS_CODEX else None,
        executor_url=executor_url,
        executor_socket=executor_socket,
    )


def claude_launch(endpoint: str) -> NativeLaunch:
    return NativeLaunch(binary=Runfiles.CreateOrRaise().root() / CLAUDE_BINARY, base_url=endpoint, token=TOKEN)


def codex_launch(endpoint: str) -> NativeLaunch:
    return NativeLaunch(binary=Runfiles.CreateOrRaise().root() / CODEX_BINARY, base_url=f"{endpoint}/v1", token=TOKEN)


def runner_command(
    harness: session_pb2.Harness,
    endpoint: str,
    *,
    environment_identity: EnvironmentIdentity,
    state_dir: Path,
    control: config_pb2.EnvironmentRuntimeControl,
    ingress: config_pb2.Endpoint,
    model_config_target: str,
    test_debug_checkpoint: tuple[str, str] | None = None,
    codex_binary: Path | None = None,
    harness_env: Sequence[str] = (),
    runner_binary: Path | None = None,
) -> list[str]:
    """The runner as its own process with a scripted control peer and real History ingress.

    The Environment's launch and configuration files go beside `state_dir`.
    """
    if harness not in (session_pb2.HARNESS_CLAUDE, session_pb2.HARNESS_CODEX):
        raise ValueError(f"unsupported {harness=}")
    launch_file = state_dir.parent / "launch.pb"
    write_launch(launch_file, environment_identity)
    inherited: list[str] = ["HOME", "PATH", "NO_PROXY"]
    values: dict[str, str] = {}
    for entry in harness_env:
        name, separator, value = entry.partition("=")
        if separator:
            values[name] = value
        else:
            inherited.append(name)
    claude = claude_launch(endpoint) if harness == session_pb2.HARNESS_CLAUDE else None
    codex = codex_launch(endpoint) if harness == session_pb2.HARNESS_CODEX else None
    config = config_pb2.Configuration(
        version=3,
        deadlines=RUNTIME_DEADLINES,
        codex_readiness=standard_codex_readiness() if codex else None,
        environment=config_pb2.Environment(supervision="pid1"),
        state_dir=str(state_dir),
        control=control,
        ingress=ingress,
        model_config_target=model_config_target,
        platform_instructions=PLATFORM_INSTRUCTIONS,
        process_environment=config_pb2.EnvironmentVariables(),
        harness_environment=config_pb2.EnvironmentVariables(inherit=inherited, values=values),
        claude=config_pb2.Harness(binary=str(claude.binary), base_url=claude.base_url, token_env="ANTHROPIC_AUTH_TOKEN")
        if claude
        else None,
        codex=config_pb2.Codex(
            binary=str(codex_binary or codex.binary),
            base_url=codex.base_url,
            token_env="OPENAI_API_KEY",
            config=_codex_retry_config().fields,
        )
        if codex
        else None,
        debug_checkpoint=config_pb2.DebugCheckpoint(name=test_debug_checkpoint[0], command_id=test_debug_checkpoint[1])
        if test_debug_checkpoint
        else None,
    )
    path = state_dir.parent / "environment-runtime.json"
    write_configuration(path, config)
    return [
        str(runner_binary or (Runfiles.CreateOrRaise().root() / RUNTIME_BINARY)),
        "--config",
        str(path),
        "--launch-file",
        str(launch_file),
    ]


def command(
    config: RunnerTestConfig,
    *,
    control: config_pb2.EnvironmentRuntimeControl,
    ingress: config_pb2.Endpoint,
    model_config_target: str,
    runner_binary: Path | None = None,
) -> list[str]:
    """Serialize test launch values into a Runtime executable's CLI."""
    config.state_dir.parent.mkdir(parents=True, exist_ok=True)
    launch_file = config.state_dir.parent / f"{config.state_dir.name}-launch.pb"
    write_launch(launch_file, config.launch.environment_identity)
    file = config_pb2.Configuration(
        version=3,
        deadlines=RUNTIME_DEADLINES,
        codex_readiness=standard_codex_readiness() if config.codex else None,
        state_dir=str(config.state_dir),
        control=control,
        ingress=ingress,
        model_config_target=model_config_target,
        platform_instructions=config.launch.platform_instructions,
        process_environment=config_pb2.EnvironmentVariables(),
        harness_environment=config_pb2.EnvironmentVariables(
            values={**config.harness_environment, "PATH": "/usr/bin:/bin"}
        ),
        claude=config_pb2.Harness(
            binary=str(config.claude.binary), base_url=config.claude.base_url, token_env="ANTHROPIC_AUTH_TOKEN"
        )
        if config.claude
        else None,
        codex=config_pb2.Codex(
            binary=str(config.codex.binary),
            base_url=config.codex.base_url,
            token_env="OPENAI_API_KEY",
            config=_codex_retry_config().fields,
        )
        if config.codex
        else None,
        environment=config_pb2.Environment(
            supervision="pid1",
            executor=config_pb2.Executor(
                limits=standard_execution_limits(),
                readiness=standard_executor_readiness(),
                health=standard_executor_health(),
                shutdown=standard_executor_shutdown(),
                max_open_connections=STANDARD_MAX_OPEN_CONNECTIONS,
                max_outstanding_calls_per_connection=STANDARD_MAX_OUTSTANDING_CALLS_PER_CONNECTION,
                transport=EXECUTOR_TRANSPORT,
                shell=config_pb2.ExecutorShell(name="bash", path="/bin/bash"),
                url=config.executor_url,
                owner=config_pb2.ExecutorOwner(
                    companion=config_pb2.ExecutorOwner.Companion(socket=str(config.executor_socket))
                ),
                placement="direct",
            )
            if config.executor_url is not None
            else None,
        ),
        debug_checkpoint=config_pb2.DebugCheckpoint(
            name=config.debug_checkpoint[0], command_id=config.debug_checkpoint[1]
        )
        if config.debug_checkpoint
        else None,
    )
    path = config.state_dir.parent / f"{config.state_dir.name}-environment-runtime.json"
    write_configuration(path, file)
    return [
        str(runner_binary or (Runfiles.CreateOrRaise().root() / RUNTIME_BINARY)),
        "--config",
        str(path),
        "--launch-file",
        str(launch_file),
    ]
