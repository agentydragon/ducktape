"""Execution backends in the Runtime private companion container."""

import http.client
import os
import shlex
from collections.abc import Iterator
from contextlib import closing
from dataclasses import dataclass
from pathlib import Path
from typing import Literal

import grpc
import pytest
from python.runfiles import Runfiles
from tenacity import Retrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.env.e2e.testing import launches
from agentplane.env.runtime.execution.companion.control import control_pb2, control_pb2_grpc
from devinfra.oci.oci import load_oci_image
from testing.container_logs import LoggedContainer
from third_party.containers import debian_slim
from util.net import refusing_tcp_endpoint

# The generated gRPC stubs resolve protobuf's own stubs through direct deps.
# gazelle:include_dep @pypi//protobuf


@dataclass(frozen=True)
class ExecutorCompanion:
    url: str
    socket: Path
    container: LoggedContainer
    health_port: int

    def check_health(self) -> None:
        with closing(http.client.HTTPConnection("127.0.0.1", self.health_port, timeout=2)) as connection:
            connection.request("GET", "/healthz")
            response = connection.getresponse()
            assert response.status == 200, f"companion health returned {response.status}: {response.read()!r}"

    def kill_native_backend(self) -> None:
        """SIGKILL the native execution backend the companion started, leaving the companion to replace it."""
        result = self.container.get_wrapped_container().exec_run(["/bin/sh", "-c", _KILL_NATIVE_BACKEND])
        if result.exit_code:
            raise RuntimeError(f"could not kill native execution service: {result.output!r}")


_KILL_NATIVE_BACKEND = """
for process in /proc/[0-9]*; do
  args=$(tr '\\000' ' ' < "$process/cmdline" 2>/dev/null) || continue
  case "$args" in
    "/execution-service serve --listen "*)
      kill -KILL "${process##*/}"
      exit 0
      ;;
  esac
done
exit 1
"""


@dataclass(frozen=True)
class ExecutorCompanionStatus:
    generation: str
    owned: bool
    listen_url: str
    health_address: str


def inspect_executor_companion(path: Path) -> ExecutorCompanionStatus:
    with grpc.insecure_channel(
        f"unix://{path}", options=(("grpc.enable_retries", 0), ("grpc.use_local_subchannel_pool", 1))
    ) as channel:
        status = control_pb2_grpc.CompanionControlServiceStub(channel).Inspect(control_pb2.InspectRequest(), timeout=2)
        return ExecutorCompanionStatus(
            generation=status.generation,
            owned=status.owned,
            listen_url=status.listen_url,
            health_address=status.health_address,
        )


@pytest.fixture
def executor_implementation() -> Literal["native", "codex"]:
    """The backend the Runtime asks the companion to start."""
    return "native"


def _reserve_ports() -> tuple[str, int]:
    """Free loopback ports for the executor URL and health endpoint, released before the companion binds them.

    Another process can take one in between, so this serves only the Codex backend, which takes a URL and cannot
    inherit a listener.
    """
    with refusing_tcp_endpoint() as (host, port), refusing_tcp_endpoint() as (_, health_port):
        return f"ws://{host}:{port}", health_port


@pytest.fixture
def executor_companion(
    tmp_path: Path, executor_implementation: Literal["native", "codex"]
) -> Iterator[ExecutorCompanion]:
    debian_image = load_oci_image(debian_slim.LAYOUT_RLOCATION)
    runfiles_root = Runfiles.CreateOrRaise().root()
    execution_binary = (runfiles_root / launches.EXECUTION_BINARY).resolve()
    codex_binary = Path(str(runfiles_root / launches.CODEX_BINARY)).resolve()
    socket_path = tmp_path / "executor.sock"
    # Port 0 makes the companion open and keep both listeners itself, and the native backend inherits the
    # executor's: no other process can take either between choosing and binding.
    if executor_implementation == "native":
        listen, health_listen = "ws://127.0.0.1:0", "127.0.0.1:0"
    else:
        listen, health_port = _reserve_ports()
        health_listen = f"127.0.0.1:{health_port}"
    # The task cap counts the threads of both Go services and of a running Go command, and each exited command
    # the native backend keeps unreaped for its process retention (30 s by default). A test can run dozens of
    # commands inside that window.
    container = (
        LoggedContainer(debian_image, test_name="runner-executor-companion")
        .with_kwargs(network_mode="host", mem_limit="512m", pids_limit=512, user=f"{os.getuid()}:{os.getgid()}")
        .with_volume_mapping(str(tmp_path), str(tmp_path), mode="rw")
        .with_volume_mapping(str(execution_binary), "/execution-service", mode="ro")
        .with_volume_mapping(str(codex_binary.parent.parent), "/opt/codex", mode="ro")
        .with_command(
            shlex.join(
                [
                    "/execution-service",
                    "companion",
                    "--socket",
                    str(socket_path),
                    "--listen",
                    listen,
                    "--binary",
                    "/execution-service",
                    "--codex-binary",
                    "/opt/codex/bin/codex",
                    "--health-listen",
                    health_listen,
                ]
            )
        )
    )
    with container:
        # Until the companion starts its ownership service, inspection is unavailable.
        status = Retrying(
            stop=stop_after_delay(10), wait=wait_fixed(0.05), retry=retry_if_exception_type(grpc.RpcError), reraise=True
        )(inspect_executor_companion, socket_path)
        companion = ExecutorCompanion(
            url=status.listen_url,
            socket=socket_path,
            container=container,
            health_port=int(status.health_address.rsplit(":", 1)[1]),
        )
        companion.check_health()
        yield companion
