"""Recorded dashboard responses and variable setup."""

import asyncio
from typing import Any
from unittest.mock import AsyncMock, MagicMock

import pytest
import pytest_bazel

from grafana.visual_tests.recorded import (
    prepare_recorded_dashboard_fixture,
    recorded_result,
    replay_query,
    validate_fixture,
)


def test_recorded_results_and_repeated_panels() -> None:
    result = {"frames": [{"schema": {"fields": [{"name": "Value", "type": "number"}]}, "data": {"values": [[12, 20]]}}]}
    fixture: dict[str, Any] = {"panels": {"32": {"A": result}}}
    target = {"refId": "A", "expr": 'metric{node=~"$node"}'}
    dashboard = {
        "panels": [
            {"id": 30, "targets": [dict(target, hide=True)]},
            {"id": 31, "panels": [{"id": 32, "targets": [target]}]},
        ]
    }
    validate_fixture(dashboard, fixture)
    # A stale response for a hidden target must not participate in replay.
    fixture["panels"]["30"] = {"A": {"frames": []}}
    assert recorded_result({"refId": "A", "requestId": "32A"}, fixture, dashboard) == result
    assert (
        recorded_result({"refId": "A", "requestId": "900A", "expr": 'metric{node=~"node-a"}'}, fixture, dashboard)
        == result
    )
    with pytest.raises(KeyError, match="no unambiguous recorded result"):
        recorded_result({"refId": "A", "requestId": "900A", "expr": "other_metric"}, fixture, dashboard)


def test_repeated_panel_uses_recorded_variant() -> None:
    first = {"frames": [{"data": {"values": [[1]]}}]}
    second = {"frames": [{"data": {"values": [[2]]}}]}
    fixture = {"panels": {"3": {"A": {"variant_variable": "host", "variants": {"a": first, "b": second}}}}}
    dashboard = {"panels": [{"id": 3, "targets": [{"refId": "A", "expr": 'metric{host="$host"}'}]}]}
    assert (
        recorded_result({"refId": "A", "requestId": "900A", "expr": 'metric{host="b"}'}, fixture, dashboard) == second
    )
    with pytest.raises(KeyError, match="no recorded repeated-panel variant"):
        recorded_result({"refId": "A", "requestId": "3A", "expr": 'metric{host="c"}'}, fixture, dashboard)


@pytest.mark.parametrize("reverse", [False, True])
def test_repeated_query_distinguishes_summary_gauge_and_history(reverse: bool) -> None:
    # IO pressure uses the same expression for the fleet table and two panels per node.
    target = {"refId": "A", "expr": 'busy{node=~"$node"}'}
    panels = [
        {"id": 8, "targets": [dict(target, instant=True, range=False, format="table")]},
        {"id": 10, "targets": [dict(target, instant=True, range=False)]},
        {"id": 11, "targets": [target]},
    ]
    dashboard = {"panels": panels[::-1] if reverse else panels}
    summary = {"frames": ["all nodes"]}
    gauge = {"frames": ["node-b now"]}
    history = {"frames": ["node-b over time"]}
    fixture = {
        "panels": {
            "8": {"A": summary},
            "10": {"A": {"variant_variable": "node", "variants": {"node-b": gauge}}},
            "11": {"A": {"variant_variable": "node", "variants": {"node-b": history}}},
        }
    }
    query = {"refId": "A", "requestId": "900A", "expr": 'busy{node=~"node-b"}', "format": "time_series"}
    assert recorded_result(dict(query, instant=True, range=False), fixture, dashboard) == gauge
    assert recorded_result(dict(query, instant=False, range=True), fixture, dashboard) == history
    assert recorded_result(dict(query, requestId="8A"), fixture, dashboard) == summary


def test_repeated_query_rejects_ambiguous_recordings() -> None:
    target = {"refId": "A", "expr": 'busy{node=~"$node"}'}
    dashboard = {"panels": [{"id": i, "targets": [target]} for i in (1, 2)]}
    fixture = {"panels": {"1": {"A": {"frames": [1]}}, "2": {"A": {"frames": [2]}}}}
    query = {"refId": "A", "requestId": "900A", "expr": 'busy{node=~"b"}'}
    with pytest.raises(KeyError, match="no unambiguous recorded result"):
        recorded_result(query, fixture, dashboard)
    fixture["panels"]["2"] = fixture["panels"]["1"]
    assert recorded_result(query, fixture, dashboard) == {"frames": [1]}


@pytest.mark.asyncio
async def test_missing_result_fails_instead_of_generating_data() -> None:
    route = MagicMock()
    route.request.post_data_json = {"queries": [{"refId": "A", "requestId": "10A"}]}
    route.fulfill = AsyncMock()
    seen = asyncio.Event()
    missing: list[str] = []
    await replay_query(route, seen, {"panels": {}}, {"panels": []}, missing)
    assert route.fulfill.await_args.kwargs["status"] == 400
    assert missing
    assert seen.is_set()


def test_query_variables_require_fixture_choices() -> None:
    dashboard = {"templating": {"list": [{"name": "rack", "type": "query"}]}}
    with pytest.raises(ValueError, match="missing recorded choices"):
        prepare_recorded_dashboard_fixture(dashboard, {})
    prepare_recorded_dashboard_fixture(dashboard, {"rack": ["east", "west"]})
    assert dashboard["templating"]["list"][0]["query"] == "east,west"


def test_fixture_covers_lazy_and_repeated_queries() -> None:
    dashboard = {
        "templating": {"list": [{"name": "host", "type": "query"}]},
        "panels": [{"id": 7, "targets": [{"refId": "A"}, {"refId": "B"}]}],
    }
    fixture: dict[str, Any] = {"variables": {"host": ["a", "b"]}, "panels": {"7": {"A": {"frames": []}}}}
    with pytest.raises(ValueError, match="panel 7, query B"):
        validate_fixture(dashboard, fixture)
    fixture["panels"]["7"]["B"] = {"variant_variable": "host", "variants": {"a": {"frames": []}}}
    with pytest.raises(ValueError, match="missing recorded variants"):
        validate_fixture(dashboard, fixture)
    fixture["panels"]["7"]["B"]["variants"]["b"] = {"frames": []}
    validate_fixture(dashboard, fixture)


if __name__ == "__main__":
    pytest_bazel.main()
