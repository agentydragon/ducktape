"""Prove the Pod backend's outer containment boundary in a real PID namespace."""

import asyncio
import fcntl
import json
import os
import signal
import uuid
from collections.abc import AsyncIterator
from pathlib import Path
from typing import override

import grpc
import pytest
import pytest_bazel
from python.runfiles import Runfiles
from tenacity import Retrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.env import config_pb2
from agentplane.env.e2e.testing import launches
from agentplane.env.e2e.testing.gateway import Gateway
from agentplane.env.e2e.testing.pid1_diagnostics import WaitEvidence
from agentplane.env.e2e.testing.process_fixtures import wait_for_exit
from agentplane.env.execution_limits import standard_codex_readiness
from agentplane.harness_host import harness_host_pb2
from agentplane.history_service.api import session_ingress_pb2, session_ingress_pb2_grpc
from agentplane.proto import session_pb2
from devinfra.oci.oci import load_oci_image
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.container_logs import LoggedContainer
from testing.ryuk import load_ryuk_image
from third_party.containers import debian_slim


def _load_images() -> str:
    load_ryuk_image()
    return load_oci_image(debian_slim.LAYOUT_RLOCATION)


def _wait_for_markers(directory: Path, *names: str) -> None:
    """Wait for the fixture's marker files; the container's progress is in container.log."""
    for attempt in Retrying(
        stop=stop_after_delay(15), wait=wait_fixed(0.01), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            missing = [name for name in names if not (directory / name).exists()]
            assert not missing, f"{missing=} in {directory}; see container.log"


def _descendant_pids(container: LoggedContainer) -> list[int]:
    table = container.get_wrapped_container().top()
    pid_index, command_index = table["Titles"].index("PID"), table["Titles"].index("CMD")
    rows = [row for row in table["Processes"] if "--pid1-proof-descendant" in row[command_index]]
    pids = [int(row[pid_index]) for row in rows]
    for pid in pids:
        # The Docker daemon and test share the outer PID namespace on RBE.
        assert b"--pid1-proof-descendant" in (Path("/proc") / str(pid) / "cmdline").read_bytes().split(b"\0")
    return pids


def _host_native_pid(container: LoggedContainer) -> int:
    table = container.get_wrapped_container().top()
    pid_index, command_index = table["Titles"].index("PID"), table["Titles"].index("CMD")
    rows = [row for row in table["Processes"] if "--pid1-proof-native host-setup" in row[command_index]]
    assert len(rows) == 1
    return int(rows[0][pid_index])


def _clear_generation(directory: Path) -> None:
    for path in directory.iterdir():
        path.unlink()


def _container_control(gateway: Gateway, mount_root: Path) -> config_pb2.EnvironmentRuntimeControl:
    """Map the Gateway's Runtime server TLS files into the container's /proof mount."""
    control = gateway.endpoint
    assert control.security.HasField("mtls")
    tls = control.security.mtls
    for path, value in tls.ListFields():
        setattr(tls, path.name, str(Path("/proof") / Path(value).relative_to(mount_root)))
    return control


@pytest.fixture
async def acknowledging_history() -> AsyncIterator[str]:
    """Acknowledge the actual Host journal protocol without starting History's database."""
    acknowledgements: dict[tuple[str, str], session_ingress_pb2.PushResponse] = {}

    class Ingress(session_ingress_pb2_grpc.SessionJournalIngressServicer):
        @override
        async def Push(
            self, frames: AsyncIterator[session_ingress_pb2.PushRequest], context: grpc.aio.ServicerContext
        ) -> AsyncIterator[session_ingress_pb2.PushResponse]:
            first = await anext(frames)
            assert first.HasField("announce")
            assert first.announce.session_id
            key = (first.announce.session_id, first.announce.incarnation_uid)
            acknowledgement = acknowledgements.setdefault(key, session_ingress_pb2.PushResponse())
            yield session_ingress_pb2.PushResponse(cursor=acknowledgement.cursor, sealed=acknowledgement.sealed)
            async for frame in frames:
                if frame.HasField("entry"):
                    assert not acknowledgement.sealed
                    assert frame.entry.cursor == acknowledgement.cursor + 1
                    acknowledgement.cursor = frame.entry.cursor
                elif frame.HasField("sealed"):
                    assert frame.sealed.cursor == acknowledgement.cursor
                    assert frame.sealed.incarnation_uid
                    acknowledgement.sealed = True
                else:
                    assert frame.HasField("heartbeat")
                yield session_ingress_pb2.PushResponse(cursor=acknowledgement.cursor, sealed=acknowledgement.sealed)

    server = grpc.aio.server()
    session_ingress_pb2_grpc.add_SessionJournalIngressServicer_to_server(Ingress(), server)
    port = server.add_insecure_port("127.0.0.1:0")
    await server.start()
    try:
        yield f"127.0.0.1:{port}"
    finally:
        await server.stop(grace=None)


@pytest.mark.parametrize("mode", ["native-exit", "term", "escalate", "crash"])
async def test_pid1_container_fence_and_replacement(runfiles: Runfiles, tmp_path: Path, mode: str) -> None:
    debian_image = _load_images()
    binary = (
        runfiles.root() / "ducktape/agentplane/env/runtime/supervision/runner_pid1_fixture_/runner_pid1_fixture"
    ).resolve()
    container = (
        LoggedContainer(debian_image, test_name=f"runner-pid1-{mode}")
        .with_kwargs(user=f"{os.getuid()}:{os.getgid()}", pids_limit=64, mem_limit="256m")
        .with_volume_mapping(str(tmp_path), "/proof", mode="rw")
        .with_volume_mapping(str(binary), "/pid1-proof", mode="ro")
        .with_env("PID1_PROOF_MODE", mode)
        .with_command("/pid1-proof -test.run=^TestPID1ContainerContract$ -test.v")
    )
    with container:
        wrapped = container.get_wrapped_container()
        generations = []
        for generation in range(2):
            await asyncio.to_thread(_wait_for_markers, tmp_path, "ready")
            descendants = await asyncio.to_thread(_descendant_pids, container)
            assert len(descendants) == 2
            if mode == "native-exit":
                (tmp_path / "exit-native").write_text("exit\n")
            else:
                await asyncio.to_thread(wrapped.kill, signal="SIGKILL" if mode == "crash" else "SIGTERM")
            result = await asyncio.to_thread(wrapped.wait, timeout=15)
            assert result["StatusCode"] == (137 if mode == "crash" else 0)
            for pid in descendants:
                await asyncio.wait_for(wait_for_exit(pid), timeout=5)
            # Replacement requires observed container exit and descendant death.
            generations.append(
                {"generation": generation, "exit_code": result["StatusCode"], "descendants": descendants}
            )
            if generation == 0:
                await asyncio.to_thread(_clear_generation, tmp_path)
                await asyncio.to_thread(wrapped.start)
        (undeclared_outputs_dir() / f"runner-pid1-{mode}.json").write_text(json.dumps(generations, indent=2))


async def _start_setup(gateway: Gateway, mode: str) -> None:
    environment_identity = gateway.environment.identity
    stub = await gateway.control.host()
    await stub.CreateSession(
        harness_host_pb2.CreateSessionRequest(
            guard=harness_host_pb2.DeliveryGuard(environment_uid=environment_identity.uid, placement_generation=1),
            session_id=str(uuid.uuid4()),
            execution_identity=gateway.execution_identity,
            spec=session_pb2.SessionSpec(
                placement=session_pb2.SessionPlacement(
                    environment_hosted=session_pb2.EnvironmentHostedPlacement(
                        environment_uid=environment_identity.uid, harness=session_pb2.HARNESS_CODEX
                    )
                ),
                cwd="/proof/state/workspaces/project",
                model="pid1-proof-model",
                reasoning_effort="low",
            ),
            setup_script=f"exec /pid1-proof --pid1-proof-native {mode}",
        )
    )


@pytest.mark.parametrize("abrupt", [False, True], ids=["term", "crash"])
async def test_production_runner_selects_pid1(
    runfiles: Runfiles, tmp_path: Path, gateway: Gateway, acknowledging_history: str, abrupt: bool
) -> None:
    debian_image = _load_images()
    runfiles_root = runfiles.root()
    runner = (runfiles_root / launches.RUNTIME_BINARY).resolve()
    fixture = (
        runfiles_root / "ducktape/agentplane/env/runtime/supervision/runner_pid1_fixture_/runner_pid1_fixture"
    ).resolve()
    host_control = _container_control(gateway, tmp_path)
    environment_identity = gateway.environment.identity
    config = config_pb2.Configuration(
        version=3,
        deadlines=launches.RUNTIME_DEADLINES,
        state_dir="/proof/state",
        workspace_root="/proof/state/workspaces",
        control=host_control,
        ingress=config_pb2.Endpoint(target=acknowledging_history, bearer="unused-ingress-token"),
        platform_instructions="PID1 proof",
        process_environment=config_pb2.EnvironmentVariables(),
        harness_environment=config_pb2.EnvironmentVariables(
            values={"PATH": "/bin:/usr/bin", "HOME": "/proof/state", "OPENAI_API_KEY": "test-key"}
        ),
        codex=config_pb2.Codex(binary="/bin/false", base_url="http://127.0.0.1:8082/v1", token_env="OPENAI_API_KEY"),
        codex_readiness=standard_codex_readiness(),
        environment=config_pb2.Environment(supervision="pid1"),
    )
    launches.write_configuration(tmp_path / "environment-runtime.json", config)
    launches.write_launch(tmp_path / "launch.pb", environment_identity)
    container = (
        LoggedContainer(debian_image, test_name=f"production-runner-pid1-{abrupt}")
        .with_kwargs(network_mode="host", user=f"{os.getuid()}:{os.getgid()}", pids_limit=128, mem_limit="256m")
        .with_volume_mapping(str(tmp_path), "/proof", mode="rw")
        .with_volume_mapping(str(runner), "/environment-runtime", mode="ro")
        .with_volume_mapping(str(fixture), "/pid1-proof", mode="ro")
        .with_env("OTEL_SDK_DISABLED", "true")
        .with_env("OPENAI_API_KEY", "test-key")
        .with_command("/environment-runtime --config /proof/environment-runtime.json --launch-file /proof/launch.pb")
    )
    state = tmp_path / "state"
    state.mkdir()
    (state / "workspaces").mkdir()
    # The COSI database excludes a competing store while Runtime is alive.
    with container:
        wrapped = container.get_wrapped_container()
        await gateway.control.connect(host_control, environment_identity.uid)
        if abrupt:
            await _start_setup(gateway, "crash")
            await asyncio.to_thread(_wait_for_markers, tmp_path, "native.pid", "group.pid", "escaped.pid")
            descendants = await asyncio.to_thread(_descendant_pids, container)
            assert len(descendants) == 2
        else:
            descendants = []
        with (state / "session-resources.db").open("rb") as probe:
            with pytest.raises(BlockingIOError):
                fcntl.flock(probe, fcntl.LOCK_EX | fcntl.LOCK_NB)
            await asyncio.to_thread(wrapped.kill, signal="SIGKILL" if abrupt else "SIGTERM")
            result = await asyncio.to_thread(wrapped.wait, timeout=15)
            assert result["StatusCode"] == (137 if abrupt else 0)
            for pid in descendants:
                await asyncio.wait_for(wait_for_exit(pid), timeout=5)
            fcntl.flock(probe, fcntl.LOCK_EX | fcntl.LOCK_NB)
            fcntl.flock(probe, fcntl.LOCK_UN)
        (undeclared_outputs_dir() / f"production-runner-pid1-{abrupt}.json").write_text(json.dumps(result))


async def test_production_pid1_embedded_host_reaps_setup(
    runfiles: Runfiles, tmp_path: Path, gateway: Gateway, acknowledging_history: str, pid1_evidence: WaitEvidence
) -> None:
    """A Host-owned setup child must use Runtime's PID1 reaper and join its process group."""
    pid1_evidence.waiting("pinned images loaded", "Docker image-load response")
    debian_image = _load_images()
    runfiles_root = runfiles.root()
    runner = (runfiles_root / launches.RUNTIME_BINARY).resolve()
    fixture = (
        runfiles_root / "ducktape/agentplane/env/runtime/supervision/runner_pid1_fixture_/runner_pid1_fixture"
    ).resolve()
    control = _container_control(gateway, tmp_path)
    environment_identity = gateway.environment.identity
    state = tmp_path / "state"
    state.mkdir()
    (state / "workspaces").mkdir()
    config = config_pb2.Configuration(
        version=3,
        deadlines=launches.RUNTIME_DEADLINES,
        state_dir="/proof/state",
        workspace_root="/proof/state/workspaces",
        control=control,
        ingress=config_pb2.Endpoint(target=acknowledging_history, bearer="unused-ingress-token"),
        platform_instructions="PID1 Host proof",
        process_environment=config_pb2.EnvironmentVariables(),
        harness_environment=config_pb2.EnvironmentVariables(
            values={"PATH": "/bin:/usr/bin", "HOME": "/proof/state", "OPENAI_API_KEY": "test-key"}
        ),
        codex=config_pb2.Codex(binary="/bin/false", base_url="http://127.0.0.1:8082/v1", token_env="OPENAI_API_KEY"),
        codex_readiness=standard_codex_readiness(),
        environment=config_pb2.Environment(supervision="pid1"),
    )
    launches.write_configuration(tmp_path / "environment-runtime.json", config)
    launches.write_launch(tmp_path / "launch.pb", environment_identity)
    container = (
        LoggedContainer(debian_image, test_name="production-pid1-embedded-host")
        .with_kwargs(network_mode="host", user=f"{os.getuid()}:{os.getgid()}", pids_limit=128, mem_limit="256m")
        .with_volume_mapping(str(tmp_path), "/proof", mode="rw")
        .with_volume_mapping(str(runner), "/environment-runtime", mode="ro")
        .with_volume_mapping(str(fixture), "/pid1-proof", mode="ro")
        .with_env("OTEL_SDK_DISABLED", "true")
        .with_env("OPENAI_API_KEY", "test-key")
        .with_command("/environment-runtime --config /proof/environment-runtime.json --launch-file /proof/launch.pb")
    )
    pid1_evidence.waiting("Runtime container started", "Docker create/start response")
    with container:
        wrapped = container.get_wrapped_container()
        pid1_evidence.waiting("Runtime WatchState boot ID", "Runtime control listener", container_id=wrapped.id)
        await gateway.control.connect(control, environment_identity.uid)
        pid1_evidence.waiting("Gateway ready connection", "ControlListener.connect")
        pid1_evidence.waiting("CreateSession response", "HarnessHost session admission")
        await _start_setup(gateway, "host-setup")
        pid1_evidence.waiting("native.pid and group.pid", "setup leader and its group descendant")
        await asyncio.to_thread(_wait_for_markers, tmp_path, "native.pid", "group.pid")
        pid1_evidence.waiting("descendant host PIDs", "Docker process table")
        descendants = await asyncio.to_thread(_descendant_pids, container)
        assert len(descendants) == 1
        pid1_evidence.waiting("setup leader host PID", "Docker process table", descendants=descendants)
        native_pid = await asyncio.to_thread(_host_native_pid, container)
        os.kill(native_pid, signal.SIGUSR1)
        for pid in descendants:
            pid1_evidence.waiting(
                "descendant pidfd readable", "PID1 reaper's setup process-group fence", pid=pid, native_pid=native_pid
            )
            await asyncio.wait_for(wait_for_exit(pid), timeout=5)
        pid1_evidence.waiting("Runtime SIGTERM delivered", "Docker kill response")
        await asyncio.to_thread(wrapped.kill, signal="SIGTERM")
        try:
            pid1_evidence.waiting("Runtime container exit", "Runtime close and namespace fence")
            result = await asyncio.to_thread(wrapped.wait, timeout=15)
        except Exception:
            # Preserve the management-process wait site in container.log.
            await asyncio.to_thread(wrapped.kill, signal="SIGQUIT")
            raise
        assert result["StatusCode"] == 0
        pid1_evidence.waiting("container cleanup", "Testcontainers stop/remove response")
    pid1_evidence.record("container-removed")


if __name__ == "__main__":
    pytest_bazel.main()
