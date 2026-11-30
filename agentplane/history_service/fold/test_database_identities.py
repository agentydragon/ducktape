"""The History test writers' Identities are created through PolicyService, so the fold works when the Policy
Controller serves Identities from its database."""

from datetime import UTC, datetime
from pathlib import Path
from uuid import uuid4

import pytest_bazel
from google.protobuf.timestamp_pb2 import Timestamp

from agentplane.history_service.testing.history import scripted_history
from agentplane.policy_controller.testing.policy_controller_process import PolicyControllers
from agentplane.proto import event_log_pb2, event_pb2
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer

# The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
# gazelle:include_dep @pypi//protobuf


async def test_scripted_writer_records_with_an_identity_the_database_controller_assigned(
    service_history_db_url: str,
    api_server: KubernetesApiServer,
    database_policy_controllers: PolicyControllers,
    tmp_path: Path,
) -> None:
    at = Timestamp()
    at.FromDatetime(datetime(2026, 9, 2, 12, 0, tzinfo=UTC))
    entry = event_log_pb2.EventEntry(
        cursor=1,
        origin=event_log_pb2.EventOrigin(source_id="test-runner", sequence=1),
        event=event_pb2.Event(at=at, harness_started=event_pb2.HarnessStarted()),
    )
    async with scripted_history(
        service_history_db_url, api=api_server, policy_controllers=database_policy_controllers, directory=tmp_path
    ) as history:
        thread = uuid4()
        await history.open(thread)
        # The push is accepted only if History resolved the writer's Identity through the database controller.
        await history.record(thread, [entry])


if __name__ == "__main__":
    pytest_bazel.main()
