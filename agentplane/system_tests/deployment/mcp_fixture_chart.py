"""Add the MCP acceptance fixture to the shared k3s chart."""

from __future__ import annotations

from dataclasses import replace
from pathlib import Path

import bcrypt
from agentplane_m_policyset_crds.works.allegedly.m.agentplane import PolicySet, PolicySetSpec, PolicySetSpecForProvider
from cdk8s import ApiObjectMetadata, Chart
from cdk8s_plus_34 import ConfigMap, Deployment, EnvValue, Volume
from constructs import Construct
from more_itertools import one

from agentplane.action_service.catalog import ExecutionProfile
from agentplane.mcp_edge.oauth_settings import OAuthSettings, OperatorPrincipal
from agentplane.system_tests.deployment import dex, fixture_chart, mcp_fixture_servers, mcp_servers
from agentplane.system_tests.deployment.rendered_fixture import MCP_EDGE_TEST_POLICY, DexPasswordGrant, McpInputs
from agentplane.system_tests.k3s.namespaces import NAMESPACE
from cluster.cdk8s.agentplane import actions
from cluster.cdk8s.agentplane.environment import ActionsProps, SessionDelegationProps
from cluster.cdk8s.providers.agentplane.policy_set import AutoApproveIf

DEX_IMAGE = "git.allegedly.works/ducktape-ci/agentplane-dex:unset"
MCP_EVERYTHING_IMAGE = "git.allegedly.works/ducktape-ci/agentplane-mcp-everything:unset"
OPERATOR_SECRET = "test-operator-login"
_DEX_TLS_SECRET = "test-dex-tls"
MCP_EDGE_OAUTH_SECRET = "agentplane-mcp-edge-oauth"
_TRUST_BUNDLE = "test-fixture-ca"
_TRUST_BUNDLE_KEY = "ca-certificates.crt"
_TRUST_BUNDLE_DIR = "/etc/test-fixture-ca"
_OPERATOR = dex.Operator(email="test-operator@k3s-fixture.invalid", username="test-operator", user_id="test-operator")
_OPERATOR_PASSWORD = "test-k3s-operator-password"
_MCP_EDGE_LOGIN = dex.StaticClient(
    id="test-mcp-edge-oauth",
    name="Test MCP edge OAuth",
    redirect_uri=f"{fixture_chart.MCP_EDGE_HTTP_SERVICE.url}/auth/callback",
)
_CALLER_INVENTORY_PROFILE = "caller-inventory"
_SERVICE_INVENTORY_PROFILE = "service-inventory"
OPERATOR_TOKEN_GRANT = DexPasswordGrant(
    issuer=fixture_chart.DEX_ISSUER,
    client_id=fixture_chart.APP_CLIENT_ID,
    client_secret=fixture_chart.APP_CLIENT_SECRET,
    username=_OPERATOR.email,
    password=_OPERATOR_PASSWORD,
)


def mcp_actions_props(actions: ActionsProps, mcp: McpInputs, *, inventory_profiles: bool) -> ActionsProps:
    """Return the complete Actions contract for the MCP fixture."""
    mcp_linkage = fixture_chart.linkage_client(mcp.app_origin)
    return replace(
        actions,
        mcp_servers={
            server_id: mcp_fixture_servers.oauth_fixture_server(
                server_id, client_id=mcp_linkage.id, redirect_uri=mcp_linkage.redirect_uri
            )
            for server_id in mcp_servers.OAUTH_SERVERS
        },
        action_groups={
            mcp_servers.EVERYTHING_GROUP: mcp_fixture_servers.everything_group(),
            **{
                server_id: mcp_fixture_servers.oauth_fixture_group(server_id) for server_id in mcp_servers.OAUTH_SERVERS
            },
            "sandbox": actions.action_groups["sandbox"],
        },
        oauth_secret_items=("client-secret",),
        session_delegation=SessionDelegationProps(
            direct_tools_by_group={
                "environments": frozenset({"get"} if inventory_profiles else {"list", "get"}),
                "sessions": frozenset(
                    {"create", "submit_input", "cancel_input", "interrupt_turn", "get_dispatch", "get_session"}
                ),
                # A turn listing and a bounded completion wait answer from the History Service.
                "history": frozenset({"read_turns", "wait_for_turn", "get_session_summary"}),
            },
            action_profiles_by_group=(
                {"environments": {"list": frozenset({_CALLER_INVENTORY_PROFILE, _SERVICE_INVENTORY_PROFILE})}}
                if inventory_profiles
                else {}
            ),
        ),
        execution_profiles=(
            {
                _CALLER_INVENTORY_PROFILE: ExecutionProfile(
                    mode="caller_identity", description="Read Environments bound to the calling Identity."
                ),
                _SERVICE_INVENTORY_PROFILE: ExecutionProfile(
                    mode="action_service", description="Read the component-authorized Environment inventory."
                ),
            }
            if inventory_profiles
            else {}
        ),
        # Exercise the Environment reader role supplied by the service profile in a fixture without orchestration.
        orchestration_v1=None if inventory_profiles else actions.orchestration_v1,
    )


