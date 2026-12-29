"""Focused contracts for Session creation and History-backed Session routes."""

from __future__ import annotations

from uuid import uuid4

import httpx
import pytest_bazel
from google.protobuf.json_format import MessageToDict, ParseDict

from agentplane.app.api import app_service_pb2
from agentplane.app.testing.client import Client
from agentplane.app.testing.connect import rpc
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import ENVIRONMENT, EnvironmentCluster
from agentplane.controlplane.session_dispatcher.api import session_dispatcher_pb2
from agentplane.controlplane.session_dispatcher.dispatcher.testing_client import (
    SessionDispatcherClient,
    accepted_session,
    create_and_wait,
)
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.history_service.api import history_service_pb2
from agentplane.proto import session_pb2
from agentplane.testing.retry import assertion_attempts

# These plugins provide the real App, Dispatcher, History, Environment, and Go Runtime fixtures.
# gazelle:include_dep //agentplane/app/testing:integration_fixtures
# gazelle:include_dep //agentplane/testing:runtime_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures", "agentplane.testing.runtime_fixtures")


async def test_history_openings_do_not_create_app_session_metadata(
    environment: EnvironmentCluster,
    session_dispatcher: SessionDispatcherClient,
    runner: RunningRunner,
    http: httpx.AsyncClient,
    spec: session_pb2.SessionSpec,
) -> None:
    # No app HTTP request created this Session; History owns its record independently of App metadata.
    session_id = uuid4()
    await create_and_wait(session_dispatcher, spec, environment.execution_identity, session_id=str(session_id))
    # History records the Session, while the App has no metadata row for this History-only Session.
    async for attempt in assertion_attempts(timeout=10, interval=0.1):
        with attempt:
            summary = await rpc(
                http,
                "history",
                "GetSessionSummary",
                history_service_pb2.GetSessionSummaryRequest(session_id=str(session_id)),
            )
            assert summary.status_code == 200, summary.text
            assert summary.json()["summary"]["environmentName"] == ENVIRONMENT
    metadata = await rpc(
        http, "app", "GetSessionMetadata", app_service_pb2.GetSessionMetadataRequest(session_id=str(session_id))
    )
    assert metadata.status_code == 404
    client = Client(http)
    view = await client.wait_for_session_view(session_id, timeout_s=10)
    assert view.id == session_id
    assert view.name is None
    assert session_id in {
        view.id async for view in client.session_views(environment_uid=environment.destination.target.uid)
    }
    # Client-side defaults must not create an App metadata row.
    assert (
        await rpc(
            http, "app", "GetSessionMetadata", app_service_pb2.GetSessionMetadataRequest(session_id=str(session_id))
        )
    ).status_code == 404


async def test_app_session_route_records_the_exact_dispatcher_session_and_metadata(
    environment: EnvironmentCluster,
    session_dispatcher: SessionDispatcherClient,
    runner: RunningRunner,
    http: httpx.AsyncClient,
    spec: session_pb2.SessionSpec,
) -> None:
    session_id = uuid4()
    environment_uid = environment.destination.target.uid

    opened = await rpc(
        http,
        "app",
        "CreateSession",
        app_service_pb2.CreateSessionRequest(
            session_id=str(session_id),
            environment_uid=environment_uid,
            identity_uid=environment.execution_identity_uid,
            spec=MessageToDict(spec),
        ),
    )
    assert opened.status_code == 200, opened.text
    created = ParseDict(opened.json(), app_service_pb2.CreateSessionResponse())
    assert created.session.session_id == str(session_id)

    accepted = await accepted_session(session_dispatcher, session_id)
    assert accepted.session_id == str(session_id)
    assert accepted.status.materialization == session_dispatcher_pb2.SessionStatus.MATERIALIZATION_ACCEPTED
    assert accepted.placement == spec.placement

    async for attempt in assertion_attempts(timeout=10, interval=0.1):
        with attempt:
            metadata = await rpc(
                http, "app", "GetSessionMetadata", app_service_pb2.GetSessionMetadataRequest(session_id=str(session_id))
            )
            assert metadata.status_code == 200, metadata.text
            assert metadata.json()["metadata"]["sessionId"] == str(session_id)

            summary = await rpc(
                http,
                "history",
                "GetSessionSummary",
                history_service_pb2.GetSessionSummaryRequest(session_id=str(session_id)),
            )
            assert summary.status_code == 200, summary.text
            assert summary.json()["summary"]["sessionId"] == str(session_id)
            assert (summary.json()["summary"]["environmentName"], summary.json()["summary"]["environmentUid"]) == (
                ENVIRONMENT,
                environment_uid,
            )


if __name__ == "__main__":
    pytest_bazel.main()
