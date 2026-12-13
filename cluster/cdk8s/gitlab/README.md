# Production GitLab

GitLab serves `gitlab.allegedly.works` (HTTPS and SSH on port 2223) and
`registry-gitlab.allegedly.works`. `gitlab`, `gitlab-ci` and `gitlab-demo` hold the
application, project runner and delivery acceptance workload. The Helm release and
Crossplane Workspace are both named `gitlab`. Its OpenTofu CLI workspace and PostgreSQL
backend schema are also named `gitlab`. The SSO providers Workspace owns the separate Authentik client,
application, callback and reflected `gitlab-oidc` Secret.

See the [repository migration tracker](../../docs/plans/forgejo_to_gitlab_migration.md) for cutovers, outstanding checks and the Haku handoff.

## Rollout order

1. Finish spike retirement before deploying this configuration. In particular, verify the
   spike's CiliumEnvoyConfig for GitLab Shell has gone. The old and new listeners both bind
   port 2223 on every HIL gateway node. Keep Forgejo serving its repositories until their
   separate import and cutover have been accepted.
2. Verify three Ready OVH control-plane nodes each have 50 GiB of `piraeus-ssd-local` capacity
   for Gitaly. Two CNPG instances each need another 25 GiB of SSD storage and scheduling
   headroom for PostgreSQL and the backup sidecar. Verify no production buckets or state
   schema contain data from a previous installation. Resolve ownership before starting if
   a production name is already in use.
3. After merge, watch the `gitlab-dependencies`, `gitlab`, `gitlab-bootstrap`, `gitlab-gitops`
   and `gitlab-integrations` Kustomizations in `ducktape-flux`. Verify the `gitlab` HelmRelease
   is Ready, its migration Job completed, and `Workspace/gitlab` reports Ready and Synced for
   its current generation. Each production Gitaly PVC must bind a 50 GiB SSD PV on a separate
   OVH control-plane node. Query Praefect replica generations and checksums after the first push.
4. Sign in with Authentik and use an authorized SSH key to run
   [`cluster/gitlab_acceptance/seed.sh`](../../gitlab_acceptance/seed.sh). It pushes a normal
   commit to `platform/acceptance`. The project runner tests the Go fixture and publishes to
   the production registry. Verify the protected-branch pipeline, image digest, Flux image
   commit and `gitlab-demo/acceptance` readiness. Production GitLab has no dependency on
   a Forgejo administrator credential.
5. The Toolbox backup CronJob runs daily at 05:17 UTC and retains 30 archives in
   `gitlab-backups`. Verify a completed Job and an archive in that bucket. The separate
   `gitlab-db-backups` bucket receives CNPG backups and WAL. Keep GitLab's Rails encryption
   keys recoverable independently of the archive. Recreate the ESO-backed bootstrap Job
   before its OpenTofu admin token expires (90 days).

The three single-copy Gitaly volumes use Praefect replication factor three. The chart has
hard hostname anti-affinity. GitLab classifies the Praefect chart as experimental and warns
that upgrades may need manual intervention. [Upstream chart status](https://docs.gitlab.com/charts/charts/gitlab/praefect/)

If the first migration fails while loading the database, check root user and project counts
before retrying. The [spike recovery](../../debug/gitlab_spike/2026-10-25-live.md#rollout-findings)
records the guarded native seed operation used after a partial first install.
