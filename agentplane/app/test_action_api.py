"""The real Go Action facade and its operator federation boundary."""

from __future__ import annotations

import asyncio
from collections.abc import AsyncIterator
from dataclasses import dataclass
from typing import cast

import httpx
import jwt
import pytest
import pytest_bazel
from google.protobuf.json_format import ParseDict
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.app.testing.connect import rpc
from agentplane.app.testing.connect_stream import results, rpc_stream
from agentplane.app.testing.fake_action_service import FakeActionService, served_action_service
from agentplane.app.testing.replication_process import AppProcess, OIDCProviderOptions, SandboxesAccess, app_process
from agentplane.history_service.testing.go_service import WRITER, GoHistoryService
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer

# gazelle:include_dep //agentplane/app/testing:integration_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures",)

ACTION_AUDIENCE = "test-actions"
ACTION_POLICY_SUBJECT_NAMESPACE = "action-federation-tests"
ACTION_POLICY_SUBJECT_NAME = "test-runner"
ACTION_POLICY_IDENTITY_UID = "635c9d97-4b2e-46e1-9f91-8e195cb0df02"


@dataclass
class FederationReview:
    app: AppProcess
    service: FakeActionService
    provider: OIDCProviderOptions
    issuer: str

    def browser(self) -> httpx.AsyncClient:
        return httpx.AsyncClient(
            base_url=self.app.url, cookies=self.app.cookies, headers={"Origin": self.app.url}, timeout=15
        )


@pytest.fixture
def token_renew_before_seconds() -> int:
    return 30


@pytest.fixture
def reject_refresh_token() -> bool:
    return False


@pytest.fixture
def history_writer_namespaces() -> tuple[str, ...]:
    """These tests have no Sandbox writer; retain only the scripted test writer."""
    return (WRITER.namespace,)


@pytest.fixture
async def federation_review(
    db_url: str,
    history_service: GoHistoryService,
    api_server: KubernetesApiServer,
    token_renew_before_seconds: int,
    reject_refresh_token: bool,
) -> AsyncIterator[FederationReview]:
    service = FakeActionService()
    provider = OIDCProviderOptions(
        authentik_compatible=True,
        exchange_token_audience=ACTION_AUDIENCE,
        expected_exchange_client_id=ACTION_AUDIENCE,
        reject_refresh=reject_refresh_token,
    )
    async with served_action_service(service) as (_, target):

        def action_federation(issuer: str) -> dict[str, object]:
            token_endpoint = issuer.removesuffix("agentplane/") + "token/"
            jwks_uri = issuer + "jwks/"
            return {
                "action_federation": {
                    "service_url": f"http://{target}",
                    "login_jwks_uri": jwks_uri,
                    "login_profile": "TOKEN_PROFILE_AUTHENTIK",
                    "target": {
                        "issuer": issuer,
                        "audience": ACTION_AUDIENCE,
                        "jwks_uri": jwks_uri,
                        "profile": "TOKEN_PROFILE_AUTHENTIK",
                    },
                    "scope": "openid actions",
                    "exchange": {"token_endpoint": token_endpoint},
                },
                "oidc": {"token_renew_before": f"{token_renew_before_seconds}s"},
            }

        async with app_process(
            db_url,
            history_service,
            sandboxes=SandboxesAccess(api_server.kubeconfig, ACTION_POLICY_SUBJECT_NAMESPACE),
            gateway=None,
            oidc_provider_options=provider,
            config_for_oidc_issuer=action_federation,
        ) as app:
            assert app.oidc_issuer is not None
            yield FederationReview(app, service, provider, app.oidc_issuer)


async def _list_action_requests(review: FederationReview) -> httpx.Response:
    async with review.browser() as browser:
        return await rpc(
            browser,
            "actions",
            "ListActionRequests",
            action_service_pb2.ListActionRequestsRequest(
                state=[action_service_pb2.ACTION_STATE_DECISION_PENDING], limit=3, after_id="last-id"
            ),
        )


async def _expire_login_access_token(engine: AsyncEngine) -> None:
    async with engine.begin() as connection:
        result = await connection.execute(
            text(
                "UPDATE operator_browser_session SET access_token_expires_at = now() - interval '1 second' "
                "WHERE operator_issuer IS NOT NULL"
            )
        )
    assert result.rowcount == 1


