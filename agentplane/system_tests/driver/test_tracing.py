"""The terminal timing report groups completed system-test spans."""

import json
from pathlib import Path

import pytest_bazel

from agentplane.system_tests.driver import tracing


def test_timing_summary_groups_attributes_and_orders_by_total_duration(tmp_path: Path) -> None:
    path = tmp_path / "spans.jsonl"
    spans = [
        {
            "name": "system_test.scenario",
            "start_time": "2027-01-02T00:00:00+00:00",
            "end_time": "2027-01-02T00:00:02+00:00",
            "attributes": {"pytest.nodeid": "test_slow"},
        },
        {
            "name": "system_test.scenario",
            "start_time": "2027-01-02T00:00:00+00:00",
            "end_time": "2027-01-02T00:00:01+00:00",
            "attributes": {"pytest.nodeid": "test_slow"},
        },
        {
            "name": "system_test.setup",
            "start_time": "2027-01-02T00:00:00+00:00",
            "end_time": "2027-01-02T00:00:04+00:00",
            "attributes": {},
        },
        {
            "name": "library.span",
            "start_time": "2027-01-02T00:00:00+00:00",
            "end_time": "2027-01-02T00:00:10+00:00",
            "attributes": {},
        },
    ]
    path.write_text("\n".join(json.dumps(span) for span in spans))

    summary = tracing.timing_summary(path)
    assert summary.splitlines() == [
        "    4.00s total / 4.00s max / 1 spans  system_test.setup",
        "    3.00s total / 2.00s max / 2 spans  system_test.scenario [test_slow]",
    ]


def test_timing_summary_without_spans(tmp_path: Path) -> None:
    assert tracing.timing_summary(tmp_path / "missing.jsonl") == "No completed system-test spans."


if __name__ == "__main__":
    pytest_bazel.main()
