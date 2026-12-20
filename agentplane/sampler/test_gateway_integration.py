"""Real central sampling through Gateway, Runner, exec-server and authenticated History."""

import asyncio
import base64
import io
import json
import logging
import os
import shlex
import traceback
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import asdict, dataclass
from pathlib import Path
from uuid import UUID, uuid4

import grpc
import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict, Parse
from PIL import Image

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.env import config_pb2 as env_config_pb2  # `config_pb2` is the Session Dispatcher schema
from agentplane.env.e2e.testing import launches
from agentplane.env.e2e.testing.gateway import serve_gateway
from agentplane.env.e2e.testing.history_ingress import history_ingress
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.env.runtime.execution import executor_pb2, executor_pb2_grpc
from agentplane.env.runtime.execution.testing.executor_companion import ExecutorCompanion, inspect_executor_companion
from agentplane.environments.testing.environment_service_process import (
    EnvironmentServiceProcess,
    run_environment_service,
)
from agentplane.grpc.calls import dial
from agentplane.history_service.api.history import history_service_pb2
from agentplane.history_service.testing.go_service import (
    GoHistoryService,
    go_history_service,
    migrate_history_database,
    wait_for_history_session,
)
from agentplane.identity.auth import delegation_pb2
from agentplane.native.codex.testing.requests import InputMessage, ResponsesRequest
from agentplane.native.codex.testing.responses_sse import (
    CustomToolCall,
    FunctionCall,
    Message,
    Reasoning,
    response_stream,
)
from agentplane.native.testing.model_endpoint import ModelExchange
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    CENTRAL_SAMPLER_URI,
    GATEWAY_RUNTIME_PROXY_URI,
    GATEWAY_SESSIONS_URI,
    HISTORY_SERVICE_URI,
    SANDBOX_CONTROLLER_URI,
)
from agentplane.policy_controller.testing.fixtures import run_policy_controllers
from agentplane.policy_controller.testing.policy_controller_process import POLICY_MANAGER_URI, PolicyControllers
from agentplane.proto import event_log_pb2, event_pb2, session_pb2
from agentplane.sampler import config_pb2 as sampler_config_pb2  # collides with the Dispatcher's config_pb2
from agentplane.sampler.api import sampler_admin_pb2, sampler_pb2
from agentplane.sampler.parent_actions_fixture import workload_actions
from agentplane.sampler.testing import (
    Endpoint,
    Request,
    SamplerTestClient,
    create_request,
    go_sampler,
    settings,
    turn_completed,
    wait_for_command,
)
from agentplane.sampler.testing_store import Store
from agentplane.sandboxes.testing.kubernetes import SandboxCluster, sandbox_cluster
from agentplane.session_dispatcher import config_pb2
from agentplane.session_dispatcher.client import SandboxControlClient
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient, admitted, create_and_wait
from agentplane.session_dispatcher.testing.dispatcher_process import DispatcherProcess, run_dispatcher
from agentplane.subjects import ServiceAccountRef
from agentplane.system_tests.driver.action_cli import submission
from agentplane.testing.electric_role import ensure_electric_role
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.postgres import DatabaseNames, create_temporary_database
from testing.sqlalchemy_engines import postgres_async_engine

# gazelle:include_dep //agentplane/env/runtime/execution/testing:executor_companion
# gazelle:include_dep //agentplane/history_service/testing:fixtures
# gazelle:include_dep //agentplane/testing:codex_fixtures
# gazelle:include_dep //agentplane/testing:kubernetes_apiserver_fixtures
# gazelle:include_dep //testing:postgres_fixtures
pytest_plugins = (
    "agentplane.env.runtime.execution.testing.executor_companion",
    "agentplane.history_service.testing.fixtures",
    "agentplane.testing.codex_fixtures",
    "agentplane.testing.kubernetes_apiserver_fixtures",
    "testing.postgres_fixtures",
)
logger = logging.getLogger(__name__)


@pytest.fixture
async def policy_controllers(
    api_server: KubernetesApiServer,
    tmp_path: Path,
    postgres_admin_url: str,
    database_names: DatabaseNames,
    history_certificate_crd: None,
) -> AsyncIterator[PolicyControllers]:
    """The Gateway and History share a test PolicyService with the production History reader scope."""
    async with run_policy_controllers(
        api_server,
        tmp_path,
        postgres_admin_url,
        database_names,
        workload_readers=frozenset({HISTORY_SERVICE_URI, ACTIONS_URI}),
    ) as controllers:
        yield controllers


