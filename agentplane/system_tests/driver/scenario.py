"""Client and Environment ownership for one concurrent scenario on a shared deployment."""

from collections.abc import AsyncIterator, Callable
from contextlib import AbstractAsyncContextManager, AsyncExitStack, asynccontextmanager

from opentelemetry import trace

from agentplane.app.testing.client import Client
from agentplane.system_tests.driver import native_artifacts
from agentplane.system_tests.driver.app_environment import VMReadiness, environment_scope
from agentplane.system_tests.driver.cleanup import finish_cleanup
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.dispatcher_transport import native_client
from agentplane.system_tests.driver.environment import Environments

type ScenarioResources = Callable[[], AbstractAsyncContextManager[tuple[Client, Environments]]]


@asynccontextmanager
async def open_resources(
    cluster: Cluster,
    base_url: str,
    token: str,
    phase_tracer: trace.Tracer,
    *,
    native_diagnostics: bool = True,
    vm: VMReadiness | None = None,
) -> AsyncIterator[tuple[Client, Environments]]:
    async with AsyncExitStack() as resources:
        dispatcher = await resources.enter_async_context(native_client(cluster))
        client = await resources.enter_async_context(
            Client.connect(base_url=base_url, token=token, dispatcher=dispatcher)
        )
        environments = await resources.enter_async_context(environment_scope(cluster, client, phase_tracer, vm=vm))

        if native_diagnostics:

            async def diagnostics() -> None:
                for uid in client.opened_environment_uids:
                    with phase_tracer.start_as_current_span(
                        "system_test.diagnostics", attributes={"environment.uid": str(uid)}
                    ):
                        await native_artifacts.capture(client, environment_uid=uid)

            # ExitStack runs diagnostics before deleting guests, and closes their client last.
            resources.push_async_callback(diagnostics)
        error: BaseException | None = None
        try:
            yield client, environments
        except BaseException as caught:
            error = caught
            raise
        finally:
            # A peer can fail while this scenario is already cleaning up. Finish teardown
            # before propagating TaskGroup cancellation; the stack must outlive every guest.
            result = await finish_cleanup(
                resources.pop_all().__aexit__(
                    type(error) if error is not None else None,
                    error,
                    error.__traceback__ if error is not None else None,
                )
            )
            result.propagate(error, note="Scenario cleanup also failed")
