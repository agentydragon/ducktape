"""Regression coverage for operator datasource substitution in candidate checks."""

from __future__ import annotations

import runpy
from pathlib import Path
from types import SimpleNamespace
from typing import Any

import httpx
import pytest
import yaml
from python.runfiles import Runfiles

VERIFY_DASHBOARD = runpy.run_path(str(Runfiles.CreateOrRaise().root() / "ducktape/grafana/skill/verify_dashboard.py"))


@pytest.mark.parametrize(
    ("source", "resource_name"),
    [
        ({"configMapRef": {"key": "home-network-overview.json"}}, "home-network-overview"),
        ({"json": '{"uid":"home-network-overview"}'}, "home-network-overview"),
        ({"json": '{"uid":"home-network-overview"}'}, "different-resource-name"),
    ],
)
def test_operator_mapping_uses_dashboard_resource_and_datasource_name(
    tmp_path: Path, source: dict[str, Any], resource_name: str
) -> None:
    dashboard_resources = tmp_path / "dashboard.yaml"
    dashboard_resources.write_text(
        yaml.safe_dump_all(
            [
                {
                    "kind": "GrafanaDashboard",
                    "metadata": {"name": resource_name, "namespace": "monitoring"},
                    "spec": {**source, "datasources": [{"inputName": "DS_LOKI", "datasourceName": "Loki"}]},
                }
            ]
        )
    )
    datasource_inputs = VERIFY_DASHBOARD["operator_datasources"](dashboard_resources, "home-network-overview.json")
    assert datasource_inputs == {"DS_LOKI": "Loki"}

    by_name = {"Loki": {"name": "Loki", "type": "loki", "uid": "loki-live-uid"}}
    by_uid = {"loki-live-uid": by_name["Loki"]}
    valid_panel = VERIFY_DASHBOARD["apply_operator_datasources"]({"datasource": "${DS_LOKI}"}, datasource_inputs)
    assert valid_panel["datasource"] == "Loki"
    assert VERIFY_DASHBOARD["datasource_for"](valid_panel, {}, by_name, by_uid) is by_name["Loki"]

    invalid_uid_panel = VERIFY_DASHBOARD["apply_operator_datasources"](
        {"datasource": {"type": "loki", "uid": "${DS_LOKI}"}}, datasource_inputs
    )
    assert invalid_uid_panel["datasource"] == {"type": "loki", "uid": "Loki"}
    with pytest.raises(VERIFY_DASHBOARD["VerificationError"], match="has no live datasource"):
        VERIFY_DASHBOARD["datasource_for"](invalid_uid_panel, {}, by_name, by_uid)

    fixed_uid_panel = {"datasource": {"type": "loki", "uid": "loki-live-uid"}}
    assert VERIFY_DASHBOARD["datasource_for"](fixed_uid_panel, {}, by_name, by_uid) is by_name["Loki"]


def test_operator_mapping_substitutes_arbitrary_input_names_and_preserves_dashboard_variables() -> None:
    dashboard = VERIFY_DASHBOARD["apply_operator_datasources"](
        {"datasource": "${datasource}", "templating": {"query": "${dashboard_var}"}}, {"datasource": "Loki"}
    )
    assert dashboard == {"datasource": "Loki", "templating": {"query": "${dashboard_var}"}}

    with pytest.raises(VERIFY_DASHBOARD["VerificationError"], match="no GrafanaDashboard mapping"):
        VERIFY_DASHBOARD["apply_operator_datasources"]({"datasource": "${DS_UNKNOWN}"}, {"datasource": "Loki"})


def test_query_timeout_identifies_panel_and_target() -> None:
    def timeout(path: str, json: dict[str, Any]) -> None:
        raise httpx.ReadTimeout("read timed out")

    api = SimpleNamespace(client=SimpleNamespace(post=timeout))
    dashboard = {
        "panels": [
            {"id": 8, "title": "Recent", "datasource": {"uid": "pg"}, "targets": [{"refId": "B", "rawSql": "SELECT 1"}]}
        ]
    }
    sources = {"pg": {"type": "grafana-postgresql-datasource", "uid": "pg", "name": "Analytics"}}
    with pytest.raises(VERIFY_DASHBOARD["VerificationError"], match="8:Recent target B timed out querying Analytics"):
        VERIFY_DASHBOARD["query_panels"](api, dashboard, {}, sources, 1, 2, [], [])


