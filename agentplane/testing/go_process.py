"""Run a built Go service as a child process in a test: wait until it is ready, stop it as a Pod's TERM would, and
optionally replace it whenever it exits, as its Deployment would."""

from __future__ import annotations

import asyncio
import logging
import signal
from collections.abc import AsyncIterator, Awaitable, Callable, Iterator, Mapping, Sequence
from contextlib import AsyncExitStack, asynccontextmanager, contextmanager
from dataclasses import dataclass, field
from itertools import count
from pathlib import Path
from uuid import uuid4

import grpc
import httpx
from grpc_health.v1 import health_pb2, health_pb2_grpc
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.testing.retry import exception_attempts
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from util.net import Listener

# The generated health stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf

logger = logging.getLogger(__name__)

_DUMP_SECONDS = 5
_READY_SECONDS = 20


@dataclass(frozen=True)
class GrpcHealth:
    """Ready once the standard gRPC health service on `port` reports SERVING."""

    port: int
    credentials: grpc.ChannelCredentials | None = None


@dataclass(frozen=True)
class HttpReadiness:
    """Ready once a GET of `url` answers 2xx."""

    url: str


type Readiness = GrpcHealth | HttpReadiness


@dataclass
class GoProcess:
    process: asyncio.subprocess.Process
    stderr: Path
    readiness: Readiness
    # Set by `kill`: the stop then expects SIGKILL's exit status instead of a clean exit.
    killed: bool = field(default=False, init=False)

    @contextmanager
    def paused(self) -> Iterator[None]:
        """Suspend the child for a simulated outage and resume it on every exit path."""
        self.process.send_signal(signal.SIGSTOP)
        try:
            yield
        finally:
            self.process.send_signal(signal.SIGCONT)

    def terminate(self) -> None:
        self.process.terminate()

    async def kill(self) -> None:
        """Crash the child without a graceful shutdown, as an OOM kill or node loss would."""
        self.killed = True
        self.process.kill()
        assert await self.process.wait() == -signal.SIGKILL

    async def health(self, *, serving: bool) -> None:
        """Until the readiness verdict on the gRPC health listener is `serving`; fails at once if the process died."""
        if not isinstance(self.readiness, GrpcHealth):
            raise TypeError(f"process has no gRPC health listener: {self.readiness=}")
        expected = health_pb2.HealthCheckResponse.SERVING if serving else health_pb2.HealthCheckResponse.NOT_SERVING
        health = self.readiness
        channel = (
            grpc.aio.secure_channel(f"localhost:{health.port}", health.credentials)
            if health.credentials is not None
            else grpc.aio.insecure_channel(f"127.0.0.1:{health.port}")
        )
        async with channel:
            stub = health_pb2_grpc.HealthStub(channel)
            async for attempt in exception_attempts(timeout=_READY_SECONDS, interval=0.05):
                with attempt:
                    assert self.process.returncode is None, (
                        f"process exited with {self.process.returncode}:\n{await asyncio.to_thread(self.stderr.read_text)}"
                    )
                    assert (await stub.Check(health_pb2.HealthCheckRequest(), timeout=0.5)).status == expected
                    return
        raise AssertionError("health retry exhausted")

    async def _http_ready(self, url: str) -> None:
        # Never route the loopback probe through a proxy a test configured in the environment. The probe is plain
        # HTTP: verify=False skips loading the CA bundle, which blocked the event loop for seconds on busy executors.
        async with httpx.AsyncClient(timeout=0.5, trust_env=False, verify=False) as client:
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(_READY_SECONDS),
                wait=wait_fixed(0.05),
                retry=retry_if_exception_type(httpx.HTTPError),
                reraise=True,
            ):
                with attempt:
                    assert self.process.returncode is None, (
                        f"process exited with {self.process.returncode}:\n{await asyncio.to_thread(self.stderr.read_text)}"
                    )
                    (await client.get(url)).raise_for_status()
                    return
        raise AssertionError("readiness retry exhausted")

    async def ready(self) -> None:
        if isinstance(self.readiness, GrpcHealth):
            await self.health(serving=True)
        else:
            await self._http_ready(self.readiness.url)


async def _spawn(
    binary: Path, *, env: Mapping[str, str], stderr: Path, readiness: Readiness, pass_fds: Sequence[int]
) -> GoProcess:
    with stderr.open("wb") as log:
        # No collector runs here: write spans as JSON lines into this process's log instead of
        # waiting on OTLP export. A short batch delay keeps spans of a process killed mid-test.
        process_env = {**env, "OTEL_TRACES_EXPORTER": "console", "OTEL_BSP_SCHEDULE_DELAY": "500"}
        process = await asyncio.create_subprocess_exec(
            binary, env=process_env, stdout=log, stderr=log, pass_fds=tuple(pass_fds)
        )
    return GoProcess(process=process, stderr=stderr, readiness=readiness)


