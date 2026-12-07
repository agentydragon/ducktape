"""Exercise the Python owner of the Notification process without a guest VM or API server."""

from pathlib import Path
from uuid import uuid4

import grpc
import pytest_bazel
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.notification_service.api.notifications import notifications_pb2, notifications_pb2_grpc
from agentplane.notification_service.testing.notification_process import PROCESS_NAMESPACE, notification_process
from agentplane.testing.tls import make_ca
from testing.postgres import create_temporary_database

# gazelle:include_dep @pypi//protobuf


async def test_python_process_reads_owned_seed_and_stops(postgres_admin_url: str, tmp_path: Path) -> None:
    ca = make_ca("notification-python-process-test")
    with create_temporary_database(postgres_admin_url, f"notification_python_{uuid4().hex}") as database_url:
        async with (
            notification_process(
                database_url=database_url, namespace=PROCESS_NAMESPACE, ca=ca, directory=tmp_path / "notification"
            ) as notification,
            grpc.aio.secure_channel(notification.address, notification.caller_credentials) as channel,
        ):
            stub = notifications_pb2_grpc.NotificationsStub(channel)
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(30),
                wait=wait_fixed(0.05),
                retry=retry_if_exception_type(grpc.aio.AioRpcError),
                reraise=True,
            ):
                with attempt:
                    assert notification.process.returncode is None, notification.stderr_path
                    listed = await stub.ListSubscriptions(notifications_pb2.ListSubscriptionsRequest(), timeout=1)
            assert len(listed.subscriptions) == 1
            row = listed.subscriptions[0]
            assert row.id == str(notification.subscription_id)
            assert row.idempotency_key == notification.idempotency_key
            assert row.source.actions.request_id == str(notification.request_id)
        assert notification.process.returncode == 0


if __name__ == "__main__":
    pytest_bazel.main()
