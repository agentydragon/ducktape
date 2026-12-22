"""Read-only GitLab container registry retention report."""

from __future__ import annotations

import argparse
import json
import re
import subprocess
import sys
from collections import defaultdict
from dataclasses import dataclass, field
from datetime import UTC, datetime, timedelta
from pathlib import Path
from typing import Any

_REGISTRY_PREFIX = re.escape("registry-gitlab.allegedly.works/")
_DATED_TAG_SUFFIX = r"[0-9]{14}-[0-9a-f]{7}"
_DIGEST = r"sha256:[0-9a-f]{64}"
TAG = re.compile("devel-" + _DATED_TAG_SUFFIX)
SHAPES = (
    ("dated-devel", TAG),
    ("dated-main", re.compile("main-" + _DATED_TAG_SUFFIX)),
    ("pr-merge", re.compile(r"[0-9]+-merge-" + _DATED_TAG_SUFFIX)),
    ("digest", re.compile(_DIGEST)),
    ("bare-hash", re.compile(r"[0-9a-f]{7,40}")),
    ("latest", re.compile(r"latest")),
)
# Git grep -E and log -G use the same ERE-compatible fragments as the scanner.
TOKEN = re.compile(f"{TAG.pattern}|{_DIGEST}")
_SOURCE_PATTERN = f"{_REGISTRY_PREFIX}|{TOKEN.pattern}"
REFERENCE = re.compile(_REGISTRY_PREFIX + r"([\w./-]+)[:@]([\w.:-]+)")
WORKLOADS = (
    "pods,deployments,statefulsets,daemonsets,replicasets,replicationcontrollers,"
    "jobs,cronjobs,podtemplates,environmenttemplates.agentplane.m.allegedly.works,"
    "sandboxtemplates.extensions.agents.x-k8s.io,"
    "sandboxwarmpools.extensions.agents.x-k8s.io,virtualmachines.kubevirt.io,"
    "virtualmachineinstances.kubevirt.io,virtualmachinepools.pool.kubevirt.io,"
    "sandboxes.agents.x-k8s.io,providers.pkg.crossplane.io,providerrevisions.pkg.crossplane.io,"
    "functions.pkg.crossplane.io,functionrevisions.pkg.crossplane.io,"
    "configurations.pkg.crossplane.io,configurationrevisions.pkg.crossplane.io"
)
SNAPSHOT_SQL = """
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '30s';
SELECT json_build_object(
  'captured_at', current_timestamp,
  'tags', (SELECT json_agg(json_build_object(
    'id', t.id, 'image', r.path, 'version', t.name, 'manifest', t.manifest_id,
    'created', extract(epoch FROM greatest(t.created_at, t.updated_at)),
    'last_pulled', extract(epoch FROM t.last_pulled_at)))
    FROM tags t JOIN repositories r ON r.id = t.repository_id),
  'manifests', (SELECT json_agg(json_build_array(
    m.id, r.path, encode(m.digest, 'hex'), m.subject_id))
    FROM manifests m JOIN repositories r ON r.id = m.repository_id),
  'children', (SELECT json_agg(json_build_array(parent_id, child_id)) FROM manifest_references),
  'files', (SELECT json_agg(json_build_array(f.manifest_id, b.id)) FROM (
    SELECT manifest_id, digest FROM layers
    UNION ALL
    SELECT id, configuration_blob_digest FROM manifests WHERE configuration_blob_digest IS NOT NULL
  ) f LEFT JOIN blobs b ON b.digest = f.digest),
  'blobs', (SELECT json_agg(json_build_array(id, size)) FROM blobs)
);
COMMIT;
"""


def run(args: list[str], *, input_text: str | None = None, timeout: int = 180) -> str:
    return subprocess.run(args, input=input_text, text=True, capture_output=True, check=True, timeout=timeout).stdout


@dataclass
class Protection:
    tokens: dict[str, set[str]] = field(default_factory=lambda: defaultdict(set))
    references: dict[str, set[str]] = field(default_factory=lambda: defaultdict(set))

    def scan(self, text: str, reason: str) -> None:
        # Split Kustomize newTag fields and image-tag metadata have no repository.
        # Protect matching dated tags/digests across repositories conservatively.
        for match in TOKEN.finditer(text):
            self.tokens[match.group()].add(reason)
        for match in REFERENCE.finditer(text):
            self.references[f"{match[1]}:{match[2]}"].add(reason)


