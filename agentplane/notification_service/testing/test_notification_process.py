"""Exercise the Python owner of the Notification process without a guest VM or API server."""

from pathlib import Path

import grpc
import pytest_bazel
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.notification_service.api.notifications import notifications_pb2, notifications_pb2_grpc
from agentplane.notification_service.testing.notification_process import PROCESS_NAMESPACE, notification_process
from agentplane.testing.tls import make_ca

# gazelle:include_dep @pypi//protobuf


async def test_python_process_rejects_legacy_list_and_stops(empty_postgres_url: str, tmp_path: Path) -> None:
    ca = make_ca("notification-python-process-test")
    async with (
        notification_process(
            database_url=empty_postgres_url, namespace=PROCESS_NAMESPACE, ca=ca, directory=tmp_path / "notification"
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
                try:
                    await stub.ListSubscriptions(notifications_pb2.ListSubscriptionsRequest(), timeout=1)
                except grpc.aio.AioRpcError as exc:
                    if exc.code() != grpc.StatusCode.FAILED_PRECONDITION:
                        raise
                    detail = exc.details()
                else:
                    raise AssertionError("legacy API exposed the seeded subscription")
        assert detail
        assert "Session Dispatcher" in detail
    assert notification.process.returncode == 0


if __name__ == "__main__":
    pytest_bazel.main()
