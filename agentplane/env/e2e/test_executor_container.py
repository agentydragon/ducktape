"""Exercise Codex shell dispatch and recovery through a private companion container."""

from __future__ import annotations

import asyncio
import shlex
import textwrap
from collections.abc import Callable
from dataclasses import replace
from pathlib import Path
from typing import Literal
from uuid import uuid4

import grpc.aio
import pytest
import pytest_bazel
from tenacity import AsyncRetrying, retry, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.env.e2e.testing import events, launches
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.driver import RunnerDriver, SessionFollow, SessionSealedError
from agentplane.env.e2e.testing.fixtures import ModelEndpoint
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.env.e2e.testing.process_fixtures import wait_for_exit
from agentplane.env.runtime.execution.testing.executor_companion import (
    ExecutorCompanion,
    ExecutorCompanionStatus,
    inspect_executor_companion,
)
from agentplane.proto import event_pb2, session_pb2
from agentplane.testing.scripted_model import ScriptedModel, ShellCall, Text

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps.
# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep //agentplane/env/runtime/execution/testing:executor_companion
pytest_plugins = ("agentplane.env.runtime.execution.testing.executor_companion",)

pytestmark = pytest.mark.parametrize("harness", [session_pb2.HARNESS_CODEX], ids=["codex"])


@pytest.fixture
def config(
    harness: session_pb2.Harness,
    endpoint: ModelEndpoint,
    tmp_path: Path,
    executor_companion: ExecutorCompanion,
    environment: EnvironmentCluster,
    executor_implementation: Literal["native", "codex"],
) -> RunnerTestConfig:
    runner_config = launches.config(
        harness,
        endpoint.origin,
        environment_identity=environment.identity,
        state_dir=tmp_path / "state",
        home=tmp_path / "home",
        executor_url=executor_companion.url,
        executor_socket=executor_companion.socket,
    )
    process_env = {**runner_config.harness_environment, "PATH": "/usr/bin:/bin"}
    return replace(runner_config, harness_environment=process_env, executor_implementation=executor_implementation)


async def _wait_for_status(path: Path, accept: Callable[[ExecutorCompanionStatus], bool]) -> ExecutorCompanionStatus:
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(30),
        wait=wait_fixed(0.1),
        retry=retry_if_exception_type((grpc.RpcError, AssertionError)),
        reraise=True,
    ):
        with attempt:
            status = await asyncio.to_thread(inspect_executor_companion, path)
            assert accept(status), f"executor companion stayed at {status=}"
    return status


async def _wait_for_generation(path: Path, previous: str, *, owned: bool) -> ExecutorCompanionStatus:
    return await _wait_for_status(path, lambda status: status.generation != previous and status.owned is owned)


async def _wait_for_owned(path: Path, generation: str) -> ExecutorCompanionStatus:
    return await _wait_for_status(path, lambda status: status.generation == generation and status.owned)


def _host_pid_for_marker(companion: ExecutorCompanion, marker: str) -> int | None:
    process_table = companion.container.get_wrapped_container().top()
    pid_column = process_table["Titles"].index("PID")
    command_column = process_table["Titles"].index("CMD")
    matches = [row for row in process_table["Processes"] if marker in row[command_column]]
    if len(matches) > 1:
        raise AssertionError(f"expected one process marked {marker!r}, found {matches}")
    if not matches:
        return None

    pid = int(matches[0][pid_column])
    try:
        cmdline = (Path("/proc") / str(pid) / "cmdline").read_bytes().split(b"\0")
    except OSError as error:
        raise AssertionError(f"Docker top PID {pid} is not visible in the test process namespace") from error
    if marker.encode() not in cmdline:
        raise AssertionError(f"Docker top PID {pid} does not have expected marker {marker!r}: {cmdline!r}")
    return pid


@retry(stop=stop_after_delay(30), wait=wait_fixed(0.1), retry=retry_if_exception_type(LookupError), reraise=True)
def _wait_for_host_pid(companion: ExecutorCompanion, marker: str) -> int:
    if (pid := _host_pid_for_marker(companion, marker)) is None:
        raise LookupError(f"process marked {marker!r} did not appear in Docker top")
    return pid


def _detached_command(marker: str) -> str:
    script = "tail -f /dev/null & wait"
    return f"setsid sh -c {shlex.quote(script)} {shlex.quote(marker)} </dev/null >/dev/null 2>&1 &"


async def _reply_to_tool(
    model: ScriptedModel, session: SessionFollow, call_id: str, command: str, result_text: str, expected_output: str
) -> None:
    request = await model.request()
    await model.reply(request, ShellCall(call_id, command))
    result = await model.request()
    outputs = [output for output in result.tool_outputs if output.call_id == call_id]
    assert len(outputs) == 1, f"expected one output for {call_id!r}, got {result.tool_outputs!r}"
    (output,) = outputs
    assert output.contains(expected_output)
    await model.reply(result, Text(result_text))
    done = await session.until(events.turn_completed)
    assert done.event.turn_completed.status == event_pb2.TURN_STATUS_COMPLETED


