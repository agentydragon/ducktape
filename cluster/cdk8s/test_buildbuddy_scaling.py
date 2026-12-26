"""Exercise the KVM worker's live demand query and shadow recommendation."""

from copy import deepcopy
from typing import Any, cast

import pytest_bazel
from cdk8s import App

from cluster.cdk8s import buildbuddy_kvm_worker
from cluster.cdk8s.testing.manifests import find_resource
from cluster.cdk8s.testing.promtool import PromtoolRules

pytest_plugins = ("cluster.cdk8s.testing.promtool",)

_SHADOW_TARGET = "buildbuddy_kvm:shadow_target_workers"
_PAIR_SHADOW_TARGET = "buildbuddy_kvm:shadow_pair_target_workers"
_DISTINCT_SHADOW_TARGET = "buildbuddy_kvm:shadow_distinct_target_workers"
_HEALTH_CHECKS = ("registered_to_scheduler", "grpc_app_connection", "grpc_cache_connection", "executor_disk_usage")
_NAMESPACE = 'namespace="buildbuddy-executor"'
_POOL = "buildbuddy-kvm-worker"
_WORK_DISK_THRESHOLD = 30 * 1024**3


def _worker_rules(app: App) -> dict[str, Any]:
    rule = find_resource(buildbuddy_kvm_worker.chart(app).to_json(), "PrometheusRule", _POOL)
    return cast(dict[str, Any], rule["spec"])


def test_demand_query(scratch_app: App, promtool: PromtoolRules) -> None:
    scaled_object = find_resource(buildbuddy_kvm_worker.autoscaler_chart(scratch_app).to_json(), "ScaledObject", _POOL)
    query = scaled_object["spec"]["triggers"][0]["metadata"]["query"]
    promtool(
        "ducktape/cluster/cdk8s/testdata/buildbuddy_scaling_rules.yaml",
        {
            "buildbuddy.yaml": {
                "groups": [
                    {"name": "demand", "rules": [{"record": "buildbuddy_kvm:demand", "expr": query}]},
                    *_worker_rules(scratch_app)["groups"],
                ]
            }
        },
    )


def _series(name: str, samples: int | str) -> dict[str, str]:
    # Cases evaluate at 4m. Integer inputs have a fresh sample every minute.
    return {"series": name, "values": f"{samples}+0x4" if isinstance(samples, int) else samples}


def _worker(ordinal: int, **overrides: int | str | None) -> list[dict[str, str]]:
    pod = f'{_NAMESPACE},pod="virt-launcher-{_POOL}-{ordinal}-test"'
    target = f'{pod},service="{_POOL}-metrics"'
    executor = f'{target},endpoint="metrics"'
    guest = f'{target},endpoint="node-metrics"'
    execution = "buildbuddy_remote_execution"
    inputs: dict[str, tuple[str, int | None]] = {
        "pod": (
            f'kube_pod_info{{{pod},created_by_kind="VirtualMachineInstance",created_by_name="{_POOL}-{ordinal}"}}',
            1,
        ),
        "deleting": (f"kube_pod_deletion_timestamp{{{pod}}}", None),
        "executor_up": (f"up{{{executor}}}", 1),
        "guest_up": (f"up{{{guest}}}", 1),
        **{
            check: (f'buildbuddy_health_check_status{{{executor},health_check_name="{check}"}}', 1)
            for check in _HEALTH_CHECKS
        },
        "assigned_cpu": (f"{execution}_assigned_milli_cpu{{{executor}}}", 0),
        "assignable_cpu": (f"{execution}_assignable_milli_cpu{{{executor}}}", 4_000),
        "assigned_ram": (f"{execution}_assigned_ram_bytes{{{executor}}}", 0),
        "assignable_ram": (f"{execution}_assignable_ram_bytes{{{executor}}}", 7 * 1024**3),
        "work_disk": (f'node_filesystem_avail_bytes{{{guest},mountpoint="/buildbuddy"}}', _WORK_DISK_THRESHOLD),
        "root_disk": (f'node_filesystem_avail_bytes{{{guest},mountpoint="/"}}', 60_000_000_000),
        "queue": (f'{execution}_queue_length{{{executor},group_id="test-group"}}', None),
    }
    return [
        _series(name, samples)
        for signal, (name, default) in inputs.items()
        if (samples := overrides.get(signal, default)) is not None
    ]