async def _stop(running: GoProcess, *, grace_s: float, body_error: BaseException | None) -> None:
    """TERM the process and expect a clean exit within `grace_s`, as a Pod's termination grace period would."""
    process = running.process
    if process.returncode is None:
        process.terminate()
    try:
        async with asyncio.timeout(grace_s):
            await process.wait()
    except TimeoutError:
        # QUIT makes a Go process dump its goroutines to stderr: what it was waiting on.
        process.send_signal(signal.SIGQUIT)
        try:
            async with asyncio.timeout(_DUMP_SECONDS):
                await process.wait()
        except TimeoutError:
            process.kill()
            await process.wait()
        stopped = await asyncio.to_thread(running.stderr.read_text)
        # Keep the test's own failure in view: it may be what left the process busy.
        raise AssertionError(f"process did not terminate within its grace budget:\n{stopped}") from body_error
    assert process.returncode == (-signal.SIGKILL if running.killed else 0), await asyncio.to_thread(
        running.stderr.read_text
    )


@asynccontextmanager
async def go_process(
    binary: Path,
    *,
    env: Mapping[str, str],
    stderr: Path,
    readiness: Readiness,
    grace_s: float,
    pass_fds: Sequence[int] = (),
) -> AsyncIterator[GoProcess]:
    """`binary` with only `env` and inherited descriptors, once `readiness` holds."""
    running = await _spawn(binary, env=env, stderr=stderr, readiness=readiness, pass_fds=pass_fds)
    body_error: BaseException | None = None
    try:
        await running.ready()
        yield running
    except BaseException as error:
        body_error = error
        raise
    finally:
        await _stop(running, grace_s=grace_s, body_error=body_error)


@dataclass
class SupervisedGoProcess:
    """A service that is replaced each time it exits, as a Deployment's Pod restarts its container."""

    # The live generation. It changes when the supervisor starts a replacement.
    current: GoProcess


@asynccontextmanager
async def supervised_go_process(
    binary: Path,
    *,
    env: Mapping[str, str],
    log_name: str,
    readiness: Readiness,
    grace_s: float,
    pass_fds: Sequence[int] = (),
) -> AsyncIterator[SupervisedGoProcess]:
    """`binary` as `go_process` runs it, started again on the same inherited descriptors whenever it exits before
    the context ends. Each generation logs to its own file.

    A stalled API server can cost a leader-elected controller its Lease, and the controller then exits for
    Kubernetes to restart it. Without the restart, the services that only read from it go down with it.
    """
    log_id = uuid4().hex
    generations = count()

    async def spawn() -> GoProcess:
        stderr = undeclared_outputs_dir() / f"{log_name}-{log_id}-{next(generations)}.log"
        return await _spawn(binary, env=env, stderr=stderr, readiness=readiness, pass_fds=pass_fds)

    supervised = SupervisedGoProcess(current=await spawn())

    async def supervise() -> None:
        while True:
            exited = supervised.current
            status = await exited.process.wait()
            logger.warning(f"{log_name} exited, starting a replacement: {status=} {exited.stderr=}")
            supervised.current = await spawn()
            await supervised.current.ready()

    supervisor: asyncio.Task[None] | None = None
    body_error: BaseException | None = None
    try:
        await supervised.current.ready()
        supervisor = asyncio.create_task(supervise())
        yield supervised
    except BaseException as error:
        body_error = error
        raise
    finally:
        if supervisor is not None:
            supervisor.cancel()
            await asyncio.wait([supervisor])
        await _stop(supervised.current, grace_s=grace_s, body_error=body_error)
        if supervisor is not None and not supervisor.cancelled():
            # A replacement that never became ready.
            supervisor.result()


type WhileStopped = Callable[[], Awaitable[None]]
type RestartGoProcess = Callable[[WhileStopped | None], Awaitable[GoProcess]]


@asynccontextmanager
async def restartable_grpc_service(
    binary: Path, *, env: Mapping[str, str], listener: Listener, credentials: grpc.ChannelCredentials, log_name: str
) -> AsyncIterator[tuple[GoProcess, RestartGoProcess]]:
    """Restart on the same inherited socket, running the outage callback between generations."""
    log_id = uuid4().hex
    generations = count()
    async with AsyncExitStack() as stack:

        async def start() -> GoProcess:
            return await stack.enter_async_context(
                go_process(
                    binary,
                    env=env,
                    stderr=undeclared_outputs_dir() / f"{log_name}-{log_id}-{next(generations)}.log",
                    readiness=GrpcHealth(port=listener.port, credentials=credentials),
                    grace_s=10,
                    pass_fds=(listener.socket.fileno(),),
                )
            )

        async def restart(while_stopped: WhileStopped | None) -> GoProcess:
            await stack.aclose()
            if while_stopped is not None:
                await while_stopped()
            return await start()

        yield await start(), restart
