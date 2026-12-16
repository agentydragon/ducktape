"""config.proto's cross-field rules hold under protovalidate-py, which checks the settings cdk8s renders."""

from pathlib import Path
from typing import Any

import protovalidate
import pytest
import pytest_bazel

from agentplane.action_service import config_pb2
from agentplane.identity.auth.listener import TLS, Listener, SPIFFEAuth
from agentplane.net.peertls.config import (
    ACTIONS_URI,
    APP_URI,
    HISTORY_SERVICE_URI,
    POLICY_CONTROLLER_URI,
    SANDBOX_CONTROLLER_URI,
    SESSION_DISPATCHER_URI,
    ClientTLS,
    PolicyServicePeer,
)

_CA = Path("/test/ca.pem")
_NAMESPACE = "test-agentplane"
_PROFILES = {
    "test-caller": config_pb2.ExecutionProfile(mode="caller_identity", description="Use the caller's authority."),
    "test-service": config_pb2.ExecutionProfile(mode="action_service", description="Use the service's authority."),
}


def _svid(server_uri: str, client_uri: str = ACTIONS_URI) -> ClientTLS:
    return ClientTLS(
        ca_file=_CA,
        server_uri=server_uri,
        cert_file=Path("/test/actions.crt"),
        key_file=Path("/test/actions.key"),
        client_uri=client_uri,
    )


def _peer(server_uri: str, *, client_uri: str = ACTIONS_URI, token_file: str = "") -> config_pb2.ServicePeer:
    return config_pb2.ServicePeer(
        target="peer.test:8443", token_file=token_file, request_timeout_s=5, tls=_svid(server_uri, client_uri).config()
    )


def _bearer_peer() -> config_pb2.ServicePeer:
    return config_pb2.ServicePeer(target="peer.test:8443", token_file="/test/token", request_timeout_s=5)


def _group(kind: str, **executor: Any) -> config_pb2.ActionGroup:
    return config_pb2.ActionGroup(
        title="Test group",
        description="A test group.",
        executor=config_pb2.Executor(kind=kind, description="A test executor.", **executor),
        available=True,
    )


def _mcp_group(
    *,
    actions: dict[str, config_pb2.Action] | None = None,
    direct_tools: list[str] | None = None,
    hidden_actions: list[str] | None = None,
) -> config_pb2.ActionGroup:
    group = _group("mcp")
    for name, action in (actions or {}).items():
        group.actions[name].CopyFrom(action)
    group.direct_tools.extend(direct_tools or [])
    group.hidden_actions.extend(hidden_actions or [])
    return group


def _pod_with_presets() -> config_pb2.ActionGroup:
    group = _group("pod", namespace="test-boxes", templates={"test-box": "A box."})
    group.executor.presets.update({"test-preset": {}})
    return group


def _orchestration() -> dict[str, Any]:
    return {
        "action_groups": {"orchestration_v1": _group("orchestration_v1", namespace=_NAMESPACE)},
        "session_dispatcher": _peer(SESSION_DISPATCHER_URI),
        "history_service": _peer(HISTORY_SERVICE_URI),
    }


def _settings(**fields: Any) -> config_pb2.Settings:
    base: dict[str, Any] = {
        "rpc": Listener(
            listen_address="0.0.0.0:8080",
            tls=TLS(cert_file=Path("/test/tls.crt"), key_file=Path("/test/tls.key")),
            auth=[SPIFFEAuth(ca_file=_CA)],
        ).config(),
        "policy_namespace": _NAMESPACE,
        "policy_service": PolicyServicePeer(target="policy.test:8443", tls=_svid(POLICY_CONTROLLER_URI)).config(),
        "execution_profiles": _PROFILES,
    }
    return config_pb2.Settings(**(base | fields))


def _server(**fields: Any) -> config_pb2.McpServer:
    return config_pb2.McpServer(
        server_id="test-server", server_url="https://mcp.test/mcp", redirect_uri="https://app.test/callback", **fields
    )


def _violations(settings: config_pb2.Settings) -> set[str]:
    return {violation.proto.rule_id for violation in protovalidate.collect_violations(settings)}


_DIRECT = config_pb2.Action(description="A direct tool.", allowed_profiles=["test-caller", "test-service"])
_METADATA = config_pb2.McpClientMetadata(url="https://actions.test/oauth/client-metadata.json", client_name="Test")