def _shadow_case(
    name: str,
    *workers: list[dict[str, str]],
    desired: int | str | None,
    expected: int | None,
    expected_pair: int | None = None,
) -> dict[str, Any]:
    series = [sample for worker in workers for sample in worker]
    if desired is not None:
        series.append(
            _series(f'kube_customresource_kubevirt_vmpool_desired_replicas{{{_NAMESPACE},name="{_POOL}"}}', desired)
        )
    pair_expected = expected if expected_pair is None else expected_pair
    expr_tests = [
        {
            "expr": _SHADOW_TARGET,
            "eval_time": "4m",
            "exp_samples": [] if expected is None else [{"labels": _SHADOW_TARGET, "value": expected}],
        },
        {
            "expr": _PAIR_SHADOW_TARGET,
            "eval_time": "4m",
            "exp_samples": [] if pair_expected is None else [{"labels": _PAIR_SHADOW_TARGET, "value": pair_expected}],
        },
    ]
    return {"name": name, "interval": "1m", "input_series": series, "promql_expr_test": expr_tests}


def _observer_series(
    *,
    pending: tuple[int | str, int | str] = (0, 0),
    running: tuple[int | str, int | str] = (0, 0),
    uncertain: tuple[int | str, int | str] = (0, 0),
    oldest: tuple[int | str, int | str] = (0, 0),
    last_success: int | str = 240,
    scan_complete: int | str = 1,
    missing: tuple[str, ...] = (),
    duplicate_pending: bool = False,
    duplicate_last_success: bool = False,
    mixed_pending_suite: str | None = None,
) -> list[dict[str, str]]:
    observer_labels = 'pool="kvm-vm",namespace="buildbuddy-executor",pod="observer-a",instance="10.0.0.1:8080"'
    series: list[dict[str, str]] = [
        _series(f"buildbuddy_observer_last_success_timestamp_seconds{{{observer_labels}}}", last_success),
        _series(f"buildbuddy_observer_scan_complete{{{observer_labels}}}", scan_complete),
        _series(f"buildbuddy_observer_active_invocations{{{observer_labels}}}", 1),
    ]
    if duplicate_last_success:
        series.append(
            _series(
                'buildbuddy_observer_last_success_timestamp_seconds{pool="kvm-vm",namespace="buildbuddy-executor",pod="observer-b",instance="10.0.0.2:8080"}',
                last_success,
            )
        )
    for index, suite in enumerate(("firecracker", "kubevirt")):
        if suite in missing:
            continue
        labels = f'{observer_labels},suite="{suite}"'
        for name, values in (
            ("pending_executions", pending),
            ("running_executions", running),
            ("uncertain_executions", uncertain),
            ("oldest_pending_seconds", oldest),
        ):
            state_labels = labels
            if name == "pending_executions" and mixed_pending_suite == suite:
                state_labels = labels.replace('pod="observer-a"', 'pod="observer-b"').replace(
                    'instance="10.0.0.1:8080"', 'instance="10.0.0.2:8080"'
                )
            series.append(_series(f"buildbuddy_observer_{name}{{{state_labels}}}", values[index]))
        if duplicate_pending and suite == "firecracker":
            series.append(
                _series(f'buildbuddy_observer_pending_executions{{{labels},source="duplicate"}}', pending[index])
            )
    return series


def _distinct_case(
    name: str,
    *workers: list[dict[str, str]],
    desired: int | str | None,
    expected: int | None,
    observer: list[dict[str, str]] | None = None,
) -> dict[str, Any]:
    series = [sample for worker in workers for sample in worker]
    series.extend(_observer_series() if observer is None else observer)
    if desired is not None:
        series.append(
            _series(f'kube_customresource_kubevirt_vmpool_desired_replicas{{{_NAMESPACE},name="{_POOL}"}}', desired)
        )
    return {
        "name": name,
        "interval": "1m",
        "input_series": series,
        "promql_expr_test": [
            {
                "expr": _DISTINCT_SHADOW_TARGET,
                "eval_time": "4m",
                "exp_samples": [] if expected is None else [{"labels": _DISTINCT_SHADOW_TARGET, "value": expected}],
            }
        ],
    }


