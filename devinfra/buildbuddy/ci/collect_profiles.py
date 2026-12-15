"""Collect and summarize Bazel CI profile/probe data.

This is an investigation helper, not production CI code. It shells out to:

- `gh` for GitHub Actions metadata and logs;
- the repo-local `bbapi` binary for BuildBuddy events and build tool logs;
- `bb download` for probe bundles uploaded to BuildBuddy CAS.
"""

from __future__ import annotations

import argparse
import gzip
import json
import subprocess
import tarfile
from pathlib import Path
from typing import Any, cast

from devinfra.buildbuddy.ci.aggregate_report import write_aggregate
from devinfra.buildbuddy.ci.invocation_ids import invocation_id
from devinfra.buildbuddy.ci.profile_summaries import bes_summary, parse_log, profile_summary


def _run_command(argv: list[str], *, check: bool = True) -> subprocess.CompletedProcess[str]:
    try:
        return subprocess.run(argv, check=check, text=True, capture_output=True)
    except subprocess.CalledProcessError as error:
        raise RuntimeError(
            f"command failed\nargv={argv!r}\nreturncode={error.returncode}\nstdout={error.stdout}\nstderr={error.stderr}"
        ) from error


def fetch_bes_events(invocation_id: str, *, bbapi: Path = Path("bbapi")) -> list[dict[str, Any]]:
    result = _run_command([str(bbapi), "invocation", "events", invocation_id])
    data = json.loads(result.stdout)
    if not isinstance(data, list):
        raise RuntimeError(f"BES raw JSON for {invocation_id} was not a list")
    return cast(list[dict[str, Any]], data)


def gh_run_metadata(repo: str, run_id: str) -> dict[str, Any]:
    fields = "databaseId,attempt,workflowName,event,headBranch,headSha,displayTitle,status,conclusion,createdAt,updatedAt,jobs"
    data = json.loads(_run_command(["gh", "run", "view", run_id, "--repo", repo, "--json", fields]).stdout)
    if not isinstance(data, dict):
        raise RuntimeError(f"GitHub run metadata for {run_id} was not a JSON object")
    return cast(dict[str, Any], data)


def bazel_job_id(run_meta: dict[str, Any]) -> str:
    for job in run_meta.get("jobs", []):
        if job.get("name") == "bazel-ci / Test & Build":
            return str(job["databaseId"])
    raise RuntimeError(f"no bazel-ci / Test & Build job in run {run_meta.get('databaseId')}")


def download_job_log(repo: str, run_id: str, job_id: str, out: Path) -> str:
    log = _run_command(["gh", "run", "view", run_id, "--job", job_id, "--log", "--repo", repo]).stdout
    out.write_text(log)
    return log


def download_profile(bbapi: Path, invocation_id: str, out: Path) -> Path | None:
    out.parent.mkdir(parents=True, exist_ok=True)
    _run_command([str(bbapi), "tool-log", "download", invocation_id, "command.profile.gz", "-o", str(out)], check=False)
    return out if out.exists() else None


def decompress_profile(profile_gz: Path, profile_json: Path) -> None:
    with gzip.open(profile_gz, "rb") as src:
        profile_json.write_bytes(src.read())


def decompressed_profile_path(profile_gz: Path) -> Path:
    if profile_gz.name.endswith(".gz"):
        return profile_gz.with_name(profile_gz.name.removesuffix(".gz") + ".json")
    return profile_gz.with_suffix(profile_gz.suffix + ".json")


def download_probe_bundle(digest: str, out: Path) -> bool:
    out.parent.mkdir(parents=True, exist_ok=True)
    result = _run_command(["bb", "download", digest, f"--output_file={out}"], check=False)
    return out.exists() and result.stderr == ""


def collect_run(repo: str, run_id: str, out_root: Path, bbapi: Path) -> dict[str, Any]:
    run_dir = out_root / run_id
    run_dir.mkdir(parents=True, exist_ok=True)
    meta = gh_run_metadata(repo, run_id)
    job_id = bazel_job_id(meta)
    log_text = download_job_log(repo, run_id, job_id, run_dir / "github-job.log")
    attempt = str(meta["attempt"])
    known_invocations = [
        {"id": str(invocation_id(run_id=run_id, attempt=attempt, role=role)), "role": role}
        for role in ["test", "build"]
    ]
    parsed = parse_log(log_text, known_invocations)

    for invocation in parsed["invocations"]:
        try:
            events = fetch_bes_events(invocation["id"], bbapi=bbapi)
            invocation["bes_summary"] = bes_summary(events)
        except Exception as e:
            invocation["bes_error"] = repr(e)

        profile_gz = run_dir / "profiles" / f"{invocation['role']}-{invocation['id']}.command.profile.gz"
        downloaded = download_profile(bbapi, invocation["id"], profile_gz)
        if downloaded:
            profile_json = decompressed_profile_path(profile_gz)
            decompress_profile(profile_gz, profile_json)
            invocation["profile_gz"] = str(profile_gz)
            invocation["profile_json"] = str(profile_json)
            invocation["profile_summary"] = profile_summary(profile_gz)

    for i, cas in enumerate(parsed["probe_cas"]):
        digest = cas.get("digest")
        if not digest:
            continue
        probe_path = run_dir / "probes" / f"probe-{i}.tgz"
        if download_probe_bundle(digest, probe_path):
            cas["downloaded_to"] = str(probe_path)
            try:
                with tarfile.open(probe_path) as tar:
                    cas["tar_members"] = tar.getnames()
            except tarfile.TarError as e:
                cas["tar_error"] = repr(e)

    summary: dict[str, Any] = {"run": meta, "job_id": job_id, **parsed}
    (run_dir / "summary.json").write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n")
    return summary


def parser() -> argparse.ArgumentParser:
    p = argparse.ArgumentParser()
    p.add_argument("run_ids", nargs="+", help="GitHub Actions CI run IDs")
    p.add_argument("--repo", default="agentydragon/ducktape")
    p.add_argument("--out", type=Path, default=Path("/tmp/ci-build-profile-data/runs"))
    p.add_argument(
        "--bbapi",
        type=Path,
        default=Path("bazel-bin/devinfra/buildbuddy/bbapi/bbapi_/bbapi"),
        help="Path to repo-local bbapi binary with invocation-events and tool-log support",
    )
    p.add_argument(
        "--write-md", action="store_true", help="Also write aggregate.md as a human-readable derived summary"
    )
    return p


def main() -> None:
    args = parser().parse_args()
    summaries = [collect_run(args.repo, run_id, args.out, args.bbapi) for run_id in args.run_ids]
    aggregate_json = args.out / "aggregate.json"
    aggregate_json.write_text(json.dumps(summaries, indent=2, sort_keys=True) + "\n")
    print(aggregate_json)
    if args.write_md:
        aggregate_md = args.out / "aggregate.md"
        write_aggregate(summaries, aggregate_md)
        print(aggregate_md)


if __name__ == "__main__":
    main()