def test_query_target_datasource_overrides_panel_datasource() -> None:
    dashboard = VERIFY_DASHBOARD["apply_operator_datasources"](
        {
            "panels": [
                {
                    "id": 1,
                    "title": "Loki target overrides Mimir panel",
                    "type": "timeseries",
                    "datasource": "${DS_MIMIR}",
                    "targets": [{"refId": "A", "expr": "sum(log_entries_total)", "datasource": "${DS_LOKI}"}],
                }
            ]
        },
        {"DS_MIMIR": "Mimir", "DS_LOKI": "Loki"},
    )
    by_name = {
        "Mimir": {"name": "Mimir", "type": "prometheus", "uid": "mimir-live-uid"},
        "Loki": {"name": "Loki", "type": "loki", "uid": "loki-live-uid"},
    }
    by_uid = {item["uid"]: item for item in by_name.values()}
    requests: list[dict[str, Any]] = []

    def post(path: str, json: dict[str, Any]) -> SimpleNamespace:
        assert path == "/api/ds/query"
        requests.append(json)
        return SimpleNamespace(
            status_code=200,
            json=lambda: {
                "results": {"A": {"frames": [{"schema": {"fields": [{"name": "Value"}]}, "data": {"values": [[1.0]]}}]}}
            },
        )

    api = SimpleNamespace(client=SimpleNamespace(post=post))
    VERIFY_DASHBOARD["query_panels"](api, dashboard, by_name, by_uid, 1, 2, [], [])

    assert requests[0]["queries"][0]["datasource"] == {"type": "loki", "uid": "loki-live-uid"}


@pytest.mark.parametrize("plugin", ["grafana-clickhouse-datasource", "grafana-postgresql-datasource"])
def test_sql_query_passes_backend_macros_and_checks_executed_sql(plugin: str) -> None:
    datasource = {"name": "Analytics", "type": plugin, "uid": "analytics"}
    sql = "SELECT count() FROM t WHERE $__timeFilter(observed_at)"
    expected = sql
    if plugin == "grafana-postgresql-datasource":
        sql += " AND title = ${title:sqlstring}"
        expected += " AND title = 'Sam''s run'"
    dashboard = {
        "templating": {"list": [{"name": "title", "type": "custom", "current": {"value": "Sam's run"}}]},
        "panels": [
            {"id": 1, "type": "table", "targets": [{"refId": "A", "rawSql": sql, "datasource": {"uid": "analytics"}}]}
        ],
    }
    requests: list[dict[str, Any]] = []
    executed: str | None = "SELECT count() FROM t WHERE observed_at >= toDateTime(1)"

    def post(path: str, json: dict[str, Any]) -> SimpleNamespace:
        assert path == "/api/ds/query"
        requests.append(json)
        return SimpleNamespace(
            status_code=200,
            json=lambda: {
                "results": {
                    "A": {
                        "frames": [
                            {
                                "schema": {"fields": [{"name": "count"}], "meta": {"executedQueryString": executed}},
                                "data": {"values": [[3]]},
                            }
                        ]
                    }
                }
            },
        )

    api = SimpleNamespace(client=SimpleNamespace(post=post))
    report = VERIFY_DASHBOARD["query_panels"](
        api, dashboard, {"Analytics": datasource}, {"analytics": datasource}, 1, 2, [], []
    )
    assert requests[0]["queries"][0]["rawSql"] == expected
    assert report[0]["has_data"]
    executed = expected
    with pytest.raises(VERIFY_DASHBOARD["VerificationError"], match="unresolved macro or variable in executed SQL"):
        VERIFY_DASHBOARD["query_panels"](
            api, dashboard, {"Analytics": datasource}, {"analytics": datasource}, 1, 2, [], []
        )
    executed = None
    with pytest.raises(VERIFY_DASHBOARD["VerificationError"], match="did not report executed SQL"):
        VERIFY_DASHBOARD["query_panels"](
            api, dashboard, {"Analytics": datasource}, {"analytics": datasource}, 1, 2, [], []
        )


@pytest.mark.parametrize("sql", ["SELECT $account", "SELECT ${account}"])
def test_clickhouse_query_rejects_unexpanded_dashboard_variables(sql: str) -> None:
    datasource = {"name": "ClickHouse", "type": "grafana-clickhouse-datasource", "uid": "clickhouse"}
    dashboard = {
        "panels": [{"id": 1, "type": "table", "targets": [{"rawSql": sql, "datasource": {"uid": "clickhouse"}}]}]
    }
    with pytest.raises(VERIFY_DASHBOARD["VerificationError"], match="unresolved Grafana variable in ClickHouse SQL"):
        VERIFY_DASHBOARD["query_panels"](
            None, dashboard, {"ClickHouse": datasource}, {"clickhouse": datasource}, 1, 2, [], []
        )


@pytest.mark.parametrize(
    "options", [{"multi": True}, {"type": "query"}, {"includeAll": True}, {"current": {"value": ["PR", "devel"]}}]
)
def test_postgres_rejects_unsupported_sqlstring_choices(options: dict[str, Any]) -> None:
    variable = {"name": "scope", "type": "custom", "current": {"value": "PR"}, **options}
    with pytest.raises(VERIFY_DASHBOARD["VerificationError"], match="expected one current custom value"):
        VERIFY_DASHBOARD["expand_postgres_sql"]("SELECT ${scope:sqlstring}", {"templating": {"list": [variable]}})


if __name__ == "__main__":
    import pytest_bazel

    pytest_bazel.main()
