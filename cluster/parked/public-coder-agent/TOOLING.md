# Public Coder access checks

For [reactivation](README.md#resuming). The parked app has no live grants.

## Workspace

Use OpenClaw's local tools for Pod files, processes, worktrees, caches and
tests. Source `.openclaw/ducktape-env.sh` and install the workspace hooks
in each new Ducktape worktree. Check image and workspace tools for missing
binaries. Change Flux desired state in Git. Ask the operator for live cluster
or workstation evidence. The Pod has no host shell or Kubernetes API access.

## Egress rules

After restoration, check `agentplane egress rules` through the local gRPC
route. Keep proxy and CA settings. The [app](../../cdk8s/public_coder/app.py)
supplies placeholders for the routes below. Verify actual grants before use.
Never print credentials or probe unrelated repositories.

- **GitHub.** `GH_PAT` and `GITHUB_TOKEN` carry the same header placeholder.
  Verify `agentydragon-agent` via a scoped read. Use Git and REST on public
  repositories. Push to `agentydragon-agent/ducktape` and open PRs against
  `agentydragon:devel`. Upstream push denial is expected. Never auto-merge.
  This credential had no access to `agentydragon/gaffer-private`.
- **AIQuota.** Check [permitted GET paths](../../cdk8s/agentplane/egress_staging_credentials.py)
  before sending `AIQUOTA_API_BEARER_TOKEN` as a bearer to
  `https://dashboard.allegedly.works/api/quota/v1/quotas` or provider reads.
- **ClickHouse.** Use HTTP Basic with `CLICKHOUSE_PUBLIC_CODER_USER` and
  `CLICKHOUSE_PUBLIC_CODER_PASSWORD` through the proxy at
  `http://clickhouse.clickhouse.svc.cluster.local:8123/`.
  Exclude Service suffixes and CIDRs from `NO_PROXY` so substitution runs.
  [public_coder_analytics](../../cdk8s/clickhouse/installation.py) has a
  read-only profile and quota, with SELECT on `aiquota.aiquota_windows`
  and `aiquota.raw_http_observations`.
- **Brave Search.** Scope `BRAVE_API_KEY` substitution to
  `X-Subscription-Token` on `api.search.brave.com`. Restore the ExternalSecret
  from the shared Brave key rather than provisioning a second copy.
- **Matrix.** Check the [plugin proxy and login boundary](README.md#matrix).

For presentation details use `agentplane guide /egress/credentials.md`.
