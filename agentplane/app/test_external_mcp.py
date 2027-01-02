"""Consent and deny an external MCP Action through the real App and backends."""

import json
import logging
import ssl
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack
from dataclasses import dataclass
from functools import partial
from http import HTTPStatus
from pathlib import Path
from uuid import uuid4

import grpc
import httpx
import pytest
import pytest_bazel
from fastmcp import FastMCP
from google.protobuf import json_format
from google.protobuf.duration_pb2 import Duration
from more_itertools import one
from playwright.async_api import Playwright, expect
from python.runfiles import Runfiles

# Aliased: the MCP edge's config_pb2 is also imported.
from agentplane.action_service import config_pb2 as action_config_pb2
from agentplane.action_service.api import action_service_pb2, executor_kind_pb2, operator_action_service_pb2
from agentplane.app.oidc import OIDCSecretInputs
from agentplane.app.testing.browser_certificate import browser_certificate
from agentplane.app.testing.connect import rpc_proto
from agentplane.app.testing.go_app import AppProcess, OIDCProviderOptions, oidc_provider, oidc_settings, spawn_go_app
from agentplane.app.testing.http2_proxy import BrowserFrontend, http2_proxy
from agentplane.identity.auth import listener_pb2
from agentplane.identity.operator import config_pb2 as operator_config_pb2  # collides with this module's config_pb2
from agentplane.mcp_edge import config_pb2
from agentplane.mcp_edge.api import connection_service_pb2
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import ACTIONS_URI, APP_URI, MCP_EDGE_URI
from agentplane.policy import config_pb2 as policy_config_pb2  # collides with this module's config_pb2
from agentplane.policy.testing.policy_controller_process import POLICY_MANAGER_URI, policy_controller
from agentplane.postgres.background import testing as background_testing
from agentplane.proto.database_pool_pb2 import DatabasePool
from agentplane.system_tests.driver.action_requests import action_request, assert_echoed_result, decision_response
from agentplane.system_tests.driver.mcp_connection import connected_session
from agentplane.testing.go_process import GrpcHealth, HttpReadiness, Readiness, go_process
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.postgres_url import go_postgres_url
from agentplane.testing.retry import exception_attempts
from agentplane.testing.tls import issue_workload_leaf, make_ca
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir
from testing.asgi import serve_app_in_loop
from testing.browser.launcher import CONTAINER_BASE_BROWSER_ARGS, chromium_executable
from testing.postgres import DatabaseNames, create_temporary_database
from util.net import listen_tcp

# gazelle:include_dep //agentplane/app/testing:browser_frontend_fixtures
# gazelle:include_dep //agentplane/testing:kubernetes_apiserver_fixtures
# gazelle:include_dep //testing:postgres_fixtures
# gazelle:include_dep @pypi//protobuf
# gazelle:include_dep @pypi//types_grpcio
# gazelle:include_dep @pypi//types_protobuf
# gazelle:include_dep //util:playwright
pytest_plugins = (
    "agentplane.app.testing.browser_frontend_fixtures",
    "agentplane.testing.kubernetes_apiserver_fixtures",
    "testing.postgres_fixtures",
    "util.playwright",
)

_ACTION_NAME = "echo"
_ACTION_GROUP = "test-echo"
_PODS_EXEC = "pods_exec"
_IDENTITY_NAME = "mcp-edge-test-caller"
_OPERATOR_SUBJECT = "test-operator"


async def authorize_at_fixture_issuer(
    url: str, browser: httpx.AsyncClient, *, issuer: str, callback: str
) -> tuple[str, str]:
    # The signed fixture provider issues a code directly. The Edge still redeems it with
    # PKCE and verifies the resulting upstream token before it issues the MCP client's code.
    __tracebackhide__ = True
    authorization = httpx.URL(url)
    assert authorization.copy_with(query=None) == httpx.URL(issuer).join("../authorize/")
    assert authorization.params["code_challenge_method"] == "S256"
    assert authorization.params["code_challenge"]
    response = await browser.get(authorization)
    assert response.status_code == 302
    redirect = response.url.join(response.headers["location"])
    assert redirect.copy_with(query=None) == httpx.URL(callback)
    assert redirect.params["state"] == authorization.params["state"]
    return redirect.params["state"], redirect.params["code"]


