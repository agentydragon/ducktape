# Production GitLab

GitLab serves `gitlab.allegedly.works` (HTTPS and SSH on port 2223) and
`registry-gitlab.allegedly.works`. The application runs in the `gitlab` namespace. The Helm release and
Crossplane Workspace are both named `gitlab`. Its OpenTofu CLI workspace and PostgreSQL
backend schema are also named `gitlab`. The SSO providers Workspace owns the separate Authentik client,
application, callback and reflected `gitlab-oidc` Secret.

## Rollout order

1. Verify three Ready OVH control-plane nodes each have 50 GiB of `piraeus-ssd-local` capacity
   for Gitaly. Two CNPG instances each need another 25 GiB of SSD storage and scheduling
   headroom for PostgreSQL and the backup sidecar. Verify no production buckets or state
   schema contain data from a previous installation. Resolve ownership before starting if
   a production name is already in use.
2. After merge, watch the `gitlab-dependencies`, `gitlab`, `gitlab-bootstrap`, `gitlab-gitops`
   Kustomizations in `ducktape-flux`. Verify the `gitlab` HelmRelease
   is Ready, its migration Job completed, and `Workspace/gitlab` reports Ready and Synced for
   its current generation. Each production Gitaly PVC must bind a 50 GiB SSD PV on a separate
   OVH control-plane node. Query Praefect replica generations and checksums after the first push.
3. The Toolbox backup CronJob runs daily at 05:17 UTC and retains 30 archives in
   `gitlab-backups`. Verify a completed Job and an archive in that bucket. The archive skips the
   container registry: its blobs exist only in the SeaweedFS `gitlab-registry` bucket, and its
   metadata database is restored with the CNPG cluster. The separate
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

The spike's namespace working set was 10–15 GiB; Forgejo's was 1.3 GiB, in a different window.

## Slow cold starts

Webservice and Sidekiq load the full Rails application: about 80 s of CPU when warm. Cold reads of image
files from a busy HDD root disk (containerd's `/var`) can add minutes. Bootsnap cache hits still read files.
One spike reproduction on a busy HDD worker was interrupted after 491 s having used 7 s of CPU, with the
main thread in disk sleep. Probe kills repeat that work, so `app.py` budgets a long startup probe, a 900 s
Sidekiq liveness delay and a longer `progressDeadlineSeconds`. An SSD-backed root disk for the app Pods is
the direct fix; feature flags only reduce the CPU part.

- Sidekiq opens its health port `3808` only after Rails boot and its startup callbacks. Metrics on `3807`
  come up earlier. Refused readiness connections during boot do not mean the worker is wedged.
- When liveness kills a booting Sidekiq, the memory watchdog logs `memwd_reason: background task stopped`.
  That is shutdown cleanup, not an RSS kill. Check the Pod events for the cause.

## Recovery

Backup archives and CNPG backups live in SeaweedFS S3 inside this cluster. No independent copy exists, and a
restore has never been rehearsed: the operator accepted that risk at cutover. The Rails and SSH host keys are
escrowed separately. [Recovery keys runbook](../../docs/runbooks/gitlab_recovery_keys.md)

- Never treat a snapshot of one Gitaly PVC as a backup. Praefect's metadata can diverge from the repository
  disks. [Praefect recovery](https://docs.gitlab.com/administration/gitaly/praefect/)
- `backup-utility` does not back up the Praefect database. It lives in the same CNPG cluster as the Rails
  database, so restore one CNPG recovery point for both, then the GitLab archive.
- `backup-utility` reports HTTP 403 and skips categories whose features are disabled (`external_diffs`,
  `terraform_state`, `pages`, `ci_secure_files`, `agent_plan_content`, `ci_catalog_bundles`). Before
  enabling one of these features, give it a bucket and check that the backup covers it.
- `praefect check` writes and reads a small check record. It is not read-only.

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

- A project `DELETE` only schedules deletion and renames the project. To remove it now, repeat the request
  with `permanently_remove=true` and the exact `full_path`.

## Interrupted first install

GitLab's `db.rake` runs `db:seed_fu` only when every database was freshly loaded. If the first migration
is interrupted after the schema loads, retries migrate the existing schema and never seed. The instance
then has no root user. Check the counts; seed only if both are zero:

```bash
kubectl -n gitlab exec deploy/gitlab-toolbox -c toolbox -- gitlab-rails runner 'puts "#{User.count}|#{Project.count}"'
kubectl -n gitlab get secret gitlab-root-password -o jsonpath='{.data.password}' | base64 -d |
  kubectl -n gitlab exec -i deploy/gitlab-toolbox -c toolbox -- \
    sh -c 'read -r GITLAB_ROOT_PASSWORD && export GITLAB_ROOT_PASSWORD && gitlab-rake db:seed_fu'
```

The spike recovered this way on 2026-10-25 (counts went from `0|0` to `1|0`). This exact command has not
run against production. The bootstrap Job still owns the admin token afterwards.
