"""Replay dashboard-owned Grafana datasource responses."""

from __future__ import annotations

import asyncio
import re
from collections.abc import Iterator
from typing import Any

from playwright.async_api import Route

_VARIABLE = re.compile(r"\$(?:\{[^}]+\}|[a-zA-Z_][a-zA-Z0-9_]*)")


def _expression_pattern(expression: str, *, capture_variable: str | None = None) -> re.Pattern[str]:
    parts = []
    previous = 0
    captured = False
    for match in _VARIABLE.finditer(expression):
        parts.append(re.escape(expression[previous : match.start()]))
        if capture_variable and match.group() in {"$" + capture_variable, "${" + capture_variable + "}"}:
            parts.append("(?P=selected)" if captured else "(?P<selected>.*?)")
            captured = True
        else:
            parts.append(".*?")
        previous = match.end()
    parts.append(re.escape(expression[previous:]))
    return re.compile("".join(parts), re.DOTALL)


def _visible_targets(panels: list[dict[str, Any]]) -> Iterator[tuple[str, dict[str, Any]]]:
    for panel in panels:
        for target in panel.get("targets", []):
            if not target.get("hide"):
                yield str(panel.get("id")), target
        yield from _visible_targets(panel.get("panels", []))


def validate_fixture(dashboard: dict[str, Any], fixture: dict[str, Any]) -> None:
    """Require an explicit response for every visible target, including lazy panels."""
    panels = fixture["panels"]
    variables = fixture.get("variables", {})
    for variable in dashboard.get("templating", {}).get("list", []):
        if variable.get("type") == "query" and variable["name"] not in variables:
            raise ValueError(f"missing recorded choices for dashboard variable {variable['name']}")
    for panel_id, target in _visible_targets(dashboard.get("panels", [])):
        ref = target.get("refId")
        if panel_id not in panels or ref not in panels[panel_id]:
            raise ValueError(f"missing recorded result for panel {panel_id}, query {ref}")
        result = panels[panel_id][ref]
        if "variants" in result:
            variable = result["variant_variable"]
            if variable not in variables or set(variables[variable]) - result["variants"].keys():
                raise ValueError(f"missing recorded variants for panel {panel_id}, query {ref}")
            results = result["variants"].values()
        else:
            results = [result]
        if any(not isinstance(item.get("frames"), list) for item in results):
            raise ValueError(f"missing recorded frames for panel {panel_id}, query {ref}")


def prepare_recorded_dashboard_fixture(dashboard: dict[str, Any], variables: dict[str, list[str]]) -> None:
    """Prepare an isolated dashboard copy for intercepted recorded responses.

    ClickHouse is an external plugin, not present in the pinned Grafana image. This
    conversion affects the isolated candidate only and never changes source JSON.
    """

    def walk(value: object) -> None:
        if isinstance(value, list):
            for item in value:
                walk(item)
        elif isinstance(value, dict):
            source = value.get("datasource")
            if isinstance(source, dict) and source.get("type") in {"loki", "grafana-clickhouse-datasource"}:
                value["datasource"] = {"type": "prometheus", "uid": "mimir"}
            if "rawSql" in value:
                value["expr"] = "vector(1)"
            for item in value.values():
                walk(item)

    walk(dashboard)
    for variable in dashboard.get("templating", {}).get("list", []):
        if variable.get("type") != "query":
            continue
        name = variable["name"]
        if name not in variables:
            raise ValueError(f"missing recorded choices for dashboard variable {name}")
        values = variables[name]
        variable.update(type="custom", query=",".join(values), options=[], current={})


def _query_shape(target: dict[str, Any]) -> tuple[str, bool, bool]:
    instant = target.get("instant", False)
    return target.get("format", "time_series"), instant, target.get("range", not instant)


def recorded_result(query: dict[str, Any], fixture: dict[str, Any], dashboard: dict[str, Any]) -> dict[str, Any]:
    ref = query["refId"]
    panel_id = query.get("requestId", "").removesuffix(ref)
    panels: dict[str, dict[str, dict[str, Any]]] = fixture["panels"]

    def select(result: dict[str, Any], original: str) -> dict[str, Any]:
        variants = result.get("variants")
        if variants is None:
            return result
        variable = result["variant_variable"]
        match = _expression_pattern(original, capture_variable=variable).fullmatch(query.get("expr", ""))
        if match and match.groupdict().get("selected") in variants:
            selected: dict[str, Any] = variants[match.group("selected")]
            return selected
        raise KeyError(f"no recorded repeated-panel variant for panel {panel_id}, query {ref}")

    # Grafana assigns fresh IDs to repeated rows. An expression alone can
    # identify a fleet table, a per-node gauge and a history chart equally well.
    matches = []
    for key, target in _visible_targets(dashboard.get("panels", [])):
        if target.get("refId") != ref or ref not in panels.get(key, {}):
            continue
        original = target.get("expr", "")
        if key == panel_id:
            return select(panels[key][ref], original)
        if panel_id in panels or not original or _query_shape(target) != _query_shape(query):
            continue
        if _expression_pattern(original).fullmatch(query.get("expr", "")):
            matches.append((panels[key][ref], original))
    # Two Piraeus charts share the same recorded capacity series.
    if matches and all(match == matches[0] for match in matches[1:]):
        return select(*matches[0])
    raise KeyError(f"no unambiguous recorded result for panel {panel_id}, query {ref}")


async def replay_query(
    route: Route, seen: asyncio.Event, fixture: dict[str, Any], dashboard: dict[str, Any], missing: list[str]
) -> None:
    payload = route.request.post_data_json
    assert payload is not None
    results = {}
    for query in payload["queries"]:
        try:
            results[query["refId"]] = recorded_result(query, fixture, dashboard)
        except KeyError as error:
            missing.append(str(error))
            await route.fulfill(status=400, json={"message": str(error)})
            seen.set()
            return
    await route.fulfill(json={"results": results})
    seen.set()
