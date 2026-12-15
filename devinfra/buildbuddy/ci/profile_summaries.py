"""Summarize Bazel CI job logs, Bazel profiles and BuildBuddy build events."""

from __future__ import annotations

import gzip
import json
import re
from collections import Counter
from collections.abc import Iterable
from pathlib import Path
from typing import Any, cast

from devinfra.buildbuddy.ci.remote_log_markers import parse_probe_cas, strip_ansi

COMMAND_RE = re.compile(r"CI_BAZEL_COMMAND role=(?P<role>[a-z0-9_-]+)")
ANALYZING_RE = re.compile(
    r"Analyzing:\s*(?P<targets>\d+) targets "
    r"\((?P<packages>\d+) packages loaded, (?P<configured>\d+) targets configured\)?"
)
ELAPSED_RE = re.compile(r"Elapsed time: (?P<elapsed>[0-9.]+)s, Critical Path: (?P<critical>[0-9.]+)s")
PROCESS_RE = re.compile(r"(?P<count>\d+) process(?:es)?: (?P<text>.*)")
PROBE_SUMMARY_RE = re.compile(r"CI_VM_PROBE_SUMMARY (?P<kv>.*)")
PROBE_SERVER_RE = re.compile(r"CI_VM_PROBE_SERVER (?P<kv>.*)")
PROBE_ARCHIVE_RE = re.compile(r"CI_VM_PROBE_ARCHIVE (?P<kv>.*)")


def intish(value: Any) -> int | None:
    if value is None:
        return None
    try:
        return int(value)
    except TypeError, ValueError:
        return None


def as_json_dict(value: Any) -> dict[str, Any]:
    return cast(dict[str, Any], value) if isinstance(value, dict) else {}


def as_json_list(value: Any) -> list[Any]:
    return value if isinstance(value, list) else []


def float_values(values: Iterable[Any]) -> list[float]:
    return [value for value in values if isinstance(value, float)]


def int_values(values: Iterable[Any]) -> list[int]:
    return [value for value in values if isinstance(value, int)]


def parse_kv(text: str) -> dict[str, str]:
    result = {}
    for part in text.split():
        if "=" not in part:
            continue
        key, value = part.split("=", 1)
        result[key] = value
    return result


def parse_log(text: str, known_invocations: list[dict[str, str]]) -> dict[str, Any]:
    invocations: list[dict[str, Any]] = [{**invocation, "analyzing": []} for invocation in known_invocations]
    invocations_by_role = {invocation["role"]: invocation for invocation in invocations}
    current: dict[str, Any] | None = None
    probe_summaries = []
    probe_servers = []
    probe_archives = []
    probe_cas = []

    for raw in text.splitlines():
        line = strip_ansi(raw)
        if match := PROBE_SUMMARY_RE.search(line):
            probe_summaries.append(parse_kv(match.group("kv")))
            continue
        if match := PROBE_SERVER_RE.search(line):
            probe_servers.append(parse_kv(match.group("kv")))
            continue
        if match := PROBE_ARCHIVE_RE.search(line):
            probe_archives.append(parse_kv(match.group("kv")))
            continue
        if (probe := parse_probe_cas(line)) is not None:
            probe_cas.append(probe)
            continue
        if match := COMMAND_RE.search(line):
            current = invocations_by_role.get(match.group("role"))
            continue
        if current is None:
            continue
        if match := ANALYZING_RE.search(line):
            current["analyzing"].append(
                {
                    "targets": int(match.group("targets")),
                    "packages": int(match.group("packages")),
                    "configured": int(match.group("configured")),
                }
            )
            continue
        if match := ELAPSED_RE.search(line):
            current["elapsed_s"] = float(match.group("elapsed"))
            current["critical_path_s"] = float(match.group("critical"))
            continue
        if match := PROCESS_RE.search(line):
            current["process_count"] = int(match.group("count"))
            current["process_stats"] = match.group("text").strip()

    for invocation in invocations:
        analyzing = invocation.get("analyzing", [])
        if analyzing:
            invocation["max_packages_loaded"] = max(row["packages"] for row in analyzing)
            invocation["max_targets_configured"] = max(row["configured"] for row in analyzing)
            invocation["target_count"] = max(row["targets"] for row in analyzing)
    return {
        "invocations": invocations,
        "probe_summaries": probe_summaries,
        "probe_servers": probe_servers,
        "probe_archives": probe_archives,
        "probe_cas": probe_cas,
    }


def intervals_union_seconds(events: list[dict[str, Any]], category: str) -> float:
    intervals = []
    for event in events:
        if event.get("ph") == "X" and event.get("cat") == category and "dur" in event:
            start = float(event["ts"])
            intervals.append((start, start + float(event["dur"])))
    if not intervals:
        return 0.0
    intervals.sort()
    merged = []
    cur_start, cur_end = intervals[0]
    for start, end in intervals[1:]:
        if start <= cur_end:
            cur_end = max(cur_end, end)
        else:
            merged.append((cur_start, cur_end))
            cur_start, cur_end = start, end
    merged.append((cur_start, cur_end))
    return sum(end - start for start, end in merged) / 1_000_000.0


