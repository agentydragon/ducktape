"""Collect historical execution, runner, and capacity observations for kvm-vm."""

import argparse
import json
import os
import subprocess
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
from pathlib import Path
from time import sleep
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode
from urllib.request import Request, urlopen

POOL = "kvm-vm"
SUITES = {
    "//agentplane/system_tests/suites:test_firecracker": "firecracker",
    "//agentplane/system_tests/suites:test_vm": "vm",
}
NAMESPACE = "buildbuddy-executor"
WORKER = "buildbuddy-kvm-worker"
WORKER_METRICS = f'namespace="{NAMESPACE}",service="{WORKER}-metrics",endpoint="metrics"'
DESIRED = f'kube_customresource_kubevirt_vmpool_desired_replicas{{namespace="{NAMESPACE}",name="{WORKER}"}}'
REGISTERED = f'buildbuddy_health_check_status{{{WORKER_METRICS},health_check_name="registered_to_scheduler"}}'
EXISTS = (
    f'kube_pod_info{{namespace="{NAMESPACE}",created_by_kind="VirtualMachineInstance",'
    f'created_by_name=~"{WORKER}-[0-9]+"}}'
)
BUSY = f"buildbuddy_remote_execution_assigned_milli_cpu{{{WORKER_METRICS}}}"
QUEUE = f"buildbuddy_remote_execution_queue_length{{{WORKER_METRICS}}}"
MIMIR_PROXY = "/api/v1/namespaces/monitoring/services/http:mimir-gateway:80/proxy/prometheus/api/v1/query_range?"


def fetch_buildbuddy(path: str, body: dict | None = None) -> bytes:
    base = os.environ.get("BUILDBUDDY_URL", "https://app.buildbuddy.io")
    request = Request(
        f"{base}{path}",
        data=json.dumps(body).encode() if body is not None else None,
        headers={"Content-Type": "application/json", "x-buildbuddy-api-key": os.environ["BUILDBUDDY_API_KEY"]},
    )
    for attempt in range(3):
        try:
            with urlopen(request, timeout=20) as response:
                return response.read()
        except URLError as error:
            if isinstance(error, HTTPError) and error.code not in (408, 425, 429) and error.code < 500:
                raise
            if attempt == 2:
                raise
        sleep(2**attempt)
    raise AssertionError("unreachable")


def buildbuddy(method: str, body: dict) -> dict:
    return json.loads(fetch_buildbuddy(f"/rpc/BuildBuddyService/{method}", body))


def search_executions(start: str, end: str) -> list[dict]:
    query = {
        "updatedAfter": start,
        "updatedBefore": end,
        # stat_filter.proto ExecutionDimension.EXECUTION_POOL
        "dimensionFilter": [{"dimension": {"execution": 4}, "value": POOL}],
    }
    rows = []
    token = ""
    seen_tokens = set()
    while token not in seen_tokens:
        seen_tokens.add(token)
        response = buildbuddy("SearchExecution", {"query": query, "count": 500, "pageToken": token})
        rows.extend(response.get("execution", ()))
        token = response.get("nextPageToken")
        if not token:
            return rows
    raise RuntimeError("SearchExecution returned a repeated page token")


def fetch_runner(row: dict) -> tuple[str, dict | None]:
    execution = row["execution"]
    execution_id = execution["executionId"]
    response = buildbuddy(
        "GetExecution",
        {
            "executionLookup": {"invocationId": row["invocationMetadata"]["id"], "executionId": execution_id},
            "inlineExecuteResponse": True,
        },
    )
    for match in response.get("execution", ()):
        if match["executionId"] != execution_id:
            continue
        metadata = match.get("executeResponse", {}).get("result", {}).get("executionMetadata", {})
        for item in metadata.get("auxiliaryMetadata", ()):
            if item.get("isolationType") == "docker":
                return execution_id, item.get("runnerMetadata")
    return execution_id, None


def fresh(metric: str) -> str:
    return f"({metric} and (time() - timestamp({metric}) < 180))"


def capacity_queries() -> dict[str, str]:
    live = f"(max by(namespace, pod) ({fresh(EXISTS)}))"
    registered = f"({fresh(REGISTERED)} == 1) and on(namespace, pod) {live}"
    # Match cluster/cdk8s/buildbuddy_kvm_worker.py's worker scope, fresh positive
    # registration, and assigned CPU convention for occupied slots.
    up = f"up{{{WORKER_METRICS}}}"
    healthy = f"({registered}) and on(namespace, pod) ({fresh(up)} == 1)"
    covered = f"{fresh(BUSY)} and on(namespace, pod) ({healthy})"
    return {
        "desired": f"max({fresh(DESIRED)})",
        "registered": f"count({healthy})",
        "busy_coverage": f"count({covered})",
        "busy": f"sum(({covered}) > bool 0)",
        "reservations": f"sum({fresh(QUEUE)} and on(namespace, pod) ({healthy}))",
    }


def fetch_metric(query: str, start: str, end: str, step: int) -> list:
    path = MIMIR_PROXY + urlencode({"query": query, "start": start, "end": end, "step": step})
    response = json.loads(subprocess.check_output(["kubectl", "get", "--raw", path], timeout=120))
    if response["status"] != "success" or len(response["data"]["result"]) != 1 or response.get("warnings"):
        raise RuntimeError(f"expected one complete Mimir range for {query}")
    return response["data"]["result"][0]["values"]


def write_json(path: Path, data: object) -> None:
    with path.open("w") as file:
        json.dump(data, file)
        file.write("\n")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--start", required=True, help="RFC 3339, including timezone")
    parser.add_argument("--end", required=True, help="RFC 3339, including timezone")
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--step", type=int, default=60, help="Mimir range step in seconds")
    args = parser.parse_args()
    start, end = (datetime.fromisoformat(value) for value in (args.start, args.end))
    if start.tzinfo is None or end.tzinfo is None or end <= start or args.step <= 0:
        parser.error("require an increasing time range with timezones and a positive step")
    args.output.mkdir(parents=True, exist_ok=False)

    with ThreadPoolExecutor(max_workers=8) as pool:
        metrics = {
            key: pool.submit(fetch_metric, query, args.start, args.end, args.step)
            for key, query in capacity_queries().items()
        }
        rows = search_executions(args.start, args.end)
        write_json(args.output / "executions.json", rows)
        by_id = {
            row["execution"]["executionId"]: row
            for row in rows
            if row["execution"].get("actionMnemonic") == "TestRunner"
            and row["execution"].get("targetLabel") in SUITES
            and row["execution"].get("stage") == "COMPLETED"
            and row.get("invocationMetadata", {}).get("id")
            and row["execution"].get("executedActionMetadata", {}).get("workerCompletedTimestamp")
        }
        write_json(args.output / "runners.json", dict(pool.map(fetch_runner, by_id.values())))
        write_json(args.output / "capacity.json", {key: job.result() for key, job in metrics.items()})
    write_json(args.output / "window.json", {"start": args.start, "end": args.end, "step": args.step})


if __name__ == "__main__":
    main()