def test_shadow_target(scratch_app: App, promtool: PromtoolRules) -> None:
    idle = [_worker(i) for i in range(3)]
    tests = [
        _shadow_case("no desired state produces no target", *idle, desired=None, expected=None),
        _shadow_case("desired state 180 seconds old produces no target", *idle, desired="3 3", expected=None),
        _shadow_case("idle target respects the floor", *idle, desired=3, expected=2),
        _shadow_case(
            "ignore a queue sample 180 seconds old", *idle[:2], _worker(2, queue="4 4"), desired=3, expected=2
        ),
        _shadow_case(
            "ignore reservations from a deleting launcher",
            *idle,
            _worker(3, deleting=1, queue=4),
            desired=3,
            expected=2,
        ),
        _shadow_case(
            "count each busy worker once even when a new idle worker has no queue series",
            _worker(0, assigned_cpu=4_000, queue=0),
            _worker(1, assigned_cpu=3_000),
            _worker(2, assigned_cpu=1_000),
            _worker(3),
            desired=4,
            expected=3,
        ),
        _shadow_case(
            "hold when a different worker can fit the full reservation at the thresholds",
            _worker(0, assigned_cpu=4_000, queue=4),
            _worker(1, assigned_ram=2 * 1024**3 + 1),
            _worker(2, assigned_ram=2 * 1024**3),
            desired=3,
            expected=3,
        ),
        _shadow_case(
            "add one when each worker is short of a different resource",
            _worker(0, assigned_cpu=1, queue=4),
            _worker(1, assigned_ram=2 * 1024**3 + 1),
            _worker(2, work_disk=_WORK_DISK_THRESHOLD - 1),
            desired=3,
            expected=4,
            expected_pair=5,
        ),
        _shadow_case(
            "failed connection and disk checks disqualify otherwise fitting workers",
            _worker(0, assigned_cpu=4_000, queue=4),
            _worker(1, grpc_app_connection=0),
            _worker(2, grpc_cache_connection=0),
            _worker(3, executor_disk_usage=0),
            desired=4,
            expected=5,
            expected_pair=6,
        ),
        _shadow_case(
            "an unsatisfied queue at the cap keeps eight workers",
            *[_worker(i, assigned_cpu=4_000, queue=4) for i in range(8)],
            desired=8,
            expected=8,
            expected_pair=8,
        ),
        _shadow_case(
            "hold when a requested worker is missing even with an unsatisfied queue",
            _worker(0, assigned_cpu=4_000, queue=4),
            _worker(1, assigned_cpu=4_000),
            desired=3,
            expected=3,
            expected_pair=3,
        ),
        _shadow_case(
            "pair target stays at desired when a worker can fit queued work",
            _worker(0, assigned_cpu=4_000, queue=1),
            _worker(1),
            _worker(2),
            desired=3,
            expected=3,
            expected_pair=3,
        ),
        _shadow_case(
            "pair target adds two when all workers are saturated and work is queued",
            *[_worker(i, assigned_cpu=4_000, queue=1 if i == 0 else None) for i in range(3)],
            desired=3,
            expected=4,
            expected_pair=5,
        ),
        _shadow_case(
            "pair target is capped at eight",
            *[_worker(i, assigned_cpu=4_000, queue=1 if i == 0 else None) for i in range(7)],
            desired=7,
            expected=8,
            expected_pair=8,
        ),
        _shadow_case(
            "pair target holds desired when worker coverage is incomplete",
            _worker(0, assigned_cpu=4_000, queue=2),
            _worker(1, assigned_cpu=4_000),
            desired=3,
            expected=3,
            expected_pair=3,
        ),
        _shadow_case("pair target respects the minimum when idle", *idle, desired=3, expected=2, expected_pair=2),
    ]
    incomplete_worker: dict[str, dict[str, int | str | None]] = {
        "executor scrape fails": {"executor_up": 0},
        "guest scrape fails": {"guest_up": 0},
        "registration fails": {"registered_to_scheduler": 0},
        "launcher is deleting": {"deleting": 1},
        "launcher identity is missing": {"pod": None},
        "launcher identity is 180 seconds old": {"pod": "1 1"},
        "work disk sample is 180 seconds old": {"work_disk": f"{_WORK_DISK_THRESHOLD} {_WORK_DISK_THRESHOLD}"},
        **{
            f"{signal} is missing": {signal: None}
            for signal in (
                *_HEALTH_CHECKS,
                "assigned_cpu",
                "assignable_cpu",
                "assigned_ram",
                "assignable_ram",
                "work_disk",
            )
        },
    }
    tests.extend(
        _shadow_case(f"hold when {reason}", *idle[:2], _worker(2, **overrides), desired=3, expected=3)
        for reason, overrides in incomplete_worker.items()
    )
    promtool(
        {"rule_files": ["worker.yaml"], "evaluation_interval": "1m", "tests": tests},
        {"worker.yaml": _worker_rules(scratch_app)},
    )


