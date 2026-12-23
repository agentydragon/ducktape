"""The Dex issuer the k3s fixture's Action Service and App federation settings name. No fixture runs
Dex, and no k3s suite exchanges an operator token with the Action Service: the settings are required,
and `//agentplane/app:test_action_api` covers the exchange. Staging federates directly to the shared
Authentik.
"""

from __future__ import annotations

from pydantic import AnyHttpUrl

# gazelle:include_dep @pypi//protobuf
from agentplane.app import config_pb2
from agentplane.identity.operator import config_pb2 as operator_config_pb2  # collides with this module's config_pb2
from agentplane.system_tests.k3s.namespaces import NAMESPACE
from cluster.cdk8s.agentplane import actions

ISSUER = f"https://dex.{NAMESPACE}.svc:5554/dex"


def operator_oidc(*, app_client_id: str) -> operator_config_pb2.OperatorOidc:
    """The Action Service's view of operators logged in to the app's Dex client `app_client_id`."""
    return operator_config_pb2.OperatorOidc(
        issuer=ISSUER, audience=app_client_id, jwks_uri=f"{ISSUER}/keys", profile=operator_config_pb2.TOKEN_PROFILE_DEX
    )


def action_federation(target: operator_config_pb2.OperatorOidc) -> config_pb2.ActionFederation:
    """The app hands the Action Service the operator's own Dex token, which `target` verifies."""
    return config_pb2.ActionFederation(
        direct=config_pb2.ActionFederation.Direct(),
        service_url=str(AnyHttpUrl(actions.service(NAMESPACE).url)),
        login_jwks_uri=target.jwks_uri,
        login_profile=operator_config_pb2.TOKEN_PROFILE_DEX,
        target=target,
        scope="openid",
    )
