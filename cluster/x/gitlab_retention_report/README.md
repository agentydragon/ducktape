# GitLab registry retention report

Estimate which GitLab container tags could be removed and how many logical
layer and configuration bytes depend exclusively on those tags. The tool writes
Markdown and JSON. It cannot delete tags or install a cleanup policy.

Run through Bazel with cluster-wide workload and Flux source reads, and
`pods/exec` on a GitLab CNPG pod. PostgreSQL uses local peer authentication.

```bash
bb run //cluster/x/gitlab_retention_report -- \
  --db-pod "$(kubectl -n gitlab get cluster.postgresql.cnpg.io gitlab-db -o jsonpath='{.status.currentPrimary}')" \
  --repo /path/to/ducktape=origin/devel \
  --repo /path/to/gaffer-private=origin/main \
  --repo /path/to/finance-agent=origin/main \
  --repo /path/to/haku-state=origin/main \
  --output "$report_dir/gitlab-retention"
```

Set `report_dir` to a private scratch directory. Fetch full clones first. Include
both desired heads and Flux's applied revisions with repeated `--repo PATH=REV`
arguments when they differ. The report lists which exact Flux revisions were
scanned. It excludes uncommitted edits and does not fetch missing sources.

## Policy

By default only dated `devel-YYYYMMDDhhmmss-abcdef0` tags under the project
`agentydragon/ducktape` are eligible. Keep the newest 10 tags per image and
any tag created, updated or recorded as pulled in the last 30 days. Pull
timestamps can be absent. Override with `--project`, `--keep-newest` and
`--min-age-days`. Use the full project path, including all group components.

The scanner also protects references in live workloads, committed sources and
30 days of rollback history (`--rollback-days`). This includes old ReplicaSets,
Jobs, VM pools, sandbox templates and Crossplane packages and their revisions. A dated tag or SHA-256 digest anywhere in
scanned text protects matches across repositories, including split Kustomize
fields, docs and tests. A protected child digest protects the parent index.

## Accounting and review

A single repeatable-read, read-only query scans the GitLab registry metadata
database with a 30-second statement timeout. It reads no layer contents.
Tags reach layers and configurations through manifests, index children and
artifact subjects. Manifests outside all tagged trees retain their blobs and
descendants conservatively. A shared blob counts once globally and only when
every referring tag is a candidate. Per-image estimates require that image's
candidates alone to release the blob.

The estimate excludes manifest payloads, uploads, CI artifacts, replication
and SeaweedFS garbage. GitLab garbage collection and storage reclamation can
lag tag removal. Never edit registry tables or bucket objects to apply a report.

Check the JSON `versions` entries with `candidate: true` against the listed
source revisions, external consumers, and workload kinds outside the scan.
Source, registry and cluster snapshots are separate. Refresh the report before
any separately authorized cleanup through GitLab.
