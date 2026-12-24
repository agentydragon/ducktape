from unittest.mock import Mock, PropertyMock

import pytest_bazel
from playwright.async_api import Request

from agentplane.app.testing.history_requests import older_page_bound, window_read
from agentplane.history_service.api.history import history_service_pb2

# gazelle:include_dep @pypi//protobuf

HISTORY = "https://app.test/upstream/history/agentplane.history_service.HistoryService/"


def test_older_page_filter_ignores_binary_telemetry_posts() -> None:
    telemetry = Mock(spec=Request, method="POST", url="https://app.test/telemetry/v1/traces")
    # Playwright decodes post_data as UTF-8; real OTLP protobuf bytes raised here on RBE.
    type(telemetry).post_data = PropertyMock(
        side_effect=UnicodeDecodeError("utf-8", b"\xff", 0, 1, "invalid start byte")
    )
    assert older_page_bound(telemetry) is None


def test_older_page_bound_is_a_read_before_a_cursor() -> None:
    def read(page: history_service_pb2.ReadSessionEventsRequest) -> Mock:
        return Mock(
            spec=Request, method="POST", url=HISTORY + "ReadSessionEvents", post_data_buffer=page.SerializeToString()
        )

    assert older_page_bound(read(history_service_pb2.ReadSessionEventsRequest(before_cursor=44, limit=300))) == 44
    assert older_page_bound(read(history_service_pb2.ReadSessionEventsRequest(after_cursor=44, limit=300))) is None


def test_a_follow_request_is_read_from_its_envelope() -> None:
    message = history_service_pb2.FollowSessionRequest(session_id="test-session", after_cursor=7, follow=True)
    encoded = message.SerializeToString()
    request = Mock(
        spec=Request,
        method="POST",
        url=HISTORY + "FollowSession",
        post_data_buffer=b"\x00" + len(encoded).to_bytes(4) + encoded,
    )
    assert window_read(request) == message


if __name__ == "__main__":
    pytest_bazel.main()
