from unittest.mock import Mock, PropertyMock

import pytest_bazel
from playwright.async_api import Request

from agentplane.app.testing.history_requests import older_page_bound


def test_older_page_filter_ignores_binary_telemetry_posts() -> None:
    telemetry = Mock(spec=Request, method="POST", url="https://app.test/telemetry/v1/traces")
    # Playwright decodes post_data as UTF-8; real OTLP protobuf bytes raised here on RBE.
    type(telemetry).post_data = PropertyMock(
        side_effect=UnicodeDecodeError("utf-8", b"\xff", 0, 1, "invalid start byte")
    )
    assert older_page_bound(telemetry) is None
    page = Mock(
        spec=Request,
        method="POST",
        url="https://app.test/threads/session/sync/entities?offset=0_inf",
        post_data='{"where":"entity_index < $1","params":{"1":"44"}}',
    )
    assert older_page_bound(page) == 44


if __name__ == "__main__":
    pytest_bazel.main()
