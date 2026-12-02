"""Reject filters that match no tests in a sharded Bazel test target."""

import os
from collections.abc import Generator

import pytest


@pytest.hookimpl(wrapper=True)
def pytest_sessionfinish(session: pytest.Session) -> Generator[None, None, None]:
    # pytest-bazel passes a shard with no assigned cases after another shard received
    # the filtered cases. If the target matched nothing, it leaves NO_TESTS_COLLECTED
    # here, then turns that into success for a Bazel --test_filter.
    yield
    if session.exitstatus != pytest.ExitCode.NO_TESTS_COLLECTED:
        return
    test_filter = os.environ.get("TESTBRIDGE_TEST_ONLY") or session.config.getoption("keyword")
    if test_filter:
        print(f"Test filter {test_filter!r} matched no test")
        session.exitstatus = pytest.ExitCode.USAGE_ERROR
