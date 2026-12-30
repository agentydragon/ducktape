"""Rank screenshots that keep changing across PRs with nothing else in their target.

Such a screenshot is a lead, not proof: a rerun of unchanged code shows whether it is unstable.
Reads the published review of each PR updated in the window (`gh` for the comments, S3 for the bundles).
"""

import argparse
import json
import re
import subprocess
import urllib.error
import urllib.request
from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor
from typing import Any

SITE = "https://s3.allegedly.works/pr-visuals"


def review_commits(repo: str, since: str) -> dict[str, str]:
    """The newest reviewed commit of each PR, by comment URL."""
    commits = {}
    page = 1
    while True:
        query = f"repos/{repo}/issues/comments?since={since}&per_page=100&page={page}"
        comments = json.loads(subprocess.run(["gh", "api", query], check=True, capture_output=True, text=True).stdout)
        for comment in comments:
            if match := re.match(r'<!-- pr-visuals .*"commit_sha":"([0-9a-f]{40})"', comment["body"]):
                commits[comment["html_url"].partition("#")[0]] = match[1]
        if len(comments) < 100:
            return commits
        page += 1


def review(commit: str) -> dict[str, Any] | None:
    """The review bundle, or `None` for a commit whose review was never published."""
    try:
        with urllib.request.urlopen(f"{SITE}/reviews-test-outputs/{commit}/metadata.json", timeout=60) as response:
            bundle: dict[str, Any] = json.load(response)
            return bundle
    except urllib.error.HTTPError as error:
        if error.code in (403, 404):
            return None
        raise


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--repo", default="agentydragon/ducktape")
    parser.add_argument("--since", required=True, help="UTC time, e.g. 2026-12-26T00:00:00Z")
    parser.add_argument("--lone", type=int, default=4, help="most changed screenshots a target may have to count")
    parser.add_argument("--top", type=int, default=60)
    args = parser.parse_args()

    commits = review_commits(args.repo, args.since)
    with ThreadPoolExecutor(12) as pool:
        reviews = dict(zip(commits, pool.map(review, commits.values()), strict=True))
    flips = defaultdict(list)
    seen: Counter[tuple[str, str, str | None]] = Counter()
    compared = set()
    for pull, bundle in reviews.items():
        for test in bundle["tests"] if bundle else ():
            # New screenshots, and targets whose baseline used another Bazel configuration, have nothing to compare with.
            shots = [
                asset
                for asset in test["assets"]
                if asset["role"] == "screenshot" and asset.get("classification") in ("unchanged", "modified")
            ]
            if shots:
                compared.add(pull)
            changed = [asset for asset in shots if asset["classification"] == "modified"]
            seen.update((test["target_label"], asset["case_id"], asset.get("checkpoint")) for asset in shots)
            if len(changed) <= args.lone:
                for asset in changed:
                    flips[test["target_label"], asset["case_id"], asset.get("checkpoint")].append((pull, asset))

    print(
        f"{len(reviews)} PR reviews, {len(compared)} with compared screenshots, {len(flips)} lone changed screenshots"
    )
    for key, changes in sorted(flips.items(), key=lambda item: -len(item[1]))[: args.top]:
        pull, asset = changes[-1]
        target, case, checkpoint = key
        print(f"\n{len(changes)}/{seen[key]} PRs  {target}  {case.rpartition('::')[2]}  {checkpoint or ''}")
        print(f"  {pull}")
        for side in ("baseline", "candidate"):
            print(f"  {side} {SITE}/assets/{asset[f'{side}_sha256']}.png")


if __name__ == "__main__":
    main()
