"""The real central sampling stack on the host: Gateway, Runner, exec-server, Environments, History, Dispatcher.

Register per module (`pytest_plugins`): every test using it starts the whole stack. The test module defines
`policy_controllers` with `workload_policy_controllers`, History among its readers. It must be the module's:
defined here, the History plugin's fixture of that name, registered after this one, would win.
"""

import asyncio
import json
import logging
import traceback
from collections.abc import AsyncIterator, Callable
from contextlib import aclosing, asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from uuid import UUID, uuid4

import pytest
from google.protobuf.json_format import MessageToDict
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine

from agentplane.controlplane.environments.testing.environment_service_process import (
    EnvironmentServiceProcess,
    run_environment_service,
)
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher import config_pb2
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    accepted_session,
)
from agentplane.controlplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess, run_dispatcher
from agentplane.env import config_pb2 as env_config_pb2  # `config_pb2` is the Session Dispatcher schema
from agentplane.env.e2e.testing import launches
from agentplane.env.e2e.testing.gateway import serve_gateway
from agentplane.env.e2e.testing.history_ingress import history_ingress
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.env.native.codex.testing.requests import InputText, ResponsesRequest
from agentplane.env.native.codex.testing.responses_sse import CustomToolCall, response_stream
from agentplane.env.native.testing.model_endpoint import ModelExchange
from agentplane.env.runtime.execution.testing.executor_companion import ExecutorCompanion, inspect_executor_companion
from agentplane.history_service.api import history_service_pb2
from agentplane.history_service.testing.go_service import GoHistoryService, go_history_service, migrate_history_database
from agentplane.identity.auth import delegation_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    ENVIRONMENT_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    SESSIONS_URI,
)
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.proto import event_log_pb2, event_pb2, session_pb2
from agentplane.sampler import config_pb2 as sampler_config_pb2  # collides with the Dispatcher's config_pb2
from agentplane.sampler.testing import Endpoint, Request, SamplerTestClient, go_sampler, settings
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from cluster.cdk8s.agentplane.subjects import ServiceAccountRef
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.postgres import create_temporary_database
from testing.sqlalchemy_engines import postgres_async_engine
from util.net import listen_tcp

# gazelle:include_dep //agentplane/env/runtime/execution/testing:executor_companion
# gazelle:include_dep //agentplane/history_service/testing:fixtures
# gazelle:include_dep //agentplane/testing:environment_fixtures
# gazelle:include_dep //agentplane/testing:codex_fixtures
# gazelle:include_dep //agentplane/testing:kubernetes_apiserver_fixtures
# gazelle:include_dep //testing:postgres_fixtures
pytest_plugins = (
    "agentplane.env.runtime.execution.testing.executor_companion",
    "agentplane.history_service.testing.fixtures",
    "agentplane.testing.environment_fixtures",
    "agentplane.testing.codex_fixtures",
    "agentplane.testing.kubernetes_apiserver_fixtures",
    "testing.postgres_fixtures",
)
logger = logging.getLogger(__name__)


async def assert_history_ready(history: GoHistoryService, session_id: str, through: int) -> None:
    summary = await history.folded(UUID(session_id), through)
    assert summary.committed_cursor >= through, summary
    assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE, summary
    entities = await history.reader.read_session_view_entities(
        history_service_pb2.ReadSessionViewEntitiesRequest(
            session_id=session_id, range=history_service_pb2.EntityRange(limit=200)
        )
    )
    (view,) = [entity.view_state for entity in entities.entities if entity.HasField("view_state")]
    assert view.operational.status == history_service_pb2.SESSION_VIEW_FEED_STATUS_ACTIVE, view
    assert not view.controls.HasField("active_turn_id"), view


def cell_blocks(exchange: ModelExchange[Request], call_id: str) -> list[str]:
    """The text blocks of one code-mode cell's result the model receives.

    A lost exec-server session also reaches the model as a separate notice output under the cell's call ID.
    """
    request = ResponsesRequest.model_validate(exchange.request.body)
    (blocks,) = [
        blocks
        for item in (*request.custom_tool_call_outputs, *request.function_call_outputs)
        if item.call_id == call_id
        for blocks in [
            [item.output] if isinstance(item.output, str) else [p.text for p in item.output if isinstance(p, InputText)]
        ]
        if blocks
        and blocks[0].startswith(
            ("Script running", "Script completed", "Script failed", "Script terminated", "Script interrupted")
        )
    ]
    return blocks


async def send_cell(exchange: ModelExchange[Request], call_id: str, source: str) -> None:
    """Answer with one code-mode cell, as the requested model."""
    async with exchange:
        await exchange.send(
            *response_stream([CustomToolCall(call_id, "exec", source)], model=exchange.request.body["model"]).events
        )


@dataclass(frozen=True)
class GatewayStack:
    endpoint: Endpoint
    environments: EnvironmentServiceProcess
    dispatcher_service: DispatcherProcess
    dispatcher: SessionDispatcherClient
    history: GoHistoryService
    sampler: SamplerTestClient
    runner: RunningRunner
    remote: EnvironmentControlClient
    sampler_database: AsyncEngine