@asynccontextmanager
async def capture_sampler_failure(store: Store, session_id: str) -> AsyncIterator[None]:
    directory = undeclared_outputs_dir()
    try:
        yield
    except BaseException:
        try:
            async with asyncio.timeout(5):
                with (directory / "sampler-events.jsonl").open("w") as output:
                    cursor = 0
                    while entries := await store.events(session_id, cursor):
                        for entry in entries:
                            output.write(json.dumps(MessageToDict(entry, preserving_proto_field_name=True)) + "\n")
                        cursor = entries[-1].cursor
                (directory / "sampler-intents.json").write_text(
                    json.dumps([asdict(intent) for intent in await store.intents()])
                )
                (directory / "sampler-state.json").write_text(json.dumps(asdict(await store.get_session(session_id))))
        except Exception:
            logger.exception("Could not collect sampler failure diagnostics")
            try:
                (directory / "sampler-diagnostics-error.txt").write_text(traceback.format_exc())
            except OSError:
                logger.exception("Could not retain sampler diagnostics collection error")
        raise


@pytest.fixture
async def sandbox(
    api_server: KubernetesApiServer, policy_controllers: PolicyControllers
) -> AsyncIterator[SandboxCluster]:
    async with sandbox_cluster(api_server, policy_controllers) as sandbox:
        yield sandbox


async def assert_history_ready(history: GoHistoryService, session_id: str, through: int) -> None:
    summary = await history.folded(UUID(session_id), through)
    assert summary.committed_cursor >= through, summary
    assert summary.feed_status == history_service_pb2.FEED_STATUS_ACTIVE, summary
    entities = await history.reader.read_thread_entities(
        history_service_pb2.ReadThreadEntitiesRequest(
            session_id=session_id, range=history_service_pb2.EntityRange(limit=200)
        )
    )
    (view,) = [entity.view_state for entity in entities.entities if entity.HasField("view_state")]
    assert view.operational.status == history_service_pb2.THREAD_FEED_STATUS_ACTIVE, view
    assert not view.controls.HasField("active_turn_id"), view


@dataclass(frozen=True)
class GatewayStack:
    endpoint: Endpoint
    environments: EnvironmentServiceProcess
    dispatcher_service: DispatcherProcess
    dispatcher: SessionDispatcherClient
    history: GoHistoryService
    sampler: SamplerTestClient
    runner: RunningRunner
    remote: SandboxControlClient
    store: Store


def actions_delegation(prefix: str, *methods: str) -> delegation_pb2.ServiceDelegation:
    return delegation_pb2.ServiceDelegation(
        actors=(delegation_pb2.ServiceDelegator(spiffe_id=ACTIONS_URI),),
        methods=tuple(f"{prefix}/{method}" for method in methods),
    )


