"""An Action waiting for an operator does not block another sampler cell."""

import asyncio
import json
import re
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from pathlib import Path
from uuid import uuid4

import grpc
import pytest
import pytest_bazel
from fastmcp import FastMCP
from google.protobuf import json_format
from google.protobuf.duration_pb2 import Duration
from python.runfiles import Runfiles

from agentplane.action_service import config_pb2
from agentplane.action_service.api import (
    action_service_pb2 as actions_pb,
    action_service_pb2_grpc as actions_rpc,
    executor_kind_pb2,
    operator_action_service_pb2 as operator_pb,
    operator_action_service_pb2_grpc as operator_rpc,
)
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2 as dispatcher_pb
from agentplane.env.native.codex.testing.responses_sse import CustomToolCall, FunctionCall, Message, response_stream
from agentplane.identity.auth import listener_pb2
from agentplane.identity.operator import config_pb2 as operator_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import ACTIONS_URI, APP_URI, CENTRAL_SAMPLER_URI, SESSION_DISPATCHER_URI
from agentplane.policy.testing.policy_controller_process import POLICY_MANAGER_URI, policy_controller
from agentplane.postgres.background import testing as background_testing
from agentplane.proto.database_pool_pb2 import DatabasePool

# Aliased: the Action Service's schema module is also `config_pb2`.
from agentplane.sampler import config_pb2 as sampler_config
from agentplane.sampler.testing import Endpoint, create_request, host_idle, service, submit_input, with_fields
from agentplane.testing.go_process import GrpcHealth, go_process
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.tls import issue_workload_leaf, make_ca
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.asgi import bind_http_server
from testing.mock_oidc import SigningKey, build_mock_oidc_app
from testing.postgres import DatabaseNames, create_temporary_database
from util.net import listen_tcp

# gazelle:include_dep //agentplane/sampler:testing_fixtures
# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//types_grpcio
# gazelle:include_dep @pypi//types_protobuf
pytest_plugins = ("agentplane.sampler.testing_fixtures", "testing.postgres_fixtures")

_GROUP = "test_echo"
_AUDIENCE = "test-actions-operator"


@dataclass(frozen=True)
class ActionFixture:
    config: sampler_config.Actions
    reader: actions_rpc.ActionServiceStub
    operator: operator_rpc.OperatorActionServiceStub
    bearer: str
    identity_uid: str
    calls: list[str]