@pytest.mark.parametrize(
    "settings",
    [
        pytest.param(_settings(), id="no groups"),
        pytest.param(_settings(**_orchestration()), id="orchestration with its peers"),
        pytest.param(
            _settings(
                action_groups={
                    "sessions": _group("session_dispatcher"),
                    "history": _group("history"),
                    "environments": _group("environments"),
                }
            ),
            id="service groups",
        ),
        pytest.param(
            _settings(
                action_groups={
                    "test-mcp": _group(
                        "mcp", presentation_binding_id="test-binding", presentation_contracts={"get": "family.get"}
                    ),
                    "test-pod": _group("pod", namespace="test-boxes", templates={"test-box": "A box."}),
                    "test-direct": _mcp_group(
                        actions={
                            "get": config_pb2.Action(
                                description="Get.",
                                allowed_profiles=["test-caller"],
                                direct_tool_profile_id="test-caller",
                            ),
                            "pinned": config_pb2.Action(
                                allowed_profiles=["test-caller", "test-service"], direct_tool_profile_id="test-service"
                            ),
                        },
                        direct_tools=["get", "pinned"],
                        hidden_actions=["old"],
                    ),
                }
            ),
            id="mcp, pod and direct tools",
        ),
        pytest.param(
            _settings(
                mcp_servers={
                    "test-server": _server(client_id="test-client"),
                    "test-file": config_pb2.McpServer(
                        server_id="test-file",
                        server_url="https://mcp.test/mcp",
                        redirect_uri="https://app.test/callback",
                        client_id_file="/test/client_id",
                        use_shared_cimd=False,
                    ),
                }
            ),
            id="registered MCP clients",
        ),
        pytest.param(
            _settings(mcp_servers={"test-server": _server(use_shared_cimd=True)}, mcp_client_metadata=_METADATA),
            id="shared CIMD with its metadata",
        ),
        pytest.param(
            _settings(
                environment_service=_peer(SANDBOX_CONTROLLER_URI),
                session_service_dispatcher=_peer(SESSION_DISPATCHER_URI),
                session_service_history=_peer(HISTORY_SERVICE_URI),
                session_delegation_dispatcher=_bearer_peer(),
            ),
            id="pinned SVID peers and a bearer peer",
        ),
    ],
)
def test_accepts(settings: config_pb2.Settings) -> None:
    assert _violations(settings) == set()