async def test_action_facade_exchanges_a_signed_login_and_builds_the_rpc(federation_review: FederationReview) -> None:
    review = federation_review
    assert review.provider.client_assertions == []

    async with httpx.AsyncClient(base_url=review.app.url, headers={"Origin": review.app.url}) as anonymous:
        assert (await rpc(anonymous, "actions", "ListActionRequests")).status_code == 401

    response = await _list_action_requests(review)

    assert response.status_code == 200, response.text
    assert len(review.provider.client_assertions) == 1
    assert len(review.service.calls) == 1
    call = review.service.calls[0]
    request = cast(action_service_pb2.ListActionRequestsRequest, call.request)
    assert call.method == "ListActionRequests"
    assert request.idempotency_key == ""
    assert request.limit == 3
    assert request.after_id == "last-id"
    assert list(request.state) == [action_service_pb2.ACTION_STATE_DECISION_PENDING]
    assert call.bearer_token is not None
    assert call.bearer_token.startswith("Bearer ")

    login_claims = jwt.decode(
        review.provider.client_assertions[0], algorithms=["RS256"], options={"verify_signature": False}
    )
    target_claims = jwt.decode(
        call.bearer_token.removeprefix("Bearer "), algorithms=["RS256"], options={"verify_signature": False}
    )
    assert login_claims["iss"] == review.issuer
    assert login_claims["aud"] == "test-agentplane"
    assert login_claims["sub"] == "test-operator"
    assert target_claims["iss"] == review.issuer
    assert target_claims["aud"] == ACTION_AUDIENCE
    assert target_claims["azp"] == ACTION_AUDIENCE
    assert target_claims["sub"] == login_claims["sub"]
    assert call.bearer_token != f"Bearer {review.provider.client_assertions[0]}"

    async with review.browser() as browser:
        # Connect ignores unknown ProtoJSON enum names. A scalar is invalid for a repeated field.
        invalid = await rpc(browser, "actions", "ListActionRequests", {"state": "ACTION_STATE_DECISION_PENDING"})
    assert invalid.status_code == 400
    assert invalid.json()["code"] == "invalid_argument"
    assert len(review.service.calls) == 1


async def test_action_exchange_uses_a_rotated_login_token_once(
    federation_review: FederationReview, engine: AsyncEngine
) -> None:
    review = federation_review
    await _expire_login_access_token(engine)
    for _ in range(2):
        response = await _list_action_requests(review)
        assert response.status_code == 200, response.text

    assert len(review.provider.refresh_tokens) == 1
    assert len(review.provider.issued_refresh_tokens) == 2
    assert review.provider.refresh_tokens == [review.provider.issued_refresh_tokens[0]]
    assert review.provider.issued_refresh_tokens[0] != review.provider.issued_refresh_tokens[1]
    assert len(review.provider.client_assertions) == 2
    assert len(review.service.calls) == 2


@pytest.mark.parametrize("reject_refresh_token", [True])
async def test_refused_refresh_requires_a_new_operator_login(
    federation_review: FederationReview, engine: AsyncEngine
) -> None:
    review = federation_review
    await _expire_login_access_token(engine)
    response = await _list_action_requests(review)

    assert response.status_code == 401, response.text
    assert response.json() == {"detail": {"code": "operator_reauthentication_required"}}
    assert len(review.provider.refresh_tokens) == 1
    assert len(review.provider.issued_refresh_tokens) == 1
    assert review.provider.client_assertions == []
    assert review.service.calls == []
    async with review.browser() as browser:
        assert (await browser.get("/auth/me")).status_code == 401


@pytest.mark.parametrize("select_identity", [False, True], ids=["service-account", "identity"])
async def test_action_policy_watch_uses_generated_facade(
    federation_review: FederationReview, select_identity: bool
) -> None:
    review = federation_review
    expected_request = action_service_pb2.WatchActionPolicyRequest()
    expected_policy = review.service.policy.action_policy
    expected_policy.synced = True
    if select_identity:
        expected_request.identity_uid = ACTION_POLICY_IDENTITY_UID
        expected_policy.identity.name = ACTION_POLICY_SUBJECT_NAME
        expected_policy.identity.uid = ACTION_POLICY_IDENTITY_UID
    else:
        expected_request.subject.namespace = ACTION_POLICY_SUBJECT_NAMESPACE
        expected_request.subject.name = ACTION_POLICY_SUBJECT_NAME
        expected_policy.subject.CopyFrom(expected_request.subject)
    async with (
        review.browser() as browser,
        rpc_stream(browser, "actions", "WatchActionPolicy", expected_request) as response,
    ):
        assert response.status_code == 200
        frames = results(response)
        initial = ParseDict(await anext(frames), action_service_pb2.WatchActionPolicyResponse())
        assert initial.action_policy == expected_policy
        changed = action_service_pb2.WatchActionPolicyResponse()
        changed.CopyFrom(initial)
        changed.action_policy.synced = False
        await review.service.policy_watch_frames.put(changed)
        async with asyncio.timeout(10):
            frame = ParseDict(await anext(frames), action_service_pb2.WatchActionPolicyResponse())
        assert frame == changed
        calls = [call for call in review.service.calls if call.method == "WatchActionPolicy"]
        assert len(calls) == 1
        assert calls[0].bearer_token
        assert calls[0].bearer_token.startswith("Bearer ")
        assert calls[0].request == expected_request
        assert not any(call.method == "GetActionPolicy" for call in review.service.calls)
    async with asyncio.timeout(10):
        await review.service.policy_watch_cancelled.wait()


if __name__ == "__main__":
    pytest_bazel.main()
