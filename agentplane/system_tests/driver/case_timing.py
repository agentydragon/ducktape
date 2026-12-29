"""Report the elapsed time of a batched scenario to pytest and JUnit."""

from collections.abc import Generator

import pytest

CASE_SECONDS = pytest.StashKey[float]()


@pytest.hookimpl(wrapper=True)
def pytest_runtest_makereport(
    item: pytest.Item, call: pytest.CallInfo
) -> Generator[None, pytest.TestReport, pytest.TestReport]:
    report = yield
    if call.when == "call" and CASE_SECONDS in item.stash:
        # Pytest waits for already-running tasks sequentially. Report the task's real
        # elapsed duration, rather than just the time spent waiting for its result.
        report.duration = item.stash[CASE_SECONDS]
    return report