@asynccontextmanager
async def gateway_stack(
    sandbox: SandboxCluster,
    database_url: str,
    postgres_admin_url: str,
    api_server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    executor_companion: ExecutorCompanion,
    code_mode_host: str,
    tmp_path: Path,
    *,
    delegated: bool = False,
) -> AsyncIterator[GatewayStack]:
    sampler = ServiceAccountRef(namespace="test-central", name="sampler")
    policy_controller = await policy_controllers.serving(sandbox.namespace)
    ensure_electric_role(postgres_admin_url)
    with (
        create_temporary_database(postgres_admin_url, "central_gateway_" + uuid4().hex) as gateway_database,
        create_temporary_database(postgres_admin_url, "central_history_" + uuid4().hex) as history_database,
    ):
        migrate_history_database(history_database)
        async with (
            postgres_async_engine(database_url) as engine,
            Endpoint() as endpoint,
            serve_gateway(sandbox, tmp_path) as runner_gateway,
            run_environment_service(
                api_server.kubeconfig,
                policy_controller,
                caller_uri=APP_URI,
                runtime_proxy_executor_callers=(CENTRAL_SAMPLER_URI,),
                actions_delegation=delegated,
            ) as environments,
            go_history_service(
                history_database,
                api=api_server,
                policy_controller=policy_controller,
                policy_controllers=policy_controllers,
                directory=tmp_path,
                writer_namespaces=[sampler.namespace, sandbox.namespace],
                sampler_service_actor=CENTRAL_SAMPLER_URI,
                svid_ca=environments.ca,
                actions_delegation=actions_delegation(
                    "/agentplane.history_service.HistoryService",
                    "GetSessionSummary",
                    "ReadSessionEvents",
                    "FollowSession",
                    "ReadThreadEntities",
                    "WatchSessionSummaries",
                )
                if delegated
                else None,
            ) as history,
        ):
            store = Store(engine)
            initial_companion = await asyncio.to_thread(inspect_executor_companion, executor_companion.socket)
            assert not initial_companion.owned
            config = launches.config(
                session_pb2.HARNESS_CODEX,
                endpoint.origin,
                sandbox=sandbox.identity,
                state_dir=tmp_path / "runner-state",
                home=tmp_path / "runner-home",
                executor_url=executor_companion.url,
                executor_socket=executor_companion.socket,
            )
            control = env_config_pb2.EnvironmentRuntimeControl(
                listen_address="127.0.0.1:9090",
                security=peertls_config_pb2.Security(
                    mtls=environments.issue_workload_tls(
                        sandbox.environment_runtime_identity_uri, tmp_path / "environment-runtime-transport"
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
                    controller_credentials=environments.channel_credentials(SANDBOX_CONTROLLER_URI),
                    incarnation_uid=sandbox.pod_uid,
                ) as running_runner,
            ):
                remote = SandboxControlClient(
                    control_target=environments.target,
                    host_target=environments.runtime_target,
                    request_timeout_s=10,
                    channel_credentials=environments.channel_credentials(GATEWAY_SESSIONS_URI),
                )
                await environments.wait_for_runner(remote, sandbox)
                sampler_settings = settings(
                    endpoint.origin,
                    None,
                    "/opt/codex/bin/codex",
                    code_mode_host,
                    undeclared_outputs_dir(),
                    gateway=sampler_config_pb2.Gateway(
                        target=environments.runtime_target,
                        tls=environments.tls_for(CENTRAL_SAMPLER_URI, server_uri=GATEWAY_RUNTIME_PROXY_URI),
                    ),
                    history_target=history.ingress_target,
                    history_tls=history.history_tls,
                )
                sampler_settings.environment_namespace = sandbox.destination.target.namespace
                sampler_settings.event_block_v2_writes = True
                async with (
                    go_sampler(sampler_settings, undeclared_outputs_dir(), database_url) as stub,
                    run_dispatcher(
                        environments,
                        policy_controller,
                        database_url=gateway_database,
                        central_sampler=config_pb2.CentralSampler(target=stub.target, tls=stub.client_tls),
                        actions_delegation=actions_delegation(
                            "/agentplane.runner_gateway.dispatcher.SessionDispatcher",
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
                        store,
                    )


async def test_gateway_shell_patch_and_history_survive_executor_loss(
    sandbox: SandboxCluster,
    database_url: str,
    postgres_admin_url: str,
    api_server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    executor_companion: ExecutorCompanion,
    code_mode_host: str,
    tmp_path: Path,
) -> None:
    request = create_request(tmp_path / "workspace")
    request.spec.placement.central_sampler_v1.executor_environment.name = sandbox.name
    request.spec.placement.central_sampler_v1.executor_environment.uid = sandbox.uid
    request.setup_script = (
        "printf before > artifact.txt\nprintf 'gateway setup stdout\\n'\nprintf 'gateway setup stderr\\n' >&2\n"
    )
    session_id = request.session_id
    async with (
        gateway_stack(
            sandbox,
            database_url,
            postgres_admin_url,
            api_server,
            policy_controllers,
            executor_companion,
            code_mode_host,
            tmp_path,
        ) as stack,
        capture_sampler_failure(stack.store, session_id),
    ):
        stub, endpoint, dispatcher = stack.sampler, stack.endpoint, stack.dispatcher
        environments, remote, running_runner = stack.environments, stack.remote, stack.runner
        history, store = stack.history, stack.store
        initial_companion = await asyncio.to_thread(inspect_executor_companion, executor_companion.socket)
        recovery = sampler_admin_pb2.RecoverSessionRequest(
            session_id=session_id, operator_note="Check missing session."
        )
        with pytest.raises(grpc.aio.AioRpcError) as bearer_rejected:
            await stub.admin.RecoverSession(recovery, metadata=(("authorization", "Bearer ignored"),), timeout=10)
        assert bearer_rejected.value.code() == grpc.StatusCode.UNAUTHENTICATED
        assert not await store.events(session_id, 0, limit=1000)
        with pytest.raises(grpc.aio.AioRpcError) as absent_session:
            await stub.admin.RecoverSession(recovery, timeout=10)
        assert absent_session.value.code() == grpc.StatusCode.NOT_FOUND
        await create_and_wait(
            dispatcher,
            request.spec,
            sandbox.execution_identity,
            session_id=session_id,
            setup_script=request.setup_script,
        )
        shell = await dispatcher.submit_input(session_id, "shell-and-patch", "Write, patch and read the file.")
        await admitted(dispatcher, shell)
        code = (
            "text(await tools.apply_patch("
            + json.dumps("*** Begin Patch\n*** Update File: artifact.txt\n@@\n-before\n+after\n*** End Patch")
            + '));\ntext(await tools.exec_command({cmd:"cat artifact.txt"}));'
            # The cell reports on the image instead of emitting it: the scripted
            # provider accepts at most 1 MiB request bodies.
            + '\nconst viewed = await tools.view_image({path:"noise.png"});'
            + "\ntext(viewed.image_url.length);\ntext(viewed.image_url.slice(-64));"
        )
        # Incompressible pixels keep the file above the relay's 1 MiB message bound.
        noise = io.BytesIO()
        Image.frombytes("RGB", (640, 640), os.urandom(640 * 640 * 3)).save(noise, format="PNG")
        assert noise.tell() > 1024 * 1024
        noise_url = "data:application/octet-stream;base64," + base64.b64encode(noise.getvalue()).decode()
        reasoning = "I will patch the artifact prepared by the setup script."
        answer = "Patched artifact: after"
        async with await endpoint.next() as exchange:
            assert (tmp_path / "workspace" / "artifact.txt").read_text() == "before"
            (tmp_path / "workspace" / "noise.png").write_bytes(noise.getvalue())
            await exchange.send(
                *response_stream(
                    [Reasoning(reasoning, "opaque-shell-patch-reasoning"), CustomToolCall("shell-patch", "exec", code)],
                    model="test-model",
                ).events
            )
        async with await endpoint.next_after_cold_tool() as exchange:
            outputs = [item for item in exchange.request.body["input"] if item["type"] == "custom_tool_call_output"]
            assert "after" in json.dumps(outputs)
            assert (tmp_path / "workspace" / "artifact.txt").read_text() == "after\n"
            assert [part["text"] for part in outputs[-1]["output"][-2:]] == [str(len(noise_url)), noise_url[-64:]]
            await exchange.send(*response_stream([Message(answer)], model="test-model").events)
        assert (
            await turn_completed(stub, session_id, "shell-and-patch", timeout_s=20)
        ).status == event_pb2.TURN_STATUS_COMPLETED
        async with dial(
            environments.runtime_target, channel_credentials=environments.channel_credentials(CENTRAL_SAMPLER_URI)
        ) as gateway_channel:
            stale_stream = executor_pb2_grpc.ExecutorStub(gateway_channel).OpenSession(
                executor_pb2.OpenSessionRequest(
                    scope=executor_pb2.ExecutionScope(
                        destination=sandbox.destination,
                        expected_incarnation_uid="stale-" + sandbox.pod_uid,
                        session_id=session_id,
                    ),
                    request_id=str(uuid4()),
                )
            )
            with pytest.raises(grpc.aio.AioRpcError) as rejected:
                await stale_stream.read()
            assert rejected.value.code() == grpc.StatusCode.FAILED_PRECONDITION

        outage_command_id = str(uuid4())
        outage_prompt = "Complete this input while History is unavailable."
        dispatch = await dispatcher.submit_input(session_id, outage_command_id, outage_prompt)
        assert dispatch.command_id == outage_command_id
        assert (await admitted(dispatcher, dispatch)).environment_uid == sandbox.uid
        outage_request = await endpoint.next()
        parsed = ResponsesRequest.model_validate(outage_request.request.body)
        assert parsed.client_metadata.session_id == session_id
        assert any(isinstance(item, InputMessage) and item.text == outage_prompt for item in parsed.input)
        active = await store.get_session(session_id)
        assert active.active_turn_id == outage_command_id
        before = await history.folded(UUID(session_id), active.cursor)
        assert before.attached.active_turn_id == outage_command_id
        prefix = list((await history.reader.read_session_events(session_id, limit=before.committed_cursor)).entries)
        assert prefix[-1].cursor == before.committed_cursor

        async def finish_with_history_stopped() -> None:
            assert history.process.process.returncode == 0
            async with history.reader.new_client() as outage_reader:
                outage_reader.request_timeout_s = 0.5
                with pytest.raises(TimeoutError):
                    await outage_reader.get_session_summary(session_id)
            await remote.list_sessions(sandbox.destination)
            async with outage_request as exchange:
                await exchange.send(
                    *response_stream(
                        [Message("This turn completed while History was unavailable.")], model="test-model"
                    ).events
                )
            assert (
                await turn_completed(stub, session_id, outage_command_id, timeout_s=20)
            ).status == event_pb2.TURN_STATUS_COMPLETED

            outage_suffix.extend(await store.events(session_id, before.committed_cursor, limit=1000))
            assert outage_suffix[-1].cursor == (await store.get_session(session_id)).cursor

        outage_suffix: list[event_log_pb2.EventEntry] = []
        await history.restart(while_stopped=finish_with_history_stopped)
        await history.reader.redial()
        (terminal,) = [
            entry
            for entry in outage_suffix
            if entry.event.HasField("turn_completed") and entry.event.turn_completed.turn_id == outage_command_id
        ]
        assert terminal.cursor > before.committed_cursor
        outage_cursor = outage_suffix[-1].cursor
        await assert_history_ready(history, session_id, outage_cursor)
        backfilled = await history.reader.read_session_events(
            session_id, after_cursor=before.committed_cursor, limit=len(outage_suffix)
        )
        assert list(backfilled.entries) == outage_suffix

        next_command_id = str(uuid4())
        next_prompt = "Complete a fresh input after History recovery."
        dispatch = await dispatcher.submit_input(session_id, next_command_id, next_prompt)
        assert dispatch.command_id == next_command_id
        assert (await admitted(dispatcher, dispatch)).environment_uid == sandbox.uid
        async with await endpoint.next() as exchange:
            parsed = ResponsesRequest.model_validate(exchange.request.body)
            assert parsed.client_metadata.session_id == session_id
            assert any(isinstance(item, InputMessage) and item.text == next_prompt for item in parsed.input)
            await exchange.send(
                *response_stream(
                    [Message("The fresh input completed after History recovery.")], model="test-model"
                ).events
            )
        assert (
            await turn_completed(stub, session_id, next_command_id, timeout_s=20)
        ).status == event_pb2.TURN_STATUS_COMPLETED
        for command_id in (outage_command_id, next_command_id):
            await wait_for_command(store, session_id, command_id, sampler_pb2.COMMAND_OUTCOME_APPLIED)
        recovered_snapshot = await store.get_session(session_id)
        await assert_history_ready(history, session_id, recovered_snapshot.cursor)
        final_page = await history.reader.read_session_events(session_id, limit=1000)
        final_history = list(final_page.entries)
        assert final_history == await store.events(session_id, 0, limit=1000)
        assert final_history[: len(prefix) + len(outage_suffix)] == [*prefix, *outage_suffix]
        assert [entry.cursor for entry in final_history] == list(
            range(final_history[0].cursor, final_history[0].cursor + len(final_history))
        )
        command_ids = {outage_command_id, next_command_id}
        settled = [
            command_id
            for entry in final_history
            if entry.event.HasField("harness_user_message_confirmed")
            for command_id in entry.event.harness_user_message_confirmed.origin_command_ids
            if command_id in command_ids
        ]
        assert settled == [outage_command_id, next_command_id]
        assert not any(
            entry.event.command_failed.command_id in command_ids or entry.event.command_noop.command_id in command_ids
            for entry in final_history
        )
        shutdown = asyncio.create_task(running_runner.stop())
        try:
            await shutdown
            # Orderly lease release fences the owned process domain and leaves the
            # companion healthy in a fresh idle generation before Runner exits.
            companion_status = await asyncio.to_thread(inspect_executor_companion, executor_companion.socket)
            assert companion_status.generation != initial_companion.generation
            assert not companion_status.owned
            await asyncio.to_thread(executor_companion.check_health)
        finally:
            if not shutdown.done():
                shutdown.cancel()
                await asyncio.gather(shutdown, return_exceptions=True)
        session = await store.get_session(session_id)
        await history.folded(UUID(session_id), session.cursor)
        original = await store.events(session_id, 0, limit=1000)
        page = await history.reader.read_session_events(session_id, limit=1000)
        assert list(page.entries) == original
        setup_events = [entry.event for entry in page.entries]
        assert sum(event.HasField("setup_started") for event in setup_events) == 1
        assert [event.setup_finished.exit_code for event in setup_events if event.HasField("setup_finished")] == [0]
        assert (
            b"".join(event.setup_output.stdout for event in setup_events if event.HasField("setup_output"))
            == b"gateway setup stdout\n"
        )
        assert (
            b"".join(event.setup_output.stderr for event in setup_events if event.HasField("setup_output"))
            == b"gateway setup stderr\n"
        )
        (shell_terminal,) = [
            entry
            for entry in page.entries
            if entry.event.HasField("turn_completed") and entry.event.turn_completed.turn_id == shell.command_id
        ]
        completed = [entry for entry in page.entries if entry.event.HasField("item_completed")]
        for text in (reasoning, answer):
            (item,) = [entry for entry in completed if entry.event.item_completed.text == text]
            assert item.event.source_sequences
            assert item.origin.source_id == shell_terminal.origin.source_id
            for sequence in item.event.source_sequences:
                source = next(entry for entry in page.entries if entry.origin.sequence == sequence)
                assert source.event.HasField("boundary_record")
        assert any(
            entry.event.item_completed.tool.succeeded and "after" in entry.event.item_completed.tool.output
            for entry in completed
        )
        entities = await history.reader.read_thread_entities(
            history_service_pb2.ReadThreadEntitiesRequest(
                session_id=session_id, range=history_service_pb2.EntityRange(limit=200)
            )
        )
        assert all(entity.session_id == session_id for entity in entities.entities)
        for text in (reasoning, answer):
            (item,) = [entry for entry in completed if entry.event.item_completed.text == text]
            (entity,) = [
                entity
                for entity in entities.entities
                if entity.HasField("item") and entity.entity_id == item.event.item_completed.item_id
            ]
            assert entity.item.HasField("text")
            assert entity.item.HasField("text_ref")
        for kind in (event_pb2.ITEM_KIND_REASONING, event_pb2.ITEM_KIND_ASSISTANT_TEXT, event_pb2.ITEM_KIND_TOOL_CALL):
            assert any(entity.HasField("item") and entity.item.kind == kind for entity in entities.entities)
        assert any(
            entity.HasField("confirmed_input") and shell.command_id in entity.confirmed_input.origin_command_ids
            for entity in entities.entities
        )
        summary = await history.reader.get_session_summary(session_id)
        assert summary.environment_uid == sandbox.uid


async def test_parent_cli_delegates_to_native_and_central_children(
    sandbox: SandboxCluster,
    database_url: str,
    postgres_admin_url: str,
    api_server: KubernetesApiServer,
    policy_controllers: PolicyControllers,
    executor_companion: ExecutorCompanion,
    code_mode_host: str,
    tmp_path: Path,
) -> None:
    async with (
        gateway_stack(
            sandbox,
            database_url,
            postgres_admin_url,
            api_server,
            policy_controllers,
            executor_companion,
            code_mode_host,
            tmp_path,
            delegated=True,
        ) as stack,
        workload_actions(
            sandbox, stack.dispatcher_service, stack.history, postgres_admin_url, tmp_path / "actions"
        ) as actions,
        sandbox.policy_controller.client(POLICY_MANAGER_URI) as manager,
    ):
        target = {"name": sandbox.destination.target.name, "uid": sandbox.destination.target.uid}
        instructions = "Standing child instruction: include the marker from the request."
        await manager.create_policy_set(
            "parent-actions",
            {
                "rules": [
                    {
                        "type": "action_auto_approve",
                        "policy": {
                            "type": "exact_actions",
                            "actions": {
                                "sessions": ["create", "submit_input", "get_session", "get_dispatch"],
                                "history": ["get_session_summary", "wait_for_turn", "read_turns"],
                            },
                        },
                    }
                ]
            },
        )
        await manager.create_policy_binding(
            "parent-actions",
            {
                "subject": {"identity": {"name": sandbox.execution_identity_name}},
                "policySetRefs": [{"name": "parent-actions"}],
            },
        )

        async def open_native(session_id: str, *, instructions: str = "") -> None:
            await create_and_wait(
                stack.dispatcher,
                session_pb2.SessionSpec(
                    placement=session_pb2.SessionPlacement(
                        environment_hosted=session_pb2.EnvironmentHostedPlacement(
                            environment=session_pb2.ExactEnvironment(name=sandbox.name, uid=sandbox.uid),
                            harness=session_pb2.HARNESS_CODEX,
                        )
                    ),
                    cwd=str(tmp_path),
                    model="test-model",
                    instructions=instructions,
                ),
                sandbox.execution_identity,
                session_id=session_id,
            )

        parent, native, central = (str(uuid4()) for _ in range(3))
        await open_native(parent)

        expected_child: tuple[str, str, bool] | None = None

        async def respond_to_child(exchange: ModelExchange[Request]) -> None:
            assert expected_child is not None
            child_input, answer, is_central = expected_child
            model_input = json.dumps(exchange.request.body["input"])
            if is_central and "CENTRAL_CHILD_OK" in model_input:
                await exchange.send(*response_stream([Message(answer)], model="test-model").events)
                return
            assert child_input in model_input
            if is_central:
                item = CustomToolCall(
                    "child-shell",
                    "exec",
                    'const result = await tools.exec_command({cmd: "printf CENTRAL_CHILD_OK"}); text(result.output);',
                )
                await exchange.send(*response_stream([item], model="test-model").events)
            else:
                assert instructions in json.dumps(exchange.request.body)
                await exchange.send(*response_stream([Message(answer)], model="test-model").events)

        async def run_cli(*arguments: str) -> str:
            command = shlex.join(["env", f"AGENTPLANE_ACTIONS_URL={actions.origin}", str(actions.cli), *arguments])
            command_id = str(uuid4())
            prompt = f"Run this CLI command: {command_id}"
            await stack.dispatcher.submit_input(parent, command_id, prompt)
            while True:
                async with await stack.endpoint.next() as exchange:
                    if prompt not in json.dumps(exchange.request.body["input"]):
                        await respond_to_child(exchange)
                        continue
                    await exchange.send(
                        *response_stream(
                            [FunctionCall(command_id, "exec_command", {"cmd": command, "workdir": str(tmp_path)})],
                            model="test-model",
                        ).events
                    )
                    break
            while True:
                async with await stack.endpoint.next_after_cold_tool() as exchange:
                    outputs = [
                        item["output"]
                        for item in exchange.request.body["input"]
                        if isinstance(item, dict)
                        and item.get("call_id") == command_id
                        and item["type"] == "function_call_output"
                    ]
                    if outputs:
                        (output,) = outputs
                        await exchange.send(*response_stream([Message("CLI finished.")], model="test-model").events)
                        break
                    await respond_to_child(exchange)
            assert isinstance(output, str)
            return output

        async def submit(
            group: str, name: str, arguments: dict, *, state: action_service_pb2.ActionState
        ) -> action_service_pb2.ActionRequest:
            output = await run_cli(
                "--json", *submission(group, name, arguments, title="Delegate through CLI", wait=True)
            )
            (raw,) = [line for line in output.splitlines() if line.startswith("{") and '"id"' in line]
            receipt = Parse(raw, action_service_pb2.ActionRequest())
            assert (receipt.action.group, receipt.action.name) == (group, name)
            assert receipt.caller_identity == sandbox.execution_identity
            assert receipt.state == state, receipt
            return receipt

        async def succeeded(group: str, name: str, **arguments: object) -> dict:
            return MessageToDict(
                (await submit(group, name, arguments, state=action_service_pb2.ACTION_STATE_SUCCEEDED)).execution.result
            )

        for group, expected_action in (
            ("sessions", "submit_input"),
            ("history", "wait_for_turn"),
            ("environments", "list"),
        ):
            assert f"{group}/{expected_action}" in await run_cli("actions", "list", group)

        def creation(session_id: str, harness: str) -> dict:
            return {
                "target": target,
                "session_id": session_id,
                "spec": {"harness": harness, "model": "test-model", "cwd": str(tmp_path / session_id)},
                "additional_instructions": instructions,
            }

        for session_id, harness in ((native, "HARNESS_CODEX"), (central, "HARNESS_CENTRAL_SAMPLER")):
            denied = await submit(
                "sessions", "create", creation(session_id, harness), state=action_service_pb2.ACTION_STATE_FAILED
            )
            assert denied.execution.error.kind == action_service_pb2.EXECUTION_ERROR_KIND_BACKEND_REFUSED
            for group, name in (("sessions", "get_session"), ("history", "get_session_summary")):
                absent = await submit(
                    group, name, {"session_id": session_id}, state=action_service_pb2.ACTION_STATE_FAILED
                )
                assert absent.execution.error.kind == action_service_pb2.EXECUTION_ERROR_KIND_TARGET_NOT_FOUND

        await open_native(native, instructions=instructions)
        existing = await succeeded("sessions", "get_session", session_id=native)
        assert existing["session"]["session_id"] == native
        assert existing["session"]["identity"] == MessageToDict(sandbox.execution_identity)
        await manager.create_policy_set(
            "bind-child",
            {
                "rules": [
                    {
                        "type": "session_access",
                        "operations": ["create"],
                        "targetIdentity": MessageToDict(sandbox.execution_identity),
                    },
                    {
                        "type": "environment",
                        "operations": ["bind_session"],
                        "environments": [
                            {"sandbox": {"name": sandbox.name, "uid": sandbox.uid}, "boundIdentity": {"self": True}}
                        ],
                    },
                ]
            },
        )
        await manager.create_policy_binding(
            "bind-child",
            {
                "subject": {"identity": {"name": sandbox.execution_identity_name}},
                "policySetRefs": [{"name": "bind-child"}],
            },
        )
        async with asyncio.timeout(15):
            while True:
                binding = await manager.get_policy_binding("bind-child")
                if binding is not None and any(
                    c.type == "EnvironmentReady" and c.status == "True" for c in binding.status.conditions
                ):
                    break
                await asyncio.sleep(0.1)
        created = await succeeded("sessions", "create", **creation(central, "HARNESS_CENTRAL_SAMPLER"))
        assert created["session"]["identity"] == MessageToDict(sandbox.execution_identity)
        retained = await stack.dispatcher.get_session(central)
        assert retained.placement.central_sampler_v1.executor_environment.uid == sandbox.uid

        for child in (native, central):
            expected: list[str] = []
            inputs: list[str] = []
            # Dispatcher creation can return before History records the child. Until then
            # read_turns can return a coverage error with no cursor, even with zero turns.
            async with asyncio.timeout(15):
                await wait_for_history_session(stack.history.reader, child)
            page = await succeeded("history", "read_turns", session_id=child, count=10)
            assert "error" not in page, page
            assert "through_cursor" in page, page
            assert page["turns"] == []
            for _ in range(2 if child == native else 1):
                child_input = f"Return child marker {uuid4()}."
                answer = f"Child answer {uuid4()}."
                command_id = str(uuid4())

                expected_child = (child_input, answer, child == central)
                child_submission = await succeeded(
                    "sessions", "submit_input", session_id=child, command_id=command_id, text=child_input
                )
                assert child_submission["dispatch"]["session_id"] == child
                waited = await succeeded(
                    "history", "wait_for_turn", session_id=child, after_cursor=page["through_cursor"], wait_seconds=30
                )
                assert waited["completed"]
                assert waited["turn"]["status"] == "TURN_STATUS_COMPLETED"
                expected_child = None
                dispatch = await succeeded("sessions", "get_dispatch", command_id=command_id)
                assert dispatch["dispatch"]["session_id"] == child
                summary = await succeeded("history", "get_session_summary", session_id=child)
                assert summary["session_id"] == child
                expected.append(answer)
                inputs.append(child_input)
                page = await succeeded("history", "read_turns", session_id=child, count=10)
                assert page["source"] == "history"
                assert [turn["final_assistant_message"] for turn in page["turns"]] == expected
                assert [entry["text"] for turn in page["turns"] for entry in turn["input"]] == inputs


if __name__ == "__main__":
    pytest_bazel.main()

# Generated protobuf stubs require their direct typing dependency.
# gazelle:include_dep @pypi//protobuf