async def seed_fixed_executor_session(
    stack: GatewayStack,
    environment: EnvironmentCluster,
    session_id: str,
    spec: session_pb2.SessionSpec,
    setup_script: str | None = None,
) -> None:
    """Seed a retained opening for tests of the fixed-executor delivery path."""
    assert spec.placement.central_sampler_v1.executor_environment_uid == environment.uid
    async with postgres_async_engine(stack.environments.database_url) as db, db.begin() as tx:
        await tx.execute(
            text("""
                INSERT INTO session_record
                    (session_id, environment_uid, spec, setup_script, state_value, execution_identity_uid,
                     service_spiffe_id, created_at, updated_at)
                VALUES (:id, :environment_uid, :spec, :setup_script, :state, :identity_uid, :actor, now(), now())
            """),
            {
                "id": session_id,
                "environment_uid": UUID(environment.uid),
                "spec": spec.SerializeToString(),
                "setup_script": setup_script,
                "state": session_dispatcher_pb2.SessionStatus.MATERIALIZATION_WAITING,
                "identity_uid": UUID(environment.execution_identity.uid),
                "actor": APP_URI,
            },
        )
        await tx.execute(text("INSERT INTO session_mailbox (session_id) VALUES (:id)"), {"id": session_id})
        await tx.execute(text("SELECT pg_notify('agentplane_dispatcher_dispatch', :id)"), {"id": session_id})
    await accepted_session(stack.dispatcher, session_id)


async def history_entry(
    history: GoHistoryService,
    session_id: str,
    matches: Callable[[event_pb2.Event], bool],
    *,
    after_cursor: int = 0,
    timeout_s: float = 30,
) -> event_log_pb2.EventEntry:
    """The first entry after `after_cursor` that History records for the Session and `matches` accepts."""
    async with (
        asyncio.timeout(timeout_s),
        aclosing(history.reader.follow_session_entries(session_id, after_cursor=after_cursor)) as entries,
    ):
        async for entry in entries:
            if matches(entry.event):
                return entry
    raise AssertionError("History's follow ended")


async def session_events(history: GoHistoryService, session_id: str) -> list[event_log_pb2.EventEntry]:
    """Every entry History has committed for the Session, page by page."""
    events: list[event_log_pb2.EventEntry] = []
    while page := (
        await history.reader.read_session_events(
            session_id, after_cursor=events[-1].cursor if events else 0, limit=1000
        )
    ).entries:
        events.extend(page)
    return events


async def turn_completed(
    history: GoHistoryService, session_id: str, turn_id: str, *, timeout_s: float = 20
) -> event_log_pb2.EventEntry:
    """The turn's completion as History records it."""
    return await history_entry(
        history,
        session_id,
        lambda event: event.HasField("turn_completed") and event.turn_completed.turn_id == turn_id,
        timeout_s=timeout_s,
    )


def _json_value(value: object) -> str:
    return value.hex() if isinstance(value, bytes) else str(value)


@asynccontextmanager
async def capture_sampler_failure(stack: GatewayStack, session_id: str) -> AsyncIterator[None]:
    """On failure keep the Session's History and every sampler table, read without knowing its columns."""
    directory = undeclared_outputs_dir()
    try:
        yield
    except BaseException:
        try:
            # The sampler's own tables first: History may be what failed.
            async with asyncio.timeout(10):
                async with stack.sampler_database.connect() as connection:
                    tables = await connection.scalars(
                        text("SELECT tablename FROM pg_tables WHERE schemaname = current_schema() ORDER BY tablename")
                    )
                    with (directory / "sampler-tables.jsonl").open("w") as output:
                        for table in tables.all():
                            rows = await connection.execute(text(f'SELECT * FROM "{table}" LIMIT 1000'))
                            for row in rows.mappings():
                                output.write(json.dumps({"table": table, **row}, default=_json_value) + "\n")
                (directory / "history-events.jsonl").write_text(
                    "".join(
                        json.dumps(MessageToDict(entry, preserving_proto_field_name=True)) + "\n"
                        for entry in await session_events(stack.history, session_id)
                    )
                )
        except Exception:
            logger.exception("Could not collect sampler failure diagnostics")
            try:
                (directory / "sampler-diagnostics-error.txt").write_text(traceback.format_exc())
            except OSError:
                logger.exception("Could not retain sampler diagnostics collection error")
        raise


def actions_delegation(prefix: str, *methods: str) -> delegation_pb2.ServiceDelegation:
    return delegation_pb2.ServiceDelegation(
        actors=(delegation_pb2.ServiceDelegator(spiffe_id=ACTIONS_URI),),
        methods=tuple(f"{prefix}/{method}" for method in methods),
    )


@pytest.fixture
def capture_code_mode_pg_waits() -> bool:
    return False


