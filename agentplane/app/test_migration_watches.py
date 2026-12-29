"""Operator migration watches through the real App's four Connect routes."""

from collections.abc import AsyncIterator
from contextlib import aclosing
from pathlib import Path
from typing import override

import grpc
import httpx
import pytest
import pytest_bazel
from google.protobuf.json_format import MessageToDict

from agentplane.app.testing.connect_stream import data_frames, frame
from agentplane.app.testing.fake_action_service import action_federation_config
from agentplane.app.testing.go_app import AppProcess, OIDCProviderOptions
from agentplane.app.testing.peer_tls import app_peer_tls
from agentplane.app.testing.replication_process import EnvironmentsAccess, GatewayAccess, app_process
from agentplane.controlplane.environments.testing.controller_site import EnvironmentSite
from agentplane.history_service.testing.go_service import GoHistoryService
from agentplane.net.peertls.config import CENTRAL_SAMPLER_URI
from agentplane.postgres.migrationstatus import migrations_pb2, migrations_pb2_grpc

# gazelle:include_dep //agentplane/app/testing:integration_fixtures
pytest_plugins = ("agentplane.app.testing.integration_fixtures",)


class MigrationPeer(migrations_pb2_grpc.MigrationServiceServicer):
    def __init__(self, name: str) -> None:
        self.name = name

    @override
    async def WatchMigrations(self, request, context):
        bearers = [value for key, value in context.invocation_metadata() if key == "authorization"]
        if self.name == "actions":
            assert len(bearers) == 1
            assert bearers[0].startswith("Bearer ")
        else:
            assert not bearers
        job = migrations_pb2.BackgroundMigration(name=self.name, running={})
        yield migrations_pb2.WatchMigrationsResponse(
            schema_version=42, known_schema_version=41, background_migrations=[job]
        )
        job.finished.finished_at.FromSeconds(123)
        job.rows_done = 9
        yield migrations_pb2.WatchMigrationsResponse(
            schema_version=42, known_schema_version=41, background_migrations=[job]
        )


@pytest.fixture
async def app(
    tmp_path: Path,
    db_url: str,
    history_service: GoHistoryService,
    environment: EnvironmentSite,
    gateway_access: GatewayAccess,
) -> AsyncIterator[AppProcess]:
    sampler = grpc.aio.server()
    actions = grpc.aio.server()
    migrations_pb2_grpc.add_MigrationServiceServicer_to_server(MigrationPeer("sampler"), sampler)
    migrations_pb2_grpc.add_MigrationServiceServicer_to_server(MigrationPeer("actions"), actions)
    tls = app_peer_tls(tmp_path / "sampler", CENTRAL_SAMPLER_URI)
    sampler_port = sampler.add_secure_port("127.0.0.1:0", tls.server_credentials)
    actions_port = actions.add_insecure_port("127.0.0.1:0")
    audience = "test-actions"
    await sampler.start()
    await actions.start()
    try:
        async with app_process(
            db_url,
            history_service,
            environments=EnvironmentsAccess(environment.server.kubeconfig, environment.namespace),
            gateway=gateway_access,
            config={
                "sampler_stats": {
                    "target": f"127.0.0.1:{sampler_port}",
                    "tls": MessageToDict(tls.client, preserving_proto_field_name=True),
                }
            },
            oidc_provider_options=OIDCProviderOptions(
                authentik_compatible=True, exchange_token_audience=audience, expected_exchange_client_id=audience
            ),
            config_for_oidc_issuer=lambda issuer: action_federation_config(
                issuer, f"127.0.0.1:{actions_port}", audience
            ),
        ) as process:
            yield process
    finally:
        await actions.stop(grace=0)
        await sampler.stop(grace=0)


async def test_operator_migration_watches(http: httpx.AsyncClient, operator_auth: dict[str, str]) -> None:
    headers = {"Content-Type": "application/connect+proto", "Connect-Protocol-Version": "1"}
    request = frame(migrations_pb2.WatchMigrationsRequest().SerializeToString())
    async with httpx.AsyncClient(base_url=http.base_url, headers=headers) as logged_out:
        for backend in ("history", "dispatcher", "sampler", "actions"):
            path = f"/upstream/{backend}/agentplane.migrations.MigrationService/WatchMigrations"
            for auth, status in (({}, 401), (operator_auth, 403)):
                async with logged_out.stream("POST", path, headers=auth, content=request) as denied:
                    assert denied.status_code == status, backend
            async with http.stream("POST", path, headers=headers, content=request, timeout=15) as response:
                assert response.status_code == 200, backend
                async with aclosing(data_frames(response)) as updates:
                    first = migrations_pb2.WatchMigrationsResponse.FromString(await anext(updates))
                    if backend in ("history", "dispatcher"):
                        assert first.schema_version == first.known_schema_version > 0
                        assert not first.background_migrations
                        continue
                    assert first.schema_version == 42
                    assert first.known_schema_version == 41
                    (job,) = first.background_migrations
                    assert job.name == backend
                    assert job.HasField("running")
                    second = migrations_pb2.WatchMigrationsResponse.FromString(await anext(updates))
                    (done,) = second.background_migrations
                    assert done.name == backend
                    assert done.rows_done == 9
                    assert done.finished.finished_at.seconds == 123


if __name__ == "__main__":
    pytest_bazel.main()
