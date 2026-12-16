"""Restore drill: export every archive in the repository and compare each file with its manifest
entry and with a fresh read of the same S3 object. Hand-run in the archiver's pod (see README);
exits nonzero on any mismatch.

Usage: `python3 demo_restore_drill.py <borg binary> <repository>`, with the archiver's environment.
"""

from __future__ import annotations

import hashlib
import json
import os
import subprocess
import sys
import tarfile
from concurrent.futures import ThreadPoolExecutor
from typing import Any

import boto3
from botocore.config import Config

MANIFEST_PATH = "llm-archive-manifest.jsonl"
CONCURRENCY = 16


def exported(borg: str, archive: str) -> tuple[dict[str, tuple[int, str]], list[dict[str, Any]]]:
    """Size and MD5 of each file the archive restores, and its parsed manifest."""
    files: dict[str, tuple[int, str]] = {}
    manifest: list[dict[str, Any]] = []
    with subprocess.Popen([borg, "export-tar", archive, "-"], stdout=subprocess.PIPE) as process:
        assert process.stdout is not None
        with tarfile.open(fileobj=process.stdout, mode="r|") as tar:
            for member in tar:
                reader = tar.extractfile(member)
                if reader is None:
                    continue
                data = reader.read()
                if member.name == MANIFEST_PATH:
                    manifest = [json.loads(line) for line in data.splitlines()]
                else:
                    files[member.name] = (len(data), hashlib.md5(data).hexdigest())
    if process.returncode != 0:
        raise RuntimeError(f"borg export-tar {archive=} exited {process.returncode}")
    return files, manifest


def main() -> None:
    borg, repository = sys.argv[1], sys.argv[2]
    client = boto3.client(
        "s3", endpoint_url=os.environ["LLM_ARCHIVE_S3_ENDPOINT_URL"], config=Config(max_pool_connections=CONCURRENCY)
    )
    bucket = os.environ["LLM_ARCHIVE_BUCKET"]

    def s3_digest(key: str) -> tuple[int, str]:
        data = client.get_object(Bucket=bucket, Key=key)["Body"].read()
        return len(data), hashlib.md5(data).hexdigest()

    names = [
        a["name"]
        for a in json.loads(
            subprocess.run([borg, "list", "--json", repository], check=True, capture_output=True).stdout
        )["archives"]
    ]
    failures = 0
    for name in names:
        files, manifest = exported(borg, f"{repository}::{name}")
        listed = {str(e["key"]): (int(e["size"]), str(e["etag"]).strip('"')) for e in manifest}
        problems = []
        if files.keys() != listed.keys():
            problems.append(
                f"key sets differ: {len(files.keys() - listed.keys())} extra, {len(listed.keys() - files.keys())} missing"
            )
        etag_checked = 0
        for key in files.keys() & listed.keys():
            size, md5 = files[key]
            listed_size, etag = listed[key]
            if size != listed_size:
                problems.append(f"{key}: size {size} != manifest {listed_size}")
            if "-" not in etag:
                etag_checked += 1
                if md5 != etag:
                    problems.append(f"{key}: md5 {md5} != manifest ETag {etag}")
        keys = sorted(files)
        with ThreadPoolExecutor(CONCURRENCY) as pool:
            for key, s3 in zip(keys, pool.map(s3_digest, keys), strict=True):
                if s3 != files[key]:
                    problems.append(f"{key}: archive {files[key]} != S3 {s3}")
        total = sum(size for size, _ in files.values())
        status = "OK" if not problems else f"FAIL ({len(problems)})"
        print(
            f"{name}: {len(files)} files, {total} bytes, {etag_checked} ETag-checked, S3 re-read: {status}", flush=True
        )
        for problem in problems[:5]:
            print(f"  {problem}", flush=True)
        failures += bool(problems)
    print(f"{len(names)} archives, {failures} failed", flush=True)
    if failures:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