@pytest.fixture
async def gateway_stack(
    environment: EnvironmentCluster,
    database_url: str,
    postgres_admin_url: str,
    api_server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    executor_companion: ExecutorCompanion,
    tmp_path: Path,
    delegated: bool,
    executor_reconnect_timeout_s: int | None,
    capture_code_mode_pg_waits: bool,
) -> AsyncIterator[GatewayStack]:
    sampler = ServiceAccountRef(namespace="test-central", name="sampler")
    policy_controller = await policy_controllers.serving(environment.namespace)
    # Reserve the shared listener first: the Sampler and Dispatcher dial one another.
    with (
        create_temporary_database(postgres_admin_url, "central_history_" + uuid4().hex) as history_database,
        listen_tcp() as rpc_listener,
    ):
        migrate_history_database(history_database)
        async with (
            postgres_async_engine(database_url) as engine,
            Endpoint() as endpoint,
            serve_gateway(environment, tmp_path) as runner_gateway,
            run_environment_service(
                api_server.kubeconfig,
                policy_controller,
                caller_uri=APP_URI,
                sampler_executor=True,
                actions_delegation=delegated,
            ) as environments,
            go_history_service(
                history_database,
                api=api_server,
                policy_controller=policy_controller,
                policy_controllers=policy_controllers,
                directory=tmp_path,
                writer_namespaces=[sampler.namespace, environment.namespace],
                sampler_service_actor=CENTRAL_SAMPLER_URI,
                svid_ca=environments.ca,
                actions_delegation=actions_delegation(
                    "/agentplane.history_service.HistoryService",
                    "GetSessionSummary",
                    "ListSessionTurns",
                    "ReadSessionEvents",
                    "FollowSession",
                    "ReadSessionViewEntities",
                    "WatchSessionSummaries",
                )
                if delegated
                else None,
            ) as history,
        ):
            initial_companion = await asyncio.to_thread(inspect_executor_companion, executor_companion.socket)
            assert not initial_companion.owned
            config = launches.config(
                session_pb2.HARNESS_CODEX,
                endpoint.origin,
                environment_identity=environment.identity,
                state_dir=tmp_path / "runner-state",
                home=tmp_path / "runner-home",
                executor_url=executor_companion.url,
                executor_socket=executor_companion.socket,
            )
            control = env_config_pb2.EnvironmentRuntimeControl(
                listen_address="127.0.0.1:9090",
                security=peertls_config_pb2.Security(
                    mtls=environments.issue_workload_tls(
                        environment.environment_runtime_identity_uri, tmp_path / "environment-runtime-transport"
                    )
                ),
            )
            async with (
                history_ingress(history.ingress_target) as ingress,
                RunningRunner(
                    config,
                    runner_gateway,
                    history=history.reader,
                    ingress_endpoint=ingress,
                    control_endpoint=control,
                    observe_control=False,
                    controller_credentials=environments.channel_credentials(ENVIRONMENT_CONTROLLER_URI),
                    incarnation_uid=environment.pod_uid,
                ) as running_runner,
            ):
                remote = EnvironmentControlClient(
                    control_target=environments.target,
                    host_target=environments.runtime_target,
                    request_timeout_s=10,
                    channel_credentials=environments.channel_credentials(SESSIONS_URI),
                )
                await environments.wait_for_runner(remote, environment)
                sampler_settings = settings(
                    endpoint.origin,
                    None,
                    "/opt/codex/bin/codex",
                    undeclared_outputs_dir(),
                    identity_executor=sampler_config_pb2.IdentityExecutor(
                        target=f"localhost:{rpc_listener.port}",
                        tls=environments.tls_for(CENTRAL_SAMPLER_URI, server_uri=SESSION_DISPATCHER_URI),
                    ),
                    history_target=history.ingress_target,
                    history_tls=history.history_tls,
                )
                if executor_reconnect_timeout_s is not None:
                    sampler_settings.executor_reconnect_timeout.FromSeconds(executor_reconnect_timeout_s)
                async with (
                    go_sampler(
                        sampler_settings,
                        undeclared_outputs_dir(),
                        database_url,
                        wait_snapshot_url=postgres_admin_url if capture_code_mode_pg_waits else None,
                    ) as stub,
                    run_dispatcher(
                        environments,
                        policy_controller,
                        rpc_listener=rpc_listener,
                        central_sampler=config_pb2.CentralSampler(target=stub.target, tls=stub.client_tls),
                        actions_delegation=actions_delegation(
                            "/agentplane.runner_gateway.dispatcher.SessionDispatcherService",
                            "CreateSession",
                            "GetSession",
                            "SubmitInput",
                            "GetDispatch",
                        )
                        if delegated
                        else None,
                    ) as dispatcher_service,
                    SessionDispatcherClient.connect(
                        dispatcher_service.target,
                        request_timeout_s=10,
                        channel_credentials=dispatcher_service.service_credentials(APP_URI),
                    ) as dispatcher,
                ):
                    yield GatewayStack(
                        endpoint,
                        environments,
                        dispatcher_service,
                        dispatcher,
                        history,
                        stub,
                        running_runner,
                        remote,
                        engine,
                    )


@pytest.fixture
def delegated() -> bool:
    return False


@pytest.fixture
def executor_reconnect_timeout_s() -> int | None:
    """The sampler's budget for resuming a retained executor session; `None` keeps the production default."""
    return None