def profile_summary(path: Path) -> dict[str, Any]:
    with gzip.open(path, "rt") as f:
        data = json.load(f)
    events = data.get("traceEvents", data if isinstance(data, list) else [])

    markers = {event["name"]: event["ts"] for event in events if event.get("cat") == "build phase marker"}
    phase = {}
    if "Evaluate target patterns" in markers and "Load, analyze dependencies and build artifacts" in markers:
        phase["eval_to_load_marker_s"] = (
            markers["Load, analyze dependencies and build artifacts"] - markers["Evaluate target patterns"]
        ) / 1_000_000.0
    if "Load, analyze dependencies and build artifacts" in markers and "Complete build" in markers:
        phase["load_analyze_exec_span_s"] = (
            markers["Complete build"] - markers["Load, analyze dependencies and build artifacts"]
        ) / 1_000_000.0

    first_action_ts = min(
        (
            event["ts"]
            for event in events
            if event.get("ph") == "X" and event.get("cat") == "action processing" and "ts" in event
        ),
        default=None,
    )
    if first_action_ts is not None and "Load, analyze dependencies and build artifacts" in markers:
        phase["pre_action_after_load_marker_s"] = (
            first_action_ts - markers["Load, analyze dependencies and build artifacts"]
        ) / 1_000_000.0

    top_actions = []
    for event in events:
        if event.get("ph") != "X" or event.get("cat") != "action processing" or "dur" not in event:
            continue
        args = event.get("args", {})
        top_actions.append(
            {
                "duration_s": event["dur"] / 1_000_000.0,
                "name": event.get("name", ""),
                "target": args.get("target", ""),
                "mnemonic": args.get("mnemonic", ""),
            }
        )
    top_actions.sort(key=lambda row: row["duration_s"], reverse=True)

    critical_components = [
        {"duration_s": event["dur"] / 1_000_000.0, "name": event.get("name", "")}
        for event in events
        if event.get("ph") == "X" and event.get("cat") == "critical path component" and "dur" in event
    ]
    critical_components.sort(key=lambda row: row["duration_s"], reverse=True)

    return {
        "profile": str(path),
        "event_count": len(events),
        "phase": phase,
        "wall_by_category_s": {
            "action_processing": intervals_union_seconds(events, "action processing"),
            "remote_action_cache_check": intervals_union_seconds(events, "remote action cache check"),
            "remote_action_execution": intervals_union_seconds(events, "remote action execution"),
            "remote_execution_process_wall": intervals_union_seconds(events, "Remote execution process wall time"),
        },
        "top_actions": top_actions[:10],
        "critical_path_components": critical_components[:10],
    }


def bes_summary(events: list[dict[str, Any]]) -> dict[str, Any]:
    id_counts = Counter(key for event in events for key in as_json_dict(event.get("id")))

    started: dict[str, Any] = next((as_json_dict(event.get("started")) for event in events if event.get("started")), {})
    metrics: dict[str, Any] = next(
        (as_json_dict(event.get("buildMetrics")) for event in reversed(events) if event.get("buildMetrics")), {}
    )
    action_summary = as_json_dict(metrics.get("actionSummary"))
    ac = as_json_dict(action_summary.get("actionCacheStatistics"))
    timing = as_json_dict(metrics.get("timingMetrics"))
    target = as_json_dict(metrics.get("targetMetrics"))
    package = as_json_dict(metrics.get("packageMetrics"))

    miss_details = {}
    for row_value in as_json_list(ac.get("missDetails")):
        row = as_json_dict(row_value)
        reason = row.get("reason", "UNKNOWN")
        miss_details[reason] = intish(row.get("count")) or 0

    runner_counts = {}
    for row_value in as_json_list(action_summary.get("runnerCount")):
        row = as_json_dict(row_value)
        name = row.get("name", "")
        if name:
            runner_counts[name] = intish(row.get("count")) or 0

    build_graph = as_json_dict(metrics.get("buildGraphMetrics"))
    skyframe = {}
    for field in ["dirtiedValues", "changedValues", "builtValues", "cleanedValues", "evaluatedValues"]:
        rows = {}
        for row_value in as_json_list(build_graph.get(field)):
            row = as_json_dict(row_value)
            name = row.get("skyfunctionName", "")
            if name:
                rows[name] = intish(row.get("count")) or 0
        if rows:
            skyframe[field] = rows

    def ms_to_s(key: str) -> float | None:
        value = intish(timing.get(key))
        if value is None:
            return None
        return value / 1000.0

    return {
        "event_counts": id_counts,
        "started": {
            "uuid": started.get("uuid"),
            "command": started.get("command"),
            "server_pid": intish(started.get("serverPid")),
            "host": started.get("host"),
            "start_time": started.get("startTime"),
            "build_tool_version": started.get("buildToolVersion"),
        },
        "build_metrics": {
            "packages_loaded": intish(package.get("packagesLoaded")) or 0,
            "targets_configured": intish(target.get("targetsConfigured")) or 0,
            "targets_configured_not_including_aspects": intish(target.get("targetsConfiguredNotIncludingAspects")) or 0,
            "analysis_phase_s": ms_to_s("analysisPhaseTimeInMs"),
            "execution_phase_s": ms_to_s("executionPhaseTimeInMs"),
            "wall_time_s": ms_to_s("wallTimeInMs"),
            "actions_execution_start_s": ms_to_s("actionsExecutionStartInMs"),
            "actions_created": intish(action_summary.get("actionsCreated")),
            "actions_executed": intish(action_summary.get("actionsExecuted")),
            "ac_hits": intish(ac.get("hits")),
            "ac_misses": intish(ac.get("misses")),
            "ac_miss_details": miss_details,
            "runner_counts": runner_counts,
            "skyframe": skyframe,
        },
    }