def scan_repo(spec: str, rollback_days: int, protection: Protection) -> dict[str, Any]:
    path, separator, ref = spec.partition("=")
    repo = str(Path(path).resolve())
    ref = ref if separator else "HEAD"
    sha = run(["git", "-C", repo, "rev-parse", "--verify", f"{ref}^{{commit}}"]).strip()
    result = subprocess.run(
        ["git", "-C", repo, "grep", "-n", "-I", "-E", _SOURCE_PATTERN, sha, "--", "."],
        capture_output=True,
        text=True,
        check=False,
        timeout=180,
    )
    if result.returncode not in (0, 1):
        raise RuntimeError(f"git grep failed for {repo}: {result.stderr}")
    for line in result.stdout.splitlines():
        _, filename, number, content = line.split(":", 3)
        protection.scan(content, f"git:{Path(repo).name}:{sha[:12]}:{filename}:{number}")
    if rollback_days:
        patch = run(
            [
                "git",
                "-C",
                repo,
                "log",
                sha,
                f"--since={rollback_days} days ago",
                "--format=",
                "--no-ext-diff",
                "--unified=0",
                "-p",
                "-G",
                _SOURCE_PATTERN,
                "--",
                ".",
            ],
            timeout=300,
        )
        protection.scan(patch, f"rollback:{Path(repo).name}:{sha[:12]}:{rollback_days}d")
    return {
        "path": repo,
        "revision": sha,
        "shallow": run(["git", "-C", repo, "rev-parse", "--is-shallow-repository"]).strip() == "true",
    }


def scan_workloads(objects: dict[str, Any], protection: Protection) -> dict[str, int]:
    counts: dict[str, int] = defaultdict(int)
    for obj in objects["items"]:
        metadata = obj["metadata"]
        kind = obj["kind"]
        counts[kind] += 1
        reason = f"live:{kind}:{metadata.get('namespace', '')}/{metadata['name']}"
        # Include image IDs, init/ephemeral containers, embedded Pod specs and env
        # values. Skip managedFields and annotations containing historical objects.
        for section in ("spec", "status", "template"):
            protection.scan(json.dumps(obj.get(section, {})), reason)
    return dict(counts)


def classify_shape(version: str) -> str:
    """Name of the tag scheme `version` follows, or `unrecognized`."""
    return next((name for name, pattern in SHAPES if pattern.fullmatch(version)), "unrecognized")