@pytest.fixture
async def action_fixture(
    tmp_path: Path, postgres_admin_url: str, database_names: DatabaseNames
) -> AsyncIterator[ActionFixture]:
    echo = FastMCP("echo")
    calls: list[str] = []

    @echo.tool
    def message(text: str) -> str:
        calls.append(text)
        return text

    async with AsyncExitStack() as stack:

        def database() -> str:
            url = stack.enter_context(create_temporary_database(postgres_admin_url, database_names))
            return go_postgres_url(url)

        policy = await stack.enter_async_context(
            policy_controller(
                None,
                policy_namespace="sampler-actions",
                directory=tmp_path / "policy",
                client_uris={ACTIONS_URI, APP_URI},
                database_url=database(),
            )
        )
        identity = await policy.create_identity("test-identity", "Sampler's execution Identity")
        async with policy.client(POLICY_MANAGER_URI) as manager:
            baseline = await manager.create_policy_set(
                "test-identity-binding",
                {"grants": [{"autoApprove": {"exactActions": {}, "actions": {"unused": {"names": ["read"]}}}}]},
            )
        async with policy.client() as writer:
            await writer.grant_identity_policy_binding(identity, [baseline.identity.name])

        signing_key = SigningKey()
        issuer = stack.enter_context(bind_http_server())
        await stack.enter_async_context(
            issuer.serve_in_loop(build_mock_oidc_app(issuer_url=issuer.origin, signing_key=signing_key))
        )
        now = datetime.now(UTC)
        token = signing_key.sign(
            {
                "iss": issuer.origin,
                "aud": _AUDIENCE,
                "azp": _AUDIENCE,
                "sub": "test-operator",
                "iat": now,
                "exp": now + timedelta(minutes=5),
            }
        )
        echo_listener = stack.enter_context(bind_http_server())
        echo_origin = await stack.enter_async_context(echo_listener.serve_in_loop(echo.http_app(stateless_http=True)))

        ca = make_ca("sampler Action fixture")
        ca_file = tmp_path / "actions-ca.pem"
        ca_file.write_bytes(ca.cert_pem)

        def issue(uri: str) -> tuple[Path, Path]:
            directory = tmp_path / uri.rsplit("/", 1)[-1]
            directory.mkdir()
            return issue_workload_leaf(ca, uri, directory, dns_name="localhost")

        server_cert, server_key = issue(ACTIONS_URI)
        operator_cert, operator_key = issue(APP_URI)
        sampler_cert, sampler_key = issue(CENTRAL_SAMPLER_URI)
        operator_creds = grpc.ssl_channel_credentials(
            ca.cert_pem, operator_key.read_bytes(), operator_cert.read_bytes()
        )
        bound = stack.enter_context(listen_tcp())
        fd = bound.socket.fileno()
        target = f"localhost:{bound.port}"
        settings = config_pb2.Settings(
            database_pool=DatabasePool(max_open=6, max_idle=4),
            worker_timing=config_pb2.WorkerTiming(
                lease=Duration(seconds=30),
                sweep=Duration(seconds=5),
                executor_heartbeat=Duration(seconds=10),
                executor_health_timeout=Duration(seconds=45),
                drain=Duration(seconds=20),
                stop=Duration(seconds=5),
            ),
            mcp_executor_timing=config_pb2.McpExecutorTiming(
                refresh=Duration(seconds=19),
                lifecycle=Duration(seconds=3),
                execution=Duration(seconds=23),
                stable=Duration(seconds=4),
            ),
            push_timing=config_pb2.PushTiming(
                sweep=Duration(seconds=11), retry=Duration(seconds=2), send=Duration(seconds=7)
            ),
            rpc=listener_pb2.Listener(
                listen_address=f"fd:{fd}",
                tls=listener_pb2.TLS(cert_file=str(server_cert), key_file=str(server_key)),
                spiffe=listener_pb2.SpiffeAuth(ca_file=str(ca_file)),
            ),
            service_readers=[APP_URI],
            operator_services=[APP_URI],
            session_delegation_service=CENTRAL_SAMPLER_URI,
            background_migrations=background_testing.runner(),
            policy_namespace=policy.namespace,
            policy_service=policy.peer(ACTIONS_URI),
            operator_oidc=operator_config_pb2.OperatorOidc(
                issuer=issuer.origin, audience=_AUDIENCE, jwks_uri=f"{issuer.origin}/jwks"
            ),
            action_groups={
                _GROUP: config_pb2.ActionGroup(
                    title="Echo",
                    description="Wait for approval before echoing",
                    executor=config_pb2.Executor(
                        executor_kind=executor_kind_pb2.EXECUTOR_KIND_MCP,
                        description="Echo the supplied text",
                        mcp_config=config_pb2.McpExecutorConfig(
                            streamable_http=config_pb2.McpStreamableHttpConfig(
                                url=f"{echo_origin}/mcp", no_auth=config_pb2.McpStreamableHttpConfig.NoAuth()
                            )
                        ),
                    ),
                )
            },
        )
        config = tmp_path / "actions.json"
        config.write_text(json_format.MessageToJson(settings, preserving_proto_field_name=True))
        await stack.enter_async_context(
            go_process(
                Runfiles.CreateOrRaise().root() / "ducktape/agentplane/action_service/cmd/actions_/actions",
                env={"AGENTPLANE_ACTIONS_CONFIG_FILE": str(config), "AGENTPLANE_ACTIONS_DATABASE_URL": database()},
                stderr=undeclared_outputs_dir() / "actions.log",
                readiness=GrpcHealth(bound.port, operator_creds),
                grace_s=10,
                pass_fds=(fd,),
            )
        )
        bound.socket.close()
        channel = await stack.enter_async_context(grpc.aio.secure_channel(target, operator_creds))
        reader = actions_rpc.ActionServiceStub(channel)
        async with asyncio.timeout(15):
            while True:
                groups = await reader.ListActionGroups(actions_pb.ListActionGroupsRequest(), timeout=5)
                if any(group.key == _GROUP and group.available for group in groups.action_groups):
                    break
                await asyncio.sleep(0.05)

        dispatcher_cert, dispatcher_key = issue(SESSION_DISPATCHER_URI)
        dispatcher_listener = stack.enter_context(listen_tcp())
        dispatcher_fd = dispatcher_listener.socket.fileno()
        await stack.enter_async_context(
            go_process(
                Runfiles.CreateOrRaise().root()
                / "ducktape/agentplane/sampler/testing/dispatcherreflection/dispatcherreflection_/dispatcherreflection",
                env={
                    "FIXTURE_DISPATCHER_FD": str(dispatcher_fd),
                    "FIXTURE_DISPATCHER_CERT": str(dispatcher_cert),
                    "FIXTURE_DISPATCHER_KEY": str(dispatcher_key),
                    "FIXTURE_DISPATCHER_CA": str(ca_file),
                },
                stderr=undeclared_outputs_dir() / "dispatcher-reflection.log",
                readiness=GrpcHealth(
                    dispatcher_listener.port,
                    grpc.ssl_channel_credentials(ca.cert_pem, sampler_key.read_bytes(), sampler_cert.read_bytes()),
                ),
                grace_s=10,
                pass_fds=(dispatcher_fd,),
            )
        )
        dispatcher_listener.socket.close()
        dispatcher_service = dispatcher_pb.DESCRIPTOR.services_by_name["SessionDispatcherService"].full_name

        yield ActionFixture(
            sampler_config.Actions(
                target=target,
                tls=peertls_config_pb2.TLS(
                    ca_file=str(ca_file), cert_file=str(sampler_cert), key_file=str(sampler_key)
                ),
                tool_peers=[
                    peertls_config_pb2.ToolPeer(
                        target=f"127.0.0.1:{dispatcher_listener.port}",
                        server_uri=SESSION_DISPATCHER_URI,
                        service=dispatcher_service,
                        group="fixture_inbox",
                        title="Fixture Inbox",
                        refresh_interval=Duration(seconds=2),
                        refresh_timeout=Duration(seconds=2),
                        request_timeout=Duration(seconds=2),
                    )
                ],
            ),
            reader,
            operator_rpc.OperatorActionServiceStub(channel),
            token,
            identity.identity.uid,
            calls,
        )


