"""Render collected CI profile summaries as an aggregate Markdown report."""

from __future__ import annotations

import statistics
from collections import defaultdict
from pathlib import Path
from typing import Any

from devinfra.buildbuddy.ci.profile_summaries import as_json_dict, as_json_list, float_values, int_values


def md_row(cells: list[str]) -> str:
    return "| " + " | ".join(cells) + " |"


def fmt_s(value: Any) -> str:
    if isinstance(value, float):
        return f"{value:.2f}"
    if value is None:
        return ""
    return str(value)


def median(values: list[float]) -> str:
    return f"{statistics.median(values):.2f}" if values else ""


def range_s(values: list[float]) -> str:
    return f"{min(values):.2f}-{max(values):.2f}" if values else ""


def invocation_by_role(summary: dict[str, Any], role: str) -> dict[str, Any]:
    for invocation_value in as_json_list(summary.get("invocations")):
        invocation = as_json_dict(invocation_value)
        if invocation.get("role") == role:
            return invocation
    return {}


def build_metrics(invocation: dict[str, Any]) -> dict[str, Any]:
    return as_json_dict(as_json_dict(invocation.get("bes_summary")).get("build_metrics"))


def write_aggregate(summaries: list[dict[str, Any]], out: Path) -> None:
    lines = ["# Bazel CI Profile Collection", ""]
    lines.append(
        md_row(
            [
                "run",
                "event",
                "head",
                "title",
                "test elapsed",
                "test critical",
                "BES pkg",
                "BES cfg",
                "BES analysis",
                "progress cfg",
                "build elapsed",
                "build BES cfg",
                "probe",
            ]
        )
    )
    lines.append(
        md_row(["---", "---", "---", "---", "---:", "---:", "---:", "---:", "---:", "---:", "---:", "---:", "---"])
    )
    for summary in summaries:
        test = invocation_by_role(summary, "test")
        build = invocation_by_role(summary, "build")
        test_bes = build_metrics(test)
        build_bes = build_metrics(build)
        probes = summary["probe_summaries"]
        probe = " / ".join(
            f"{p.get('phase')} prev={p.get('previous_run_log')} servers={p.get('bazel_servers')}" for p in probes
        )
        lines.append(
            md_row(
                [
                    str(summary["run"]["databaseId"]),
                    summary["run"]["event"],
                    summary["run"]["headSha"][:8],
                    summary["run"]["displayTitle"].replace("|", "\\|"),
                    fmt_s(test.get("elapsed_s")),
                    fmt_s(test.get("critical_path_s")),
                    fmt_s(test_bes.get("packages_loaded")),
                    fmt_s(test_bes.get("targets_configured")),
                    fmt_s(test_bes.get("analysis_phase_s")),
                    fmt_s(test.get("max_targets_configured")),
                    fmt_s(build.get("elapsed_s")),
                    fmt_s(build_bes.get("targets_configured")),
                    probe,
                ]
            )
        )

    test_elapsed = float_values(invocation_by_role(s, "test").get("elapsed_s") for s in summaries)
    test_critical = float_values(invocation_by_role(s, "test").get("critical_path_s") for s in summaries)
    test_cfg = int_values(build_metrics(invocation_by_role(s, "test")).get("targets_configured") for s in summaries)
    test_analysis = float_values(
        build_metrics(invocation_by_role(s, "test")).get("analysis_phase_s") for s in summaries
    )
    test_cfg_floats = [float(v) for v in test_cfg]

    lines.extend(
        [
            "",
            "## Aggregate Timings",
            md_row(["metric", "median", "range"]),
            md_row(["---", "---:", "---:"]),
            md_row(["test elapsed s", median(test_elapsed), range_s(test_elapsed)]),
            md_row(["test critical path s", median(test_critical), range_s(test_critical)]),
            md_row(["test BES analysis phase s", median(test_analysis), range_s(test_analysis)]),
            md_row(["test BES configured targets", median(test_cfg_floats), range_s(test_cfg_floats)]),
        ]
    )

    lines.extend(["", "## BES Build Metrics"])
    lines.append(
        md_row(
            [
                "run",
                "role",
                "pkg",
                "cfg",
                "analysis s",
                "execution s",
                "actions",
                "AC hits",
                "AC misses",
                "runner counts",
            ]
        )
    )
    lines.append(md_row(["---", "---", "---:", "---:", "---:", "---:", "---:", "---:", "---:", "---"]))
    for summary in summaries:
        for role in ["test", "build"]:
            invocation = invocation_by_role(summary, role)
            bes = build_metrics(invocation)
            if not bes:
                continue
            runner_counts = ", ".join(f"{k}={v}" for k, v in bes.get("runner_counts", {}).items())
            lines.append(
                md_row(
                    [
                        str(summary["run"]["databaseId"]),
                        role,
                        fmt_s(bes.get("packages_loaded")),
                        fmt_s(bes.get("targets_configured")),
                        fmt_s(bes.get("analysis_phase_s")),
                        fmt_s(bes.get("execution_phase_s")),
                        fmt_s(bes.get("actions_executed")),
                        fmt_s(bes.get("ac_hits")),
                        fmt_s(bes.get("ac_misses")),
                        runner_counts,
                    ]
                )
            )

    lines.extend(["", "## Test Profile Wall Categories"])
    lines.append(
        md_row(["run", "action processing", "remote cache check", "remote execution", "remote process", "profile json"])
    )
    lines.append(md_row(["---", "---:", "---:", "---:", "---:", "---"]))
    for summary in summaries:
        test = invocation_by_role(summary, "test")
        profile = test.get("profile_summary", {})
        wall = profile.get("wall_by_category_s", {})
        lines.append(
            md_row(
                [
                    str(summary["run"]["databaseId"]),
                    fmt_s(wall.get("action_processing")),
                    fmt_s(wall.get("remote_action_cache_check")),
                    fmt_s(wall.get("remote_action_execution")),
                    fmt_s(wall.get("remote_execution_process_wall")),
                    str(test.get("profile_json", "")),
                ]
            )
        )

    action_stats: defaultdict[tuple[str, str], list[float]] = defaultdict(list)
    for summary in summaries:
        test = invocation_by_role(summary, "test")
        profile = test.get("profile_summary", {})
        for action in profile.get("top_actions", [])[:5]:
            key = (action.get("mnemonic", ""), action.get("target", "") or action.get("name", ""))
            action_stats[key].append(float(action["duration_s"]))

    lines.extend(["", "## Repeated Slow Actions"])
    lines.append(md_row(["mnemonic", "target/name", "runs", "median s", "max s"]))
    lines.append(md_row(["---", "---", "---:", "---:", "---:"]))
    for (mnemonic, target), durations in sorted(
        action_stats.items(), key=lambda item: (len(item[1]), max(item[1])), reverse=True
    ):
        lines.append(
            md_row(
                [mnemonic, target.replace("|", "\\|"), str(len(durations)), median(durations), f"{max(durations):.2f}"]
            )
        )

    lines.append("")
    lines.append("## Slowest Actions")
    for summary in summaries:
        lines.append("")
        lines.append(f"### Run {summary['run']['databaseId']} - {summary['run']['displayTitle']}")
        for invocation in summary["invocations"]:
            profile = invocation.get("profile_summary")
            if not profile:
                continue
            lines.append(f"- `{invocation['role']}` `{invocation['id']}` elapsed={invocation.get('elapsed_s')}s")
            for action in profile["top_actions"][:5]:
                target = f" `{action['target']}`" if action["target"] else ""
                lines.append(f"  - {action['duration_s']:.2f}s `{action['mnemonic']}`{target}: {action['name']}")
    out.write_text("\n".join(lines) + "\n")