def make_report(
    snapshot: dict[str, Any], protection: Protection, *, project: str, keep: int, days: int, now: datetime
) -> dict[str, Any]:
    blobs: dict[int, int] = dict(snapshot["blobs"] or [])
    manifests = {}
    children: dict[int, set[int]] = defaultdict(set)
    for mid, image, digest, subject in snapshot["manifests"] or []:
        # GitLab prefixes the SHA-256 bytes with a one-byte algorithm identifier.
        if mid in manifests or not re.fullmatch("01[0-9a-f]{64}", digest):
            raise ValueError(f"Duplicate manifest ID or unsupported digest for {mid}")
        manifests[mid] = (image, "sha256:" + digest[2:])
        if subject is not None:
            children[mid].add(subject)
    for parent, child in snapshot["children"] or []:
        children[parent].add(child)
    if any(mid not in manifests for parent, refs in children.items() for mid in (parent, *refs)):
        raise ValueError("Unknown manifest in registry references")
    files: dict[int, set[int]] = defaultdict(set)
    for mid, blob in snapshot["files"] or []:
        if mid not in manifests or blob not in blobs:
            raise ValueError(f"Unknown manifest or blob: {mid}, {blob}")
        files[mid].add(blob)

    def descendants(roots: set[int]) -> set[int]:
        seen: set[int] = set()
        pending = roots.copy()
        while pending:
            mid = pending.pop()
            seen.add(mid)
            pending.update(children[mid] - seen)
        return seen

    versions = {t["id"]: t for t in snapshot["tags"] or []}
    if len(versions) != len(snapshot["tags"] or []):
        raise ValueError("Duplicate tag ID")
    groups: dict[str, list[dict[str, Any]]] = defaultdict(list)
    blob_refs: dict[int, set[int]] = defaultdict(set)
    version_blobs: dict[int, set[int]] = defaultdict(set)
    digests: dict[int, set[str]] = defaultdict(set)
    reachable: set[int] = set()
    for tag_id, tag in versions.items():
        groups[tag["image"]].append(tag)
        seen = descendants({tag["manifest"]})
        for mid in seen:
            image, digest = manifests[mid]
            if image != tag["image"]:
                raise ValueError(f"Manifest {mid} belongs to another repository")
            digests[tag_id].add(digest)
            version_blobs[tag_id].update(files[mid])
        reachable.update(seen)
        for blob in version_blobs[tag_id]:
            blob_refs[blob].add(tag_id)

    # Independently retained digest-only manifests can still pin a tagged
    # subtree. Walk descendants even when another tag reaches them too.
    retained = descendants(manifests.keys() - reachable)
    pinned = {blob for mid in retained for blob in files[mid]}
    candidates: set[int] = set()
    out_of_policy_members: dict[tuple[str, str], set[int]] = defaultdict(set)
    details = []
    recent_cutoff = (now - timedelta(days=days)).timestamp()
    for image, group in sorted(groups.items()):
        ordered = sorted(group, key=lambda v: (v["created"], v["id"]), reverse=True)
        newest = {v["id"] for v in ordered[:keep]}
        for v in group:
            reasons: set[str] = set()
            if image != project and not image.startswith(project + "/"):
                reasons.add("outside-scope")
            if not TAG.fullmatch(v["version"]):
                reasons.add("not-dated-devel-tag")
            if reasons:
                out_of_policy_members[image, classify_shape(v["version"])].add(v["id"])
            if v["id"] in newest:
                reasons.add("newest-N")
            if max(v["created"], v.get("last_pulled") or 0) >= recent_cutoff:
                reasons.add("recent")
            reasons.update(protection.tokens.get(v["version"], set()))
            reasons.update(protection.references.get(f"{image}:{v['version']}", set()))
            for digest in digests[v["id"]]:
                reasons.update(protection.tokens.get(digest, set()))
                reasons.update(protection.references.get(f"{image}:{digest}", set()))
            if not reasons:
                candidates.add(v["id"])
            details.append(
                {
                    **v,
                    "image": image,
                    "candidate": not reasons,
                    "reasons": sorted(reasons),
                    "digests": sorted(digests[v["id"]]),
                    "referenced_bytes": sum(blobs[b] for b in version_blobs[v["id"]]),
                }
            )
    reclaimable = {b for b, refs in blob_refs.items() if b not in pinned and refs <= candidates}
    out_of_policy = []
    for (image, shape), ids in sorted(out_of_policy_members.items()):
        group_blobs = set().union(*(version_blobs[i] for i in ids))
        out_of_policy.append(
            {
                "image": image,
                "shape": shape,
                "versions": len(ids),
                "unique_referenced_bytes": sum(blobs[b] for b in group_blobs),
                "exclusive_bytes": sum(blobs[b] for b in group_blobs if b not in pinned and blob_refs[b] <= ids),
                "examples": sorted({versions[i]["version"] for i in ids})[:3],
            }
        )
    unreferenced = set(blobs) - blob_refs.keys() - pinned
    images = []
    for image, group in sorted(groups.items()):
        selected = {v["id"] for v in group} & candidates
        image_blobs = set().union(*(version_blobs[v["id"]] for v in group))
        freed_alone = {b for b in image_blobs if b not in pinned and blob_refs[b] <= selected}
        images.append(
            {
                "image": image,
                "versions": len(group),
                "candidates": len(selected),
                "unique_referenced_bytes": sum(blobs[b] for b in image_blobs),
                "reclaimable_alone_bytes": sum(blobs[b] for b in freed_alone),
            }
        )
    return {
        "captured_at": snapshot["captured_at"],
        "policy": {"project": project, "keep_newest": keep, "min_age_days": days},
        "summary": {
            "images": len(groups),
            "versions": len(versions),
            "candidate_versions": len(candidates),
            "registry_blob_bytes": sum(blobs.values()),
            "candidate_unique_blob_bytes": sum(blobs[b] for b in reclaimable),
            "already_unreferenced_blob_bytes": sum(blobs[b] for b in unreferenced),
            "already_unreferenced_blobs": len(unreferenced),
        },
        "images": images,
        "out_of_policy": out_of_policy,
        "versions": details,
    }