@dataclass(frozen=True)
class ExternalMcp:
    app: AppProcess
    browser_spki: str
    bff: httpx.AsyncClient
    server: str
    issuer: str
    issuer_ca: Path
    identity_uid: str


@pytest.fixture
async def external_mcp(
    browser_frontend: BrowserFrontend,
    api_server: KubernetesApiServer,
    postgres_admin_url: str,
    database_names: DatabaseNames,
    tmp_path: Path,
    pytestconfig: pytest.Config,
) -> AsyncIterator[ExternalMcp]:
    if pytestconfig.option.showlocals:
        pytest.fail("Disable pytest local-variable dumps before external OAuth", pytrace=False)

    app_secrets = OIDCSecretInputs(
        client_id="test-agentplane", client_secret="test-secret", session_secret="test-session-secret"
    )
    issuer_options = OIDCProviderOptions(authentik_compatible=True)
    echo_server = FastMCP("operator-decision-target")

    @echo_server.tool(name=_ACTION_NAME)
    def echo(message: str) -> str:
        return f"Echo: {message}"

    @echo_server.tool(name=_PODS_EXEC)
    def pods_exec(name: str, namespace: str, command: list[str]) -> str:
        raise AssertionError("The shell preview test must leave this action pending")

    runfiles = Runfiles.CreateOrRaise().root()
    async with AsyncExitStack() as resources:
        app_listener = resources.enter_context(listen_tcp())
        outbound_ca = make_ca("component test service trust")
        service_certificates = {}
        for uri in (ACTIONS_URI, MCP_EDGE_URI, APP_URI):
            directory = tmp_path / uri.rsplit("/", 1)[-1]
            directory.mkdir()
            service_certificates[uri] = issue_workload_leaf(outbound_ca, uri, directory, dns_name="localhost")
        ca_file = tmp_path / "service-ca.pem"
        ca_file.write_bytes(outbound_ca.cert_pem)

        def client_tls(caller: str, server: str) -> peertls_config_pb2.ClientTLS:
            cert, key = service_certificates[caller]
            return peertls_config_pb2.ClientTLS(
                ca_file=str(ca_file), server_uri=server, cert_file=str(cert), key_file=str(key), client_uri=caller
            )

        def database_url() -> str:
            raw = resources.enter_context(create_temporary_database(postgres_admin_url, database_names))
            return go_postgres_url(raw)

        issuer, issuer_ca, _ = await resources.enter_async_context(
            oidc_provider(tmp_path / "oidc", client_id=app_secrets.client_id, options=issuer_options)
        )
        echo_origin = await resources.enter_async_context(serve_app_in_loop(echo_server.http_app(stateless_http=True)))
        policy = await resources.enter_async_context(
            policy_controller(
                None,
                policy_namespace="consent-test",
                directory=tmp_path / "policy",
                client_uris={ACTIONS_URI, MCP_EDGE_URI, APP_URI},
                claim_owner_kinds={MCP_EDGE_URI: policy_config_pb2.CLAIM_OWNER_KIND_CONNECTION},
                database_url=database_url(),
            )
        )
        other = await policy.create_identity("another-mcp-caller", "Identity the operator does not choose")
        identity = await policy.create_identity(_IDENTITY_NAME, "External MCP caller")
        # Actions admits Identities with a live binding. This rule cannot auto-approve the tested Echo.
        async with policy.client(POLICY_MANAGER_URI) as manager:
            policy_set = await manager.create_policy_set(
                "unrelated-action",
                {"grants": [{"autoApprove": {"exactActions": {}, "actions": {"unrelated": {"names": ["echo"]}}}}]},
            )
        async with policy.client() as writer:
            await writer.grant_identity_policy_binding(identity, [policy_set.identity.name])
            await writer.grant_identity_policy_binding(other, [policy_set.identity.name])

        async def start_service(
            binary: Path,
            *,
            config_file_env: str,
            settings: str,
            database_env: str,
            readiness: Readiness,
            pass_fds: tuple[int, ...] = (),
        ) -> None:
            name = Path(str(binary)).name
            config = tmp_path / f"{name}.yaml"
            config.write_text(settings)
            await resources.enter_async_context(
                go_process(
                    binary,
                    env={config_file_env: str(config), database_env: database_url(), "SSL_CERT_FILE": str(issuer_ca)},
                    stderr=undeclared_outputs_dir() / f"external-{name}.log",
                    readiness=readiness,
                    pass_fds=pass_fds,
                    grace_s=10,
                )
            )

        operator = operator_config_pb2.OperatorOidc(
            issuer=issuer, audience=app_secrets.client_id, jwks_uri=issuer + "jwks/"
        )
        # Connect reads are POSTs too. Use the same public origin for OIDC, consent and Chromium.
        certificate = browser_certificate(tmp_path / "browser-ingress")
        resources.enter_context(certificate.port_reservation)
        app_url = certificate.url
        action_listener = resources.enter_context(listen_tcp())
        action_fd = action_listener.socket.fileno()
        action_target = f"{action_listener.host}:{action_listener.port}"
        actions_cert, actions_key = service_certificates[ACTIONS_URI]
        actions = action_config_pb2.Settings(
            database_pool=DatabasePool(max_open=6, max_idle=4),
            worker_timing=action_config_pb2.WorkerTiming(
                lease=Duration(seconds=30),
                sweep=Duration(seconds=5),
                executor_heartbeat=Duration(seconds=10),
                executor_health_timeout=Duration(seconds=45),
                drain=Duration(seconds=20),
                stop=Duration(seconds=5),
            ),
            mcp_executor_timing=action_config_pb2.McpExecutorTiming(
                refresh=Duration(seconds=19),
                lifecycle=Duration(seconds=3),
                execution=Duration(seconds=23),
                stable=Duration(seconds=4),
            ),
            push_timing=action_config_pb2.PushTiming(
                sweep=Duration(seconds=11), retry=Duration(seconds=2), send=Duration(seconds=7)
            ),
            rpc=listener_pb2.Listener(
                listen_address=f"fd:{action_fd}",
                tls=listener_pb2.TLS(cert_file=str(actions_cert), key_file=str(actions_key)),
                spiffe=listener_pb2.SpiffeAuth(ca_file=str(ca_file)),
            ),
            service_readers=[MCP_EDGE_URI],
            operator_services=[APP_URI],
            connection_delegation_service=MCP_EDGE_URI,
            background_migrations=background_testing.runner(),
            policy_namespace=policy.namespace,
            policy_service=policy.peer(ACTIONS_URI),
            operator_oidc=operator,
            action_groups={
                _ACTION_GROUP: action_config_pb2.ActionGroup(
                    title="Echo",
                    description="Exercise the MCP request's pending approval",
                    executor=action_config_pb2.Executor(
                        executor_kind=executor_kind_pb2.EXECUTOR_KIND_MCP,
                        description="Fixture tools for approval and shell review",
                        presentation_binding_id="test-shell-tools",
                        presentation_contracts={_PODS_EXEC: "shell.pods_exec"},
                        mcp_config=action_config_pb2.McpExecutorConfig(
                            streamable_http=action_config_pb2.McpStreamableHttpConfig(
                                url=f"{echo_origin}/mcp", no_auth=action_config_pb2.McpStreamableHttpConfig.NoAuth()
                            )
                        ),
                    ),
                    direct_tools=[_ACTION_NAME],
                )
            },
        )
        app_cert, app_key = service_certificates[APP_URI]
        await start_service(
            runfiles / "ducktape/agentplane/action_service/cmd/actions_/actions",
            config_file_env="AGENTPLANE_ACTIONS_CONFIG_FILE",
            settings=json_format.MessageToJson(actions, preserving_proto_field_name=True),
            database_env="AGENTPLANE_ACTIONS_DATABASE_URL",
            pass_fds=(action_fd,),
            readiness=GrpcHealth(
                action_listener.port,
                grpc.ssl_channel_credentials(ca_file.read_bytes(), app_key.read_bytes(), app_cert.read_bytes()),
            ),
        )

        action_listener.socket.close()

        # MCP Edge binds its own HTTP and RPC sockets.
        with listen_tcp() as edge_http, listen_tcp() as edge_rpc:
            edge_http_port = edge_http.port
            edge_target = f"{edge_rpc.host}:{edge_rpc.port}"
            edge_url = f"http://{edge_http.host}:{edge_http.port}"
        edge_cert, edge_key = service_certificates[MCP_EDGE_URI]
        secret = tmp_path / "edge-upstream-secret"
        secret.write_text("fixture-edge-client-secret")
        edge = config_pb2.Settings(
            database_pool=DatabasePool(max_open=6, max_idle=4),
            actions_tls=client_tls(MCP_EDGE_URI, ACTIONS_URI),
            rpc=listener_pb2.Listener(
                listen_address=edge_target,
                tls=listener_pb2.TLS(cert_file=str(edge_cert), key_file=str(edge_key)),
                spiffe=listener_pb2.SpiffeAuth(ca_file=str(ca_file)),
            ),
            operator_services=[APP_URI],
            actions_target=action_target,
            tool_peers=[
                peertls_config_pb2.ToolPeer(
                    group="actions",
                    title="Test actions",
                    target=action_target,
                    service="agentplane.action_service.ActionService",
                    server_uri=ACTIONS_URI,
                    refresh_interval=Duration(seconds=30),
                    refresh_timeout=Duration(seconds=5),
                    request_timeout=Duration(seconds=5),
                )
            ],
            tool_list_timeout=Duration(seconds=5),
            policy_service=policy.peer(MCP_EDGE_URI),
            host="127.0.0.1",
            http_port=edge_http_port,
            operator_oidc=operator,
            identity_claims=config_pb2.IdentityClaims(
                mode="on", call_timeout=Duration(seconds=5), sync_period=Duration(seconds=1)
            ),
            oauth=config_pb2.OAuth(
                upstream_client_id="test-mcp-edge",
                upstream_client_secret_file=str(secret),
                base_url=edge_url,
                integration_app_url=app_url,
                upstream_issuer=issuer,
                upstream_subject=_OPERATOR_SUBJECT,
                approving_operator=config_pb2.OperatorPrincipal(issuer=issuer, subject=_OPERATOR_SUBJECT),
            ),
        )
        await start_service(
            runfiles / "ducktape/agentplane/mcp_edge/cmd/mcp-edge_/mcp-edge",
            config_file_env="AGENTPLANE_MCP_EDGE_CONFIG_FILE",
            settings=json_format.MessageToJson(edge, preserving_proto_field_name=True),
            database_env="AGENTPLANE_MCP_EDGE_DATABASE_URL",
            readiness=HttpReadiness(edge_url + "/readyz"),
        )

        app = await resources.enter_async_context(
            spawn_go_app(
                {
                    "database_url": database_url(),
                    "kubeconfig": str(api_server.kubeconfig),
                    "kubevirt_console_namespace": policy.namespace,
                    "policy_service_target": policy.peer(APP_URI).target,
                    "policy_service_tls": json_format.MessageToDict(
                        policy.peer(APP_URI).tls, preserving_proto_field_name=True
                    ),
                    "actions_tls": json_format.MessageToDict(
                        client_tls(APP_URI, ACTIONS_URI), preserving_proto_field_name=True
                    ),
                    "connection_service_url": f"https://{edge_target}",
                    "connection_service_tls": json_format.MessageToDict(
                        client_tls(APP_URI, MCP_EDGE_URI), preserving_proto_field_name=True
                    ),
                    "action_federation": {
                        "direct": {},
                        "service_url": f"https://{action_target}",
                        "login_jwks_uri": operator.jwks_uri,
                        "target": json_format.MessageToDict(operator, preserving_proto_field_name=True),
                        "scope": "openid",
                    },
                },
                oidc=oidc_settings(issuer=issuer, public_base_url=app_url),
                oidc_secrets=app_secrets,
                env={"SSL_CERT_FILE": str(issuer_ca)},
                listener=app_listener,
            )
        )
        await resources.enter_async_context(http2_proxy(app.url, certificate, browser_frontend))
        app.public_url = app_url
        app.login_ca = ssl.create_default_context(cafile=issuer_ca)
        app.login_ca.load_verify_locations(cafile=certificate.directory / "certificate.pem")
        previous_logging = logging.root.manager.disable
        logging.disable(logging.CRITICAL)
        try:
            await app.authenticate()
            async with httpx.AsyncClient(
                base_url=app_url, verify=app.login_ca, cookies=app.cookies, headers={"Origin": app_url}, timeout=15
            ) as bff:
                async for attempt in exception_attempts(timeout=15, interval=0.1):
                    with attempt:
                        response = await rpc_proto(
                            bff, "actions", "ListActionGroups", action_service_pb2.ListActionGroupsRequest()
                        )
                        assert response.status_code == 200
                        groups = action_service_pb2.ListActionGroupsResponse.FromString(response.content)
                        assert any(group.key == _ACTION_GROUP and group.available for group in groups.action_groups)
                yield ExternalMcp(
                    app, certificate.spki, bff, edge_url + "/mcp", issuer, issuer_ca, identity.identity.uid
                )
        finally:
            logging.disable(previous_logging)


