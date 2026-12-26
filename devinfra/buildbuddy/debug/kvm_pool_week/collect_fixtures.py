"""Join retained test receipts and fixture spans to uncached pool executions."""

import argparse
import json
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
from pathlib import Path
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode

from collect import SUITES, buildbuddy, fetch_buildbuddy, write_json

SPAN_FILE = "test-spans.jsonl"
RECEIPT_FILE = "recycled-runner.json"


def download(invocation: str, uri: str) -> bytes:
    params = urlencode({"invocation_id": invocation, "bytestream_url": uri})
    try:
        return fetch_buildbuddy(f"/file/download?{params}")
    except HTTPError as error:
        if error.code != 404:
            raise
        return b""


def fixture_artifacts(request: tuple[str, str]) -> tuple[list[dict], int]:
    invocation, label = request
    target = buildbuddy("GetTarget", {"invocationId": invocation, "targetLabel": label})
    artifacts = []
    seen = set()
    download_errors = 0
    for group in target.get("targetGroups", ()):
        for item in group.get("targets", ()):
            for event in item.get("testResultEvents", ()):
                result = event["testResult"]
                execution = result.get("executionInfo", {})
                if (
                    execution.get("strategy") != "remote"
                    or execution.get("cachedRemotely")
                    or result.get("cachedLocally")
                ):
                    continue
                files = {
                    output["name"].rsplit("/", 1)[-1]: output.get("uri")
                    for output in result.get("testActionOutput", ())
                }
                uri = files.get(SPAN_FILE)
                if not uri or uri in seen:
                    continue
                seen.add(uri)
                try:
                    spans = [json.loads(line) for line in download(invocation, uri).splitlines()]
                    receipt = (
                        json.loads(download(invocation, files[RECEIPT_FILE]) or b"{}")
                        if files.get(RECEIPT_FILE)
                        else {}
                    )
                except URLError, TimeoutError:
                    download_errors += 1
                    continue
                timed = [span for span in spans if span.get("start_time") and span.get("end_time")]
                if not timed:
                    continue
                outcomes = [
                    span.get("attributes", {}) for span in timed if span.get("name") == "system_test.k3s.baseline.open"
                ]
                attributes = outcomes[0] if len(outcomes) == 1 else {}
                artifacts.append(
                    {
                        "start": min(span["start_time"] for span in timed),
                        "end": max(span["end_time"] for span in timed),
                        "uri": uri,
                        "outcome": attributes.get("persistence.outcome"),
                        "reason": attributes.get("persistence.reason"),
                        "runner_reused": bool(receipt["previous_action"]) if "previous_action" in receipt else None,
                    }
                )
    return artifacts, download_errors


def join_fixtures(rows: list[dict], by_request: dict[tuple[str, str], tuple[list[dict], int]]) -> dict:
    candidates: dict[str, dict] = {}
    for row in rows:
        execution = row["execution"]
        metadata = execution.get("executedActionMetadata", {})
        start = metadata.get("executionStartTimestamp")
        end = metadata.get("executionCompletedTimestamp")
        if not start or not end:
            continue
        start_time, end_time = datetime.fromisoformat(start), datetime.fromisoformat(end)
        execution_id = execution["executionId"]
        artifacts, _ = by_request[row["invocationMetadata"]["id"], execution["targetLabel"]]
        for artifact in artifacts:
            if (
                start_time
                <= datetime.fromisoformat(artifact["start"])
                <= datetime.fromisoformat(artifact["end"])
                <= end_time
            ):
                candidates.setdefault(execution_id, {})[artifact["uri"]] = artifact
    # A duplicate alias can expose the same artifact. A conflicting trace is
    # ambiguous and stays out of the fixture numerator and denominator.
    return {
        execution_id: next(iter(matches.values())) for execution_id, matches in candidates.items() if len(matches) == 1
    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("capture", type=Path, help="output directory from collect.py")
    args = parser.parse_args()
    rows = json.loads((args.capture / "executions.json").read_text())
    rows = [
        row
        for row in rows
        if row["execution"].get("targetLabel") in SUITES and row.get("invocationMetadata", {}).get("id")
    ]
    requests = sorted({(row["invocationMetadata"]["id"], row["execution"]["targetLabel"]) for row in rows})
    with ThreadPoolExecutor(max_workers=8) as pool:
        by_request = dict(zip(requests, pool.map(fixture_artifacts, requests), strict=True))
    write_json(args.capture / "fixtures.json", join_fixtures(rows, by_request))
    print(
        f"Checked {len(requests)} invocation/target pairs with {sum(errors for _, errors in by_request.values())} artifact download errors"
    )


if __name__ == "__main__":
    main()