@pytest.mark.parametrize(
    ("settings", "rule"),
    [
        pytest.param(
            _settings(
                policy_service=PolicyServicePeer(target="p:1", tls=_svid(POLICY_CONTROLLER_URI, APP_URI)).config()
            ),
            "settings.policy_service_caller",
            id="policy_service as another service",
        ),
        pytest.param(
            _settings(**(_orchestration() | {"session_dispatcher": None})),
            "settings.session_dispatcher",
            id="orchestration without session_dispatcher",
        ),
        pytest.param(
            _settings(history_service=_peer(HISTORY_SERVICE_URI)),
            "settings.history_service",
            id="history_service without orchestration",
        ),
        pytest.param(
            _settings(
                **(
                    _orchestration()
                    | {"action_groups": {"orchestration_v1": _group("orchestration_v1", namespace="other-test")}}
                )
            ),
            "settings.orchestration_namespace",
            id="orchestration in another namespace",
        ),
        pytest.param(
            _settings(action_groups={"history": _group("session_dispatcher")}),
            "settings.service_group",
            id="service executor under another group",
        ),
        pytest.param(
            _settings(action_groups={"test__group": _mcp_group(actions={"get": _DIRECT}, direct_tools=["get"])}),
            "settings.direct_tool_separator",
            id="separator in a direct-tool group key",
        ),
        pytest.param(
            _settings(
                action_groups={
                    "test-group": _mcp_group(actions={"get": config_pb2.Action(allowed_profiles=["test-missing"])})
                }
            ),
            "settings.allowed_profiles",
            id="unconfigured profile",
        ),
        pytest.param(
            _settings(mcp_servers={"test-server": _server(use_shared_cimd=True)}),
            "settings.mcp_client_metadata",
            id="shared CIMD without metadata",
        ),
        pytest.param(
            _settings(mcp_client_metadata=_METADATA),
            "settings.mcp_client_metadata",
            id="metadata without a shared CIMD server",
        ),
        pytest.param(
            _settings(mcp_servers={"test-other": _server(client_id="test-client")}),
            "settings.mcp_server_id",
            id="server_id other than its key",
        ),
        pytest.param(
            _settings(environment_service=_peer(SESSION_DISPATCHER_URI)),
            "settings.environment_service",
            id="environment_service at another service",
        ),
        pytest.param(
            _settings(session_service_dispatcher=_peer(HISTORY_SERVICE_URI)),
            "settings.session_service_dispatcher",
            id="session_service_dispatcher at another service",
        ),
        pytest.param(
            _settings(session_service_history=_bearer_peer()),
            "settings.session_service_history",
            id="session_service_history over a bearer",
        ),
        pytest.param(
            _settings(session_delegation_history=_peer(HISTORY_SERVICE_URI, client_uri=APP_URI)),
            "service_peer.caller",
            id="peer presenting another service's SVID",
        ),
        pytest.param(
            _settings(session_delegation_history=_peer(HISTORY_SERVICE_URI, token_file="/test/token")),
            "service_peer.caller",
            id="peer with both an SVID and a token",
        ),
        pytest.param(
            _settings(session_delegation_history=config_pb2.ServicePeer(target="p:1", request_timeout_s=5)),
            "service_peer.caller",
            id="peer without a credential",
        ),
        pytest.param(
            _settings(
                action_groups={
                    "test-group": _mcp_group(
                        actions={
                            "get": config_pb2.Action(
                                allowed_profiles=["test-caller"], direct_tool_profile_id="test-caller"
                            )
                        }
                    )
                }
            ),
            "action_group.direct_tool_profile",
            id="profile selected for an Action that is not a direct tool",
        ),
        pytest.param(
            _settings(
                action_groups={
                    "test-group": _mcp_group(
                        actions={
                            "get": config_pb2.Action(
                                allowed_profiles=["test-caller"], direct_tool_profile_id="test-service"
                            )
                        },
                        direct_tools=["get"],
                    )
                }
            ),
            "action_group.direct_tool_profile",
            id="direct tool selecting a profile it does not allow",
        ),
        pytest.param(
            _settings(action_groups={"test-group": _mcp_group(actions={"get": _DIRECT}, direct_tools=["get"])}),
            "action_group.direct_tool_profile_required",
            id="direct tool with two profiles and no selection",
        ),
        pytest.param(
            _settings(action_groups={"test-group": _mcp_group(direct_tools=["get"], hidden_actions=["get"])}),
            "action_group.hidden_direct_tool",
            id="hidden direct tool",
        ),
        pytest.param(
            _settings(
                action_groups={
                    "test-group": _group(
                        "pod", namespace="test-boxes", templates={"test-box": "A box."}, presentation_binding_id="b"
                    )
                }
            ),
            "executor.mcp_fields",
            id="pod executor with an MCP field",
        ),
        pytest.param(
            _settings(action_groups={"test-group": _group("mcp", presentation_binding_id="test-binding")}),
            "executor.presentation",
            id="presentation binding without contracts",
        ),
        pytest.param(
            _settings(action_groups={"test-group": _group("pod", namespace="test-boxes")}),
            "executor.pod_fields",
            id="pod executor without templates",
        ),
        pytest.param(
            _settings(action_groups={"test-group": _group("mcp", max_output_bytes=10)}),
            "executor.pod_fields",
            id="mcp executor with a pod limit",
        ),
        pytest.param(
            _settings(action_groups={"test-group": _group("mcp", namespace="test-boxes")}),
            "executor.namespace",
            id="mcp executor with a namespace",
        ),
        pytest.param(
            _settings(action_groups={"test-group": _pod_with_presets()}),
            "executor.presets",
            id="pod executor with presets",
        ),
        pytest.param(
            _settings(action_groups={"test-group": _mcp_group(actions={"get": config_pb2.Action(title="Get")})}),
            "action.profile_override",
            id="Action without a description or profiles",
        ),
        pytest.param(
            _settings(mcp_servers={"test-server": _server(client_id="test-client", use_shared_cimd=True)}),
            "mcp_server.client",
            id="client_id and shared CIMD",
        ),
        pytest.param(
            _settings(
                mcp_servers={"test-server": _server(use_shared_cimd=True, client_secret_file="/test/secret")},
                mcp_client_metadata=_METADATA,
            ),
            "mcp_server.shared_cimd_secret",
            id="shared CIMD with a client secret",
        ),
    ],
)
def test_refuses(settings: config_pb2.Settings, rule: str) -> None:
    assert rule in _violations(settings)


if __name__ == "__main__":
    pytest_bazel.main()