@pytest.mark.parametrize(
    "verdict", [action_service_pb2.VERDICT_DENY, action_service_pb2.VERDICT_ALLOW], ids=["deny", "allow"]
)
async def test_external_mcp_connection_uses_its_consented_identity(
    external_mcp: ExternalMcp, verdict: action_service_pb2.Verdict
) -> None:
    operator_bff = external_mcp.bff
    response = await rpc_proto(
        operator_bff,
        "connections",
        "ListConnectionIdentities",
        connection_service_pb2.ListConnectionIdentitiesRequest(),
    )
    assert response.status_code == HTTPStatus.OK
    inventory = connection_service_pb2.ListConnectionIdentitiesResponse.FromString(response.content)
    identity = one(candidate for candidate in inventory.identities if candidate.name == _IDENTITY_NAME)
    assert identity.uid == external_mcp.identity_uid
    response = await rpc_proto(
        operator_bff, "connections", "ListConnections", connection_service_pb2.ListConnectionsRequest()
    )
    assert response.status_code == HTTPStatus.OK
    connections_before = connection_service_pb2.ListConnectionsResponse.FromString(response.content)
    connection_ids_before = {connection.id for connection in connections_before.connections}
    async with connected_session(
        server=external_mcp.server,
        operator=operator_bff,
        authorize_upstream=partial(
            authorize_at_fixture_issuer,
            issuer=external_mcp.issuer,
            callback=str(httpx.URL(external_mcp.server).join("/auth/callback")),
        ),
        identity=identity,
        ca_bundle=external_mcp.issuer_ca,
    ) as session:
        catalog = await session.list_tools()
        assert "actions__GetActionPolicy" in {tool.name for tool in catalog.tools}
        policy = await session.call_tool("actions__GetActionPolicy", arguments={})
        assert not policy.is_error
        assert policy.structured_content is not None
        assert policy.structured_content["action_policy"]["identity"] == {"name": identity.name, "uid": identity.uid}

        response = await rpc_proto(
            operator_bff, "connections", "ListConnections", connection_service_pb2.ListConnectionsRequest()
        )
        assert response.status_code == HTTPStatus.OK
        connections_after = connection_service_pb2.ListConnectionsResponse.FromString(response.content)
        connection = one(
            candidate for candidate in connections_after.connections if candidate.id not in connection_ids_before
        )
        assert connection.bound_identity == identity
        grant = one(
            candidate
            for candidate in connection.grants
            if candidate.status == connection_service_pb2.GRANT_STATUS_ACTIVE
        )

        action_marker = f"external-MCP-{connection.id}-" + "x" * 201
        submitted = await session.call_tool(
            "request_action",
            arguments={
                "request": {
                    "idempotency_key": f"system-test-{connection.id}",
                    "action": {"group": _ACTION_GROUP, "name": _ACTION_NAME},
                    "arguments": {"message": action_marker},
                    "title": "Record an external MCP receipt",
                },
                "respond_with": "receipt",
                "include_fields": ["id"],
            },
        )
        assert not submitted.is_error
        assert isinstance(submitted.structured_content, dict)
        request_id = submitted.structured_content.get("id")
        assert isinstance(request_id, str)

        pending_response = await rpc_proto(
            operator_bff,
            "actions",
            "GetActionRequest",
            action_service_pb2.GetActionRequestRequest(request_id=request_id),
        )
        assert pending_response.status_code == HTTPStatus.OK
        pending = action_request(pending_response)
        assert pending.id == request_id
        assert pending.state == action_service_pb2.ACTION_STATE_DECISION_PENDING
        assert pending.version == 1
        assert not pending.HasField("decision")
        assert not pending.HasField("execution")

        decision = operator_action_service_pb2.DecideActionRequestRequest(
            request_id=request_id, verdict=verdict, expected_version=pending.version, idempotency_key=str(uuid4())
        )
        decided_response = await rpc_proto(operator_bff, "operator-actions", "DecideActionRequest", decision)
        assert decided_response.status_code == HTTPStatus.OK
        decided = decision_response(decided_response)
        allowed = verdict == action_service_pb2.VERDICT_ALLOW
        assert decided.state == (
            action_service_pb2.ACTION_STATE_ALLOWED if allowed else action_service_pb2.ACTION_STATE_DENIED
        )
        assert decided.version == pending.version + 1
        assert decided.decision.verdict == verdict
        assert decided.decision.idempotency_key == decision.idempotency_key
        assert decided.HasField("execution") == allowed
        terminal_state = (
            action_service_pb2.ACTION_STATE_SUCCEEDED if allowed else action_service_pb2.ACTION_STATE_DENIED
        )
        async for attempt in exception_attempts(timeout=20, interval=0.2):
            with attempt:
                receipt_response = await rpc_proto(
                    operator_bff,
                    "actions",
                    "GetActionRequest",
                    action_service_pb2.GetActionRequestRequest(request_id=request_id),
                )
                assert receipt_response.status_code == HTTPStatus.OK
                receipt = action_request(receipt_response)
                assert receipt.state == terminal_state
        assert (receipt.id, receipt.idempotency_key) == (request_id, pending.idempotency_key)
        assert receipt.decision == decided.decision
        assert receipt.HasField("execution") == allowed
        if allowed:
            assert receipt.execution.id == decided.execution.id
            assert receipt.execution.state == action_service_pb2.EXECUTION_STATE_SUCCEEDED
            assert not receipt.execution.HasField("error")
            assert_echoed_result(receipt.execution.result, action_marker)

        duplicate = await rpc_proto(operator_bff, "operator-actions", "DecideActionRequest", decision)
        assert duplicate.status_code == HTTPStatus.OK
        assert decision_response(duplicate) == receipt
        decision.idempotency_key = str(uuid4())
        stale = await rpc_proto(operator_bff, "operator-actions", "DecideActionRequest", decision)
        assert stale.status_code == HTTPStatus.CONFLICT
        unchanged = await rpc_proto(
            operator_bff,
            "actions",
            "GetActionRequest",
            action_service_pb2.GetActionRequestRequest(request_id=request_id),
        )
        assert unchanged.status_code == HTTPStatus.OK
        assert action_request(unchanged) == receipt
        assert receipt.action.group == _ACTION_GROUP
        assert receipt.action.name == _ACTION_NAME
        assert receipt.arguments.fields["message"].string_value == action_marker
        assert receipt.HasField("caller_identity")
        assert not receipt.HasField("caller")
        assert receipt.caller_identity == identity
        assert receipt.delegating_actor.WhichOneof("actor") == "service_spiffe_id"
        assert receipt.delegating_actor.service_spiffe_id == MCP_EDGE_URI
        assert receipt.WhichOneof("provenance") == "connection_provenance"
        assert receipt.connection_provenance.connection_id == connection.id
        assert receipt.connection_provenance.grant_id == grant.id