def gib(size: int) -> str:
    return f"{size / 1024**3:,.2f}"


def markdown(report: dict[str, Any]) -> str:
    s, policy = report["summary"], report["policy"]
    lines = [
        "# GitLab retention report",
        "",
        f"Snapshot: {report['captured_at']}. Read-only; no deletions or rules installed.",
        "",
        f"Hypothetical policy: `{policy['project']}` dated `devel-*` container tags only; keep newest "
        f"{policy['keep_newest']} per image and versions under {policy['min_age_days']} days, plus known references.",
        "",
        f"- {s['images']} images; {s['versions']} versions; {s['candidate_versions']} candidate versions.",
        f"- Registry blobs: {gib(s['registry_blob_bytes'])} GiB logical.",
        f"- Blobs referenced exclusively by candidates: {gib(s['candidate_unique_blob_bytes'])} GiB logical.",
        f"- Already unreferenced: {gib(s['already_unreferenced_blob_bytes'])} GiB "
        f"({s['already_unreferenced_blobs']} blobs).",
        "",
        "These bytes are deduplicated across registry repositories. They exclude manifests, uploads, "
        "CI artifacts/logs, storage replication, and SeaweedFS volume garbage. They are database-accounted "
        "logical bytes, not a measurement of immediately recoverable disk space.",
        "",
        "## Coverage and limitations",
        "",
        "- All listed live workload kinds were read cluster-wide, including dormant templates and old ReplicaSets.",
        "- Git scans use committed revisions; local uncommitted files and unlisted repositories are excluded.",
        "- Split tag fields are protected conservatively wherever a dated tag or digest appears, including docs/tests.",
        "- Untagged roots, non-devel tags and other projects are retained; see `Versions outside the policy`.",
        "- Source, cluster and registry reads are separate snapshots. This is not authorization to delete.",
        "- External consumers and custom workload kinds beyond the listed kinds may add protection requirements.",
        "",
        "### Git revisions scanned",
        "",
    ]
    lines.extend(
        f"- `{repo['path']}` at `{repo['revision']}` (shallow: {repo['shallow']})." for repo in report["repos"]
    )
    lines += ["", f"Rollback history scanned: {report['rollback_days']} days.", "", "### Live workload kinds", ""]
    lines += [f"- `{kind}`: {count}" for kind, count in sorted(report["workload_counts"].items())]
    lines += ["", "### Flux Git sources (inventory; not automatically cloned)", ""]
    for source in report["flux_sources"]:
        lines.append(
            f"- `{source['name']}`: `{source['url']}` at `{source['revision']}` "
            f"(revision scanned: {source['revision_scanned']})."
        )
    lines += [
        "",
        "## Largest images by referenced blobs",
        "",
        "Images can share blobs, so these sizes must not be summed.",
        "",
        "| Image | Unique referenced (GiB) | Versions | Candidates |",
        "| --- | ---: | ---: | ---: |",
    ]
    lines.extend(
        f"| `{row['image']}` | {gib(row['unique_referenced_bytes'])} | {row['versions']} | {row['candidates']} |"
        for row in sorted(report["images"], key=lambda r: r["unique_referenced_bytes"], reverse=True)[:15]
    )
    lines += [
        "",
        "## Versions outside the policy",
        "",
        "Never candidates, whatever their age. `Exclusive` bytes are held only by that group; "
        "`Referenced` bytes may also be held by other groups. `UNRECOGNIZED` matches no known tag scheme.",
        "",
        "| Image | Shape | Versions | Exclusive (GiB) | Referenced (GiB) | Examples |",
        "| --- | --- | ---: | ---: | ---: | ---: | --- |",
    ]
    for g in sorted(report["out_of_policy"], key=lambda g: (g["shape"] == "unrecognized", -g["exclusive_bytes"])):
        shape = "**UNRECOGNIZED**" if g["shape"] == "unrecognized" else g["shape"]
        lines.append(
            f"| `{g['image']}` | {shape} | {g['versions']} "
            f"| {gib(g['exclusive_bytes'])} | {gib(g['unique_referenced_bytes'])} "
            f"| {', '.join(f'`{e}`' for e in g['examples'])} |"
        )
    lines += [
        "",
        "## Candidate images",
        "",
        "Per-image reclaimable bytes assume only that image's candidates are removed. Shared blobs "
        "released only by deleting candidates across multiple images appear only in the global total.",
        "",
        "| Image | Versions | Candidates | Reclaimable alone (GiB) |",
        "| --- | ---: | ---: | ---: |",
    ]
    for row in sorted(report["images"], key=lambda r: r["reclaimable_alone_bytes"], reverse=True):
        if row["candidates"]:
            lines.append(
                f"| `{row['image']}` | {row['versions']} | {row['candidates']} | {gib(row['reclaimable_alone_bytes'])} |"
            )
    lines += [
        "",
        "## Old versions protected by references",
        "",
        "| Image | Version | Protection |",
        "| --- | --- | --- |",
    ]
    for version in report["versions"]:
        references = [r for r in version["reasons"] if r.startswith(("git:", "live:", "rollback:"))]
        if (
            "outside-scope" not in version["reasons"]
            and TAG.fullmatch(version["version"])
            and references
            and "recent" not in version["reasons"]
        ):
            lines.append(f"| `{version['image']}` | `{version['version']}` | {'; '.join(references[:3])} |")
    return "\n".join(lines) + "\n"


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--db-pod", required=True, help="GitLab CNPG pod; local postgres peer authentication")
    parser.add_argument("--namespace", default="gitlab")
    parser.add_argument("--database", default="registry")
    parser.add_argument("--project", default="agentydragon/ducktape")
    parser.add_argument(
        "--repo", action="append", required=True, help="Git checkout PATH[=REV]; repeat for each desired/applied source"
    )
    parser.add_argument("--keep-newest", type=int, default=10)
    parser.add_argument("--min-age-days", type=int, default=30)
    parser.add_argument("--rollback-days", type=int, default=30)
    parser.add_argument("--output", type=Path, required=True, help="Output path prefix (.json and .md)")
    args = parser.parse_args()
    if min(args.keep_newest, args.min_age_days, args.rollback_days) < 0:
        parser.error("retention parameters must be nonnegative")
    now = datetime.now(UTC)
    sources = json.loads(run(["kubectl", "get", "gitrepositories.source.toolkit.fluxcd.io", "-A", "-o", "json"]))
    print("Reading GitLab registry snapshot...", file=sys.stderr)
    snapshot = json.loads(
        run(
            [
                "kubectl",
                "exec",
                "-i",
                "-n",
                args.namespace,
                args.db_pod,
                "-c",
                "postgres",
                "--",
                "psql",
                "-X",
                "-qAt",
                "-v",
                "ON_ERROR_STOP=1",
                "-U",
                "postgres",
                "-d",
                args.database,
            ],
            input_text=SNAPSHOT_SQL,
            timeout=60,
        )
    )
    protection = Protection()
    repos = []
    for spec in args.repo:
        print(f"Scanning Git source {spec}...", file=sys.stderr)
        repos.append(scan_repo(spec, args.rollback_days, protection))
    print("Reading live workload references and Flux sources...", file=sys.stderr)
    workloads = json.loads(run(["kubectl", "get", WORKLOADS, "-A", "-o", "json"]))
    counts = scan_workloads(workloads, protection)
    report = make_report(
        snapshot, protection, project=args.project, keep=args.keep_newest, days=args.min_age_days, now=now
    )
    scanned_revisions = {repo["revision"] for repo in repos}
    report.update(
        {
            "repos": repos,
            "rollback_days": args.rollback_days,
            "workload_counts": counts,
            "kube_context": run(["kubectl", "config", "current-context"]).strip(),
            "workload_resources": WORKLOADS,
            "flux_sources": [
                {
                    "name": f"{s['metadata']['namespace']}/{s['metadata']['name']}",
                    "url": s["spec"]["url"],
                    "revision": s.get("status", {}).get("artifact", {}).get("revision"),
                    "revision_scanned": s.get("status", {}).get("artifact", {}).get("revision", "").split(":")[-1]
                    in scanned_revisions,
                }
                for s in sources["items"]
            ],
        }
    )
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.with_suffix(".json").write_text(json.dumps(report, indent=2) + "\n")
    args.output.with_suffix(".md").write_text(markdown(report))
    print(json.dumps(report["summary"], indent=2))


if __name__ == "__main__":
    main()