def add_mcp_fixtures(
    chart: Chart,
    mcp: McpInputs,
    *,
    system_roots: str,
    app: fixture_chart.AppFixture,
    actions: Construct,
    edge: Construct,
    inventory_profiles: bool,
) -> None:
    """Add Dex, OAuth fixture servers and the external test caller's PolicySet.

    The caller Identity and its grant of that PolicySet are created through PolicyService once the stack is up.
    """
    mcp_edge_login = replace(_MCP_EDGE_LOGIN, redirect_uri=f"{mcp.mcp_edge_origin}/auth/callback")
    edge_oauth = _mcp_edge_oauth(mcp.mcp_edge_origin, mcp.app_origin, mcp_edge_login.id)
    fixture_chart.add_secret(
        chart,
        MCP_EDGE_OAUTH_SECRET,
        {"oauth": edge_oauth.model_dump_json(), "client-secret": "test-k3s-mcp-edge-client-secret"},
    )
    # Keep external MCP's test-only Identity within the same-principal action surface. The
    # identity-owned Sandbox in test_delegation is a different principal, so these grants let the
    # test exercise backend isolation instead of failing before delegation at Action admission.
    PolicySet(
        chart,
        "mcp-edge-test-caller-session-delegation",
        metadata=ApiObjectMetadata(name=MCP_EDGE_TEST_POLICY, namespace=NAMESPACE),
        spec=PolicySetSpec(
            for_provider=PolicySetSpecForProvider(
                rules=[
                    AutoApproveIf.exact_actions(
                        actions={"environments": ["list"]}, execution_profile_id=_CALLER_INVENTORY_PROFILE
                    )
                    if inventory_profiles
                    else AutoApproveIf.exact_actions(actions={"environments": ["list", "get"], "sessions": ["create"]})
                ]
            )
        ),
    )
    _add_mcp_fixtures(
        chart,
        mcp,
        app_login=fixture_chart.login_client(mcp.app_origin),
        mcp_linkage=fixture_chart.linkage_client(mcp.app_origin),
        mcp_edge_login=mcp_edge_login,
        system_roots=system_roots,
        dex_clients=[app.construct, actions, edge],
    )


def _add_mcp_fixtures(
    chart: Chart,
    mcp: McpInputs,
    *,
    app_login: dex.StaticClient,
    mcp_linkage: dex.StaticClient,
    mcp_edge_login: dex.StaticClient,
    system_roots: str,
    dex_clients: list[Construct],
) -> None:
    """Add Dex, its TLS trust and the MCP servers the Action groups call."""
    password_hash = bcrypt.hashpw(_OPERATOR_PASSWORD.encode(), b"$2a$10$abcdefghijklmnopqrstuu").decode()
    fixture_chart.add_secret(
        chart,
        OPERATOR_SECRET,
        {
            **dex.operator_login_data(_OPERATOR, password=_OPERATOR_PASSWORD, issuer=fixture_chart.DEX_ISSUER),
            dex.CONFIG_KEY: dex.config_yaml(
                issuer=fixture_chart.DEX_ISSUER,
                app_login=app_login,
                mcp_linkage=mcp_linkage,
                mcp_edge_login=mcp_edge_login,
                operator=_OPERATOR,
                password_hash=password_hash,
            ),
        },
    )
    fixture_chart.add_secret(
        chart, _DEX_TLS_SECRET, {"tls.crt": mcp.dex_cert, "tls.key": mcp.dex_key}, kind="kubernetes.io/tls"
    )
    trust_bundle = ConfigMap(
        chart,
        "trust-bundle",
        metadata=ApiObjectMetadata(name=_TRUST_BUNDLE, namespace=NAMESPACE),
        data={_TRUST_BUNDLE_KEY: system_roots + mcp.dex_ca_cert},
    )
    for client in dex_clients:
        _trust(client, trust_bundle)
    dex.Dex(
        chart,
        "dex",
        image=DEX_IMAGE,
        config_secret=OPERATOR_SECRET,
        tls_secret=_DEX_TLS_SECRET,
        mcp_edge_login_secret_name=MCP_EDGE_OAUTH_SECRET,
    )
    mcp_fixture_servers.add_mcp_everything(chart, image=MCP_EVERYTHING_IMAGE)
    mcp_fixture_servers.add_oauth_fixture(
        chart,
        authorization_server=fixture_chart.DEX_ISSUER,
        # The fixture fetches signing keys over Dex's plain-http port.
        jwks_uri=f"{dex.issuer(dex.service().url)}/keys",
        audience=mcp_linkage.id,
    )


def _mcp_edge_oauth(origin: str, app_origin: str, upstream_client_id: str) -> OAuthSettings:
    """The standalone edge's OAuth server at `origin`, using its own registered client at Dex."""
    files = Path(actions.MCP_OAUTH_DIR)
    return OAuthSettings(
        upstream_client_id=upstream_client_id,
        upstream_client_secret_file=files / "client-secret",
        base_url=origin,
        integration_app_url=app_origin,
        upstream_issuer=fixture_chart.DEX_ISSUER,
        upstream_subject=_OPERATOR.subject,
        approving_operator=OperatorPrincipal(issuer=fixture_chart.DEX_ISSUER, subject=_OPERATOR.subject),
    )


def _trust(workload: Construct, bundle: ConfigMap) -> None:
    """The Python clients in a workload verify Dex with `bundle`."""
    container = one(one(child for child in workload.node.find_all() if isinstance(child, Deployment)).containers)
    container.mount(_TRUST_BUNDLE_DIR, Volume.from_config_map(workload, "trust-bundle", bundle), read_only=True)
    container.env.add_variable("SSL_CERT_FILE", EnvValue.from_value(f"{_TRUST_BUNDLE_DIR}/{_TRUST_BUNDLE_KEY}"))