async def test_pending_shell_preview_in_browser(external_mcp: ExternalMcp, playwright: Playwright) -> None:
    bff = external_mcp.bff
    response = await rpc_proto(
        bff, "connections", "ListConnectionIdentities", connection_service_pb2.ListConnectionIdentitiesRequest()
    )
    assert response.status_code == HTTPStatus.OK
    inventory = connection_service_pb2.ListConnectionIdentitiesResponse.FromString(response.content)
    identity = one(candidate for candidate in inventory.identities if candidate.uid == external_mcp.identity_uid)

    arguments = {"name": "preview-pod", "namespace": "preview", "command": ["bash", "-euc", "echo first; echo second"]}
    async with connected_session(
        server=external_mcp.server,
        operator=bff,
        authorize_upstream=partial(
            authorize_at_fixture_issuer,
            issuer=external_mcp.issuer,
            callback=str(httpx.URL(external_mcp.server).join("/auth/callback")),
        ),
        identity=identity,
        ca_bundle=external_mcp.issuer_ca,
    ) as session:
        result = await session.call_tool(
            "request_action",
            arguments={
                "request": {
                    "idempotency_key": str(uuid4()),
                    "action": {"group": _ACTION_GROUP, "name": _PODS_EXEC},
                    "arguments": arguments,
                    "title": "Review the pod command",
                },
                "respond_with": "receipt",
                "include_fields": ["id"],
            },
        )
        assert not result.is_error
        assert isinstance(result.structured_content, dict)
        request_id = result.structured_content["id"]
        assert isinstance(request_id, str)

    async with await playwright.chromium.launch(
        executable_path=chromium_executable(),
        args=[*CONTAINER_BASE_BROWSER_ARGS, f"--ignore-certificate-errors-spki-list={external_mcp.browser_spki}"],
    ) as chromium:
        page = await chromium.new_page()
        await external_mcp.app.login(page)
        await page.goto(f"{bff.base_url}#/actions/{request_id}")
        details = page.locator(".agentplane-action-operation-host")
        await expect(details.get_by_text("Formatted preview · bash -euc", exact=True)).to_be_visible(timeout=15_000)
        await expect(details.locator(".agentplane-command-call .cm-line").filter(has_text="echo")).to_have_text(
            ["echo first", "echo second"]
        )
        await details.get_by_role("switch", name="Raw").press("Space")
        raw_arguments = details.get_by_role("region", name="Exact arguments", exact=True)
        await expect(raw_arguments).to_be_visible()
        lines = raw_arguments.locator(".cm-line")
        await expect(lines.filter(has_text="echo first; echo second")).to_be_visible()
        assert json.loads("\n".join(await lines.all_text_contents())) == arguments
    response = await rpc_proto(
        bff, "actions", "GetActionRequest", action_service_pb2.GetActionRequestRequest(request_id=request_id)
    )
    assert response.status_code == HTTPStatus.OK
    pending = action_request(response)
    assert pending.state == action_service_pb2.ACTION_STATE_DECISION_PENDING
    assert not pending.HasField("execution")


if __name__ == "__main__":
    pytest_bazel.main()