def test_distinct_shadow_target(scratch_app: App, promtool: PromtoolRules) -> None:
    tests = [
        _distinct_case("missing desired state emits no recommendation", desired=None, expected=None),
        _distinct_case(
            "missing observer emits no scale change",
            *[_worker(i) for i in range(3)],
            desired=3,
            expected=3,
            observer=[],
        ),
        _distinct_case(
            "valid idle observation honors the floor", *[_worker(i) for i in range(3)], desired=3, expected=2
        ),
        _distinct_case(
            "distinct demand does not double-count running work against busy workers",
            _worker(0, assigned_cpu=4_000),
            _worker(1, assigned_cpu=4_000),
            _worker(2),
            desired=3,
            expected=2,
            observer=_observer_series(running=(1, 0)),
        ),
        _distinct_case(
            "distinct pending and running executions request their total worker count",
            *[_worker(i, assigned_cpu=4_000) for i in range(3)],
            desired=3,
            expected=5,
            observer=_observer_series(pending=(2, 1), running=(1, 1)),
        ),
        _distinct_case(
            "distinct demand is capped at eight",
            *[_worker(i, assigned_cpu=4_000) for i in range(3)],
            desired=3,
            expected=8,
            observer=_observer_series(pending=(10, 10)),
        ),
        _distinct_case(
            "uncertain executions hold the current desired count",
            *[_worker(i) for i in range(4)],
            desired=4,
            expected=4,
            observer=_observer_series(uncertain=(1, 0)),
        ),
        _distinct_case("incomplete worker telemetry blocks downscale", _worker(0), _worker(1), desired=3, expected=3),
        _distinct_case(
            "incomplete worker telemetry still permits evidence-backed growth",
            _worker(0),
            _worker(1),
            desired=3,
            expected=4,
            observer=_observer_series(pending=(3, 1)),
        ),
        _distinct_case(
            "missing suite coverage holds desired",
            *[_worker(i) for i in range(3)],
            desired=3,
            expected=3,
            observer=_observer_series(missing=("kubevirt",)),
        ),
        _distinct_case(
            "duplicate suite series hold desired",
            *[_worker(i) for i in range(3)],
            desired=3,
            expected=3,
            observer=_observer_series(duplicate_pending=True),
        ),
        _distinct_case(
            "second fresh last-success series holds desired",
            *[_worker(i) for i in range(3)],
            desired=3,
            expected=3,
            observer=_observer_series(duplicate_last_success=True),
        ),
        _distinct_case(
            "suite series from a different observer instance do not count",
            *[_worker(i) for i in range(3)],
            desired=3,
            expected=3,
            observer=_observer_series(pending=(5, 0), mixed_pending_suite="kubevirt"),
        ),
        _distinct_case(
            "failed scan holds desired",
            *[_worker(i) for i in range(3)],
            desired=3,
            expected=3,
            observer=_observer_series(scan_complete=0),
        ),
        _distinct_case(
            "stale last-success timestamp holds desired",
            *[_worker(i) for i in range(3)],
            desired=3,
            expected=3,
            observer=_observer_series(last_success=60),
        ),
        _distinct_case(
            "stale suite metric holds desired",
            *[_worker(i) for i in range(3)],
            desired=3,
            expected=3,
            observer=_observer_series(pending=(0, "0 0")),
        ),
    ]
    worker_rules = _worker_rules(scratch_app)
    promtool(
        {"rule_files": ["worker.yaml"], "evaluation_interval": "1m", "tests": tests}, {"worker.yaml": worker_rules}
    )

    for missing_record in ("buildbuddy_kvm:observer_distinct_demand", "buildbuddy_kvm:observer_uncertain_executions"):
        rules = deepcopy(worker_rules)
        for rule in rules["groups"][0]["rules"]:
            if rule.get("record") == missing_record:
                rule["expr"] = "vector(1) unless vector(1)"
        promtool(
            {
                "rule_files": ["worker.yaml"],
                "evaluation_interval": "1m",
                "tests": [
                    _distinct_case(
                        f"missing intermediate {missing_record} holds desired",
                        *[_worker(i) for i in range(3)],
                        desired=3,
                        expected=3,
                    )
                ],
            },
            {"worker.yaml": rules},
        )


if __name__ == "__main__":
    pytest_bazel.main()
