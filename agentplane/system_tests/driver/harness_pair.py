"""Run one case for each harness within one pytest fixture lifetime."""

from collections.abc import Awaitable, Callable

from agentplane.app.testing.client import Client
from agentplane.proto import session_pb2
from agentplane.system_tests.driver.app_environment import environment_scope
from agentplane.system_tests.driver.cleanup import resource_scope
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment import Environments
from agentplane.system_tests.driver.offered_models import models_offered_for
from agentplane.system_tests.driver.tracing import tracer

# gazelle:include_dep @pypi//protobuf


async def run_harness_pair(client: Client, run: Callable[[session_pb2.Harness, str], Awaitable[None]]) -> None:
    """Run Claude, then Codex; a failure stops the pair.

    The harnesses share the case's model server and stack. Running both at once would double the
    case's peak Environment count; a caller that creates Environments uses `run_harness_pair_in_own_environments`.
    """
    harnesses = [session_pb2.HARNESS_CLAUDE, session_pb2.HARNESS_CODEX]
    models = await models_offered_for(client, harnesses)
    for harness in harnesses:
        with tracer.start_as_current_span(
            "system_test.harness", attributes={"harness": session_pb2.Harness.Name(harness)}
        ):
            try:
                await run(harness, models[harness])
            except Exception as error:
                error.add_note(f"harness={session_pb2.Harness.Name(harness)}")
                raise


async def run_harness_pair_in_own_environments(
    cluster: Cluster, client: Client, run: Callable[[session_pb2.Harness, str, Environments], Awaitable[None]]
) -> None:
    """`run_harness_pair`, deleting each harness's Environments before the next harness starts."""

    # TODO: Move cases needing no bespoke Environment onto the worker's reused_environment(). Blockers: inbox/ack
    #   cursors carry over, mutating cases (a policy granted while running) don't fit, and the second
    #   harness could pass on state the first left behind.
    async def scoped(harness: session_pb2.Harness, model: str) -> None:
        async with resource_scope() as resources:
            environments = await resources.enter_async_context(environment_scope(cluster, client, tracer))
            await run(harness, model, environments)

    await run_harness_pair(client, scoped)