@pytest.mark.parametrize(
    ("executor_implementation", "backend_command"),
    [
        pytest.param("native", "/execution-service serve", id="native"),
        pytest.param("codex", "/opt/codex/bin/codex exec-server", id="codex-exec-server"),
    ],
)
async def test_codex_shell_uses_selected_backend(
    driver: RunnerDriver,
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
    executor_companion: ExecutorCompanion,
    executor_implementation: Literal["native", "codex"],
    backend_command: str,
) -> None:
    # The app-server's PID namespace can also see the companion's processes. Check PID 1
    # from inside the tool to detect an accidental fallback to app-server-local execution.
    command = textwrap.dedent(r"""
        test "$(readlink /proc/1/exe)" = /execution-service || exit 1
        for cmdline in /proc/[0-9]*/cmdline; do
            args=$(tr '\000' ' ' 2>/dev/null <"$cmdline") || continue
            case "$args" in
                "/execution-service serve --listen "*|"/opt/codex/bin/codex exec-server --listen "*)
                    printf 'EXECUTOR=%s\n' "$args"
                    exit 0
                    ;;
            esac
        done
        exit 1
    """)
    session = await driver.attach("codex-executor-smoke", spec=spec)
    await session.submit_input("input-1", "Run the shell tool and report its output.")
    await _reply_to_tool(
        model,
        session,
        "call-executor",
        command,
        "EXECUTOR_CHECKED",
        # The native backend inherits the companion's listener; Codex's exec-server is given the URL.
        f"EXECUTOR={backend_command} --listen {'fd:3' if executor_implementation == 'native' else executor_companion.url}",
    )


async def test_executor_companion_recovers_without_restarting_app_server(
    runner: RunningRunner,
    driver: RunnerDriver,
    model: ScriptedModel,
    spec: session_pb2.SessionSpec,
    executor_companion: ExecutorCompanion,
) -> None:
    session = await driver.attach("isolated-executor", spec=spec)
    detached_marker = f"detached-child-{uuid4().hex}"
    first_command = f"{_detached_command(detached_marker)} printf FIRST_TOOL_OK"

    await session.submit_input("input-1", "Run the first shell tool and report its output.")
    await _reply_to_tool(model, session, "call-first", first_command, "FIRST_DONE", "FIRST_TOOL_OK")
    detached_host_pid = await asyncio.to_thread(_wait_for_host_pid, executor_companion, detached_marker)
    initial_executor = await asyncio.to_thread(inspect_executor_companion, executor_companion.socket)
    assert initial_executor.owned
    await asyncio.to_thread(executor_companion.check_health)
    initial_app_server = await driver.codex_process()
    assert initial_app_server.HasField("pid")

    await asyncio.to_thread(executor_companion.kill_native_backend)
    await asyncio.wait_for(wait_for_exit(detached_host_pid), timeout=30)
    # Runtime can reclaim the fresh idle generation before this poll observes it.
    restarted_executor = await _wait_for_generation(executor_companion.socket, initial_executor.generation, owned=True)
    await asyncio.to_thread(executor_companion.check_health)

    recovered_app_server = await driver.codex_process()
    assert recovered_app_server.pid == initial_app_server.pid

    second_detached_marker = f"detached-child-{uuid4().hex}"
    await session.submit_input("input-2", "Run a fresh shell tool and report its output.")
    await _reply_to_tool(
        model,
        session,
        "call-second",
        f"{_detached_command(second_detached_marker)} printf SECOND_TOOL_OK",
        "SECOND_DONE",
        "SECOND_TOOL_OK",
    )
    second_detached_host_pid = await asyncio.to_thread(_wait_for_host_pid, executor_companion, second_detached_marker)
    assert restarted_executor.generation != initial_executor.generation
    assert (await driver.codex_process()).pid == initial_app_server.pid

    await runner.crash()
    await asyncio.wait_for(wait_for_exit(second_detached_host_pid), timeout=30)
    idle_executor = await _wait_for_generation(executor_companion.socket, restarted_executor.generation, owned=False)
    await asyncio.to_thread(executor_companion.check_health)
    await runner.start()

    session = await driver.attach("isolated-executor", spec=spec, after_cursor=session.cursor)
    await session.submit_input("input-3", "Run a fresh shell tool and report its output.")
    third_detached_marker = f"detached-child-{uuid4().hex}"
    await _reply_to_tool(
        model,
        session,
        "call-third",
        f"{_detached_command(third_detached_marker)} printf THIRD_TOOL_OK",
        "THIRD_DONE",
        "THIRD_TOOL_OK",
    )
    owned_executor = await _wait_for_owned(executor_companion.socket, idle_executor.generation)
    assert owned_executor.generation == idle_executor.generation

    third_detached_host_pid = await asyncio.to_thread(_wait_for_host_pid, executor_companion, third_detached_marker)
    app_server = await driver.codex_process()
    assert app_server.HasField("pid")
    app_server_host_pid = await runner.host_pid(app_server.pid)
    quiescing = asyncio.create_task(driver.quiesce())
    await asyncio.wait_for(wait_for_exit(third_detached_host_pid), timeout=30)
    await asyncio.wait_for(wait_for_exit(app_server_host_pid), timeout=30)
    idle_after_quiesce = await _wait_for_generation(executor_companion.socket, owned_executor.generation, owned=False)
    assert idle_after_quiesce.generation != owned_executor.generation
    await asyncio.to_thread(executor_companion.check_health)
    await quiescing
    with pytest.raises(SessionSealedError) as sealed:
        await session.until(lambda _: False)
    assert sealed.value.cursor == session.cursor


if __name__ == "__main__":
    pytest_bazel.main()
