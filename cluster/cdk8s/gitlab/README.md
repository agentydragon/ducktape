# Production GitLab

GitLab serves `gitlab.allegedly.works` (HTTPS and SSH on port 2223) and
`registry-gitlab.allegedly.works`. The application runs in the `gitlab` namespace. The Helm release and
Crossplane Workspace are both named `gitlab`. Its OpenTofu CLI workspace and PostgreSQL
backend schema are also named `gitlab`. The SSO providers Workspace owns the separate Authentik client,
application, callback and reflected `gitlab-oidc` Secret.

## Rollout order

1. Finish spike retirement before deploying this configuration. In particular, verify the
   spike's CiliumEnvoyConfig for GitLab Shell has gone. The old and new listeners both bind
   port 2223 on every HIL gateway node.
2. Verify three Ready OVH control-plane nodes each have 50 GiB of `piraeus-ssd-local` capacity
   for Gitaly. Two CNPG instances each need another 25 GiB of SSD storage and scheduling
   headroom for PostgreSQL and the backup sidecar. Verify no production buckets or state
   schema contain data from a previous installation. Resolve ownership before starting if
   a production name is already in use.
3. After merge, watch the `gitlab-dependencies`, `gitlab`, `gitlab-bootstrap`, `gitlab-gitops`
   Kustomizations in `ducktape-flux`. Verify the `gitlab` HelmRelease
   is Ready, its migration Job completed, and `Workspace/gitlab` reports Ready and Synced for
   its current generation. Each production Gitaly PVC must bind a 50 GiB SSD PV on a separate
   OVH control-plane node. Query Praefect replica generations and checksums after the first push.
4. The Toolbox backup CronJob runs daily at 05:17 UTC and retains 30 archives in
   `gitlab-backups`. Verify a completed Job and an archive in that bucket. The separate
   `gitlab-db-backups` bucket receives CNPG backups and WAL. Keep GitLab's Rails encryption
   keys recoverable independently of the archive. Recreate the ESO-backed bootstrap Job
   before its OpenTofu admin token expires (90 days).

The three single-copy Gitaly volumes use Praefect replication factor three. The chart has
hard hostname anti-affinity. GitLab classifies the Praefect chart as experimental and warns
that upgrades may need manual intervention. [Upstream chart status](https://docs.gitlab.com/charts/charts/gitlab/praefect/)
Standalone Gitaly is generally available but has no repository-level failover. GitLab's
[Scaling Git design](https://handbook.gitlab.com/handbook/engineering/architecture/design-documents/scaling-git/)
(Git data in object storage, stateless Gitaly) is uncommitted, may be enterprise-only, and needs S3 semantics
(read-after-write, conditional writes, ordered listing) not verified on our SeaweedFS. Recheck its release,
licensing and migration path from Praefect before relying on it.

The spike's namespace working set was 10–15 GiB; Forgejo's was 1.3 GiB, in a different window. Rails
startup showed long I/O stalls when container images sat on a busy HDD. [Startup I/O](../../debug/gitlab_spike/2026-10-26-startup-io.md)

## Recovery

Backup archives and CNPG backups live in SeaweedFS S3 inside this cluster. No independent copy exists, and a
restore has never been rehearsed: the operator accepted that risk at cutover. The Rails and SSH host keys are
escrowed separately. [Recovery keys runbook](../../docs/runbooks/gitlab_recovery_keys.md)

## Imported history

Repositories came from Forgejo as Git refs. Forgejo issues, pull-request discussions and CI logs were not
imported, and Forgejo was deleted on 2026-12-17 without a backup. `haku/haku-state` alone keeps the old
pull-request heads as `refs/forgejo-pull/*`.

## GitLab Free gotchas

- No [required merge-request approvals](https://docs.gitlab.com/user/project/merge_requests/approvals/#required-approvals).
- [Overlapping protected-branch rules](https://docs.gitlab.com/user/project/repository/branches/protection_rules/)
  resolve to the most permissive rule for most settings. Test the effective permissions, not each rule.
- No [pull mirroring](https://docs.gitlab.com/user/project/repository/mirror/pull/). Mirroring GitHub into
  GitLab needs a scoped fetch/push job that cannot overwrite GitLab-owned refs.

If the first migration fails while loading the database, check root user and project counts
before retrying. The [spike recovery](../../debug/gitlab_spike/2026-10-25-live.md#rollout-findings)
records the guarded native seed operation used after a partial first install.