def output_for(body: dict, call_id: str) -> list[str]:
    (output,) = [
        item["output"]
        for item in body["input"]
        if item["type"] in {"custom_tool_call_output", "function_call_output"} and item["call_id"] == call_id
    ]
    return [part["text"] for part in output]


async def test_pending_action_does_not_block_another_cell(
    database_url: str,
    endpoint: Endpoint,
    config: sampler_config.Settings,
    action_fixture: ActionFixture,
    tmp_path: Path,
) -> None:
    request = create_request(tmp_path)
    request.execution_identity.uid = action_fixture.identity_uid
    marker = f"echo-{uuid4()}"
    command_id = str(uuid4())
    async with service(with_fields(config, actions=action_fixture.config), database_url) as sampler:
        await sampler.harness_host.CreateSession(request, timeout=10)
        await submit_input(sampler, request.session_id, command_id, "Run the echo Action.")
        async with await endpoint.next() as exchange:
            await exchange.send(
                *response_stream(
                    [
                        CustomToolCall(
                            "echo",
                            "exec",
                            '// @exec: {"yield_time_ms": 1}\n'
                            f"text(await tools.{_GROUP}__message({{text: {json.dumps(marker)}}}));",
                        )
                    ],
                    model="test-model",
                ).events
            )
        async with await endpoint.next() as exchange:
            match = re.match(r"Script running with cell ID (\S+)", output_for(exchange.request.body, "echo")[0])
            assert match is not None
            cell_id = match[1]
            async with asyncio.timeout(15):
                while True:
                    page = await action_fixture.reader.QueryActionRequests(
                        actions_pb.QueryActionRequestsRequest(states=[actions_pb.ACTION_STATE_DECISION_PENDING]),
                        timeout=5,
                    )
                    if page.action_requests:
                        break
                    await asyncio.sleep(0.05)
            (pending,) = page.action_requests
            assert pending.action.group == _GROUP
            assert pending.action.name == "message"
            assert pending.arguments.fields["text"].string_value == marker
            await exchange.send(
                *response_stream(
                    [CustomToolCall("other", "exec", 'text("independent cell finished");')], model="test-model"
                ).events
            )
        async with await endpoint.next() as exchange:
            status, text = output_for(exchange.request.body, "other")
            assert status.startswith("Script completed")
            assert text == "independent cell finished"
            current = await action_fixture.reader.GetActionRequest(
                actions_pb.GetActionRequestRequest(request_id=pending.id), timeout=5
            )
            assert current.action_request.state == actions_pb.ACTION_STATE_DECISION_PENDING
            assert action_fixture.calls == []
            await action_fixture.operator.DecideActionRequest(
                operator_pb.DecideActionRequestRequest(
                    request_id=pending.id,
                    expected_version=pending.version,
                    verdict=actions_pb.VERDICT_ALLOW,
                    idempotency_key=str(uuid4()),
                ),
                metadata=(("authorization", f"Bearer {action_fixture.bearer}"),),
                timeout=5,
            )
            await exchange.send(
                *response_stream(
                    [FunctionCall("wait-echo", "wait", {"cell_id": cell_id, "yield_time_ms": 10000})],
                    model="test-model",
                ).events
            )
        async with await endpoint.next() as exchange:
            status, *parts = output_for(exchange.request.body, "wait-echo")
            assert status.startswith("Script completed")
            assert marker in "\n".join(parts)
            await exchange.send(*response_stream([Message("Echo finished.")], model="test-model").events)
        # This stack has no History: the sampler's HarnessHost reports the turn over.
        await host_idle(sampler, request.session_id)

    terminal = (
        await action_fixture.reader.GetActionRequest(
            actions_pb.GetActionRequestRequest(request_id=pending.id), timeout=5
        )
    ).action_request
    for receipt in (pending, terminal):
        assert receipt.caller_identity == request.execution_identity
        assert receipt.session_provenance.session_id == request.session_id
        assert receipt.delegating_actor.service_spiffe_id == CENTRAL_SAMPLER_URI
    assert terminal.state == actions_pb.ACTION_STATE_SUCCEEDED
    assert terminal.decision.HasField("operator")
    assert action_fixture.calls == [marker]


if __name__ == "__main__":
    pytest_bazel.main()
