# GitLab replacement spike

This component deploys a separate GitLab Free evaluation instance through the normal
cdk8s → ArtifactGenerator → Flux path. Merging enables its Kustomizations. The generated
outputs live under `cluster/generated/gitlab-spike/`.

[Live findings and benchmark evidence, 2026-10-25](../../debug/gitlab_spike/2026-10-25-live.md)
record the deployed proofs, resource costs and remaining replacement gates.

- Web: `https://gitlab-spike.allegedly.works`
- Registry: `registry-gitlab-spike.allegedly.works`
- SSH: `gitlab-spike.allegedly.works:2223`
- Provisioned project: `spike/acceptance`

The five Flux stages are prerequisites (namespaces, ESO credentials, databases, Valkey and S3) → GitLab →
bootstrap API token → `tf/gitops/gitlab-spike` → Runner, delivery and benchmark resources.
Authentik provisioning is part of `tf/gitops/sso-providers`. Terraform creates the human
account and links its current Authentik UID before login; automatic account creation is off.
The human account receives the existing Forgejo SSH public keys for `atlas`, `iguana`,
`rugged`, and `wyrm2`.

Provider constraints are declared in both `tf/gitops/gitlab-spike/BUILD.bazel`
(for Bazel) and `terraform.tf` (for the in-cluster OpenTofu root); update both together.

Praefect manages three separate Gitaly PVCs with one 50 GiB local SSD copy each on distinct
OVH control-plane nodes. GitLab and Praefect use separate databases and login roles in one two-instance
CNPG cluster, with 25 GiB SSD storage per instance and one coordinated CNPG backup stream.
Gitaly cgroup isolation is disabled pending validation of the writable cgroup mount on Talos.
The experimental Praefect chart and beta Kubernetes topology remain evaluation constraints.

Sidekiq scales from the chart minimum of one Pod to a maximum of two, with concurrency
10 per Pod. Evaluate memory alongside queue depth and job latency before reducing it further.

ESO owns the root password and bootstrap-token Secret. The bootstrap Job installs that
token through Toolbox without printing it. Its PAT expires after 90 days; recreating the
bootstrap Job renews it. Terraform owns and rotates the project-scoped proof and Flux tokens.
The standalone GitLab benchmark PAT expires on `2027-01-22`.

The benchmark CronJobs are suspended. The failure policy selects no pod until the guarded
proof script labels the chosen spike Gitaly primary. Deployment does not start benchmarks
or inject failures. PVCs, buckets and stateful Flux inventories retain/orphan their data;
teardown needs an inventory review.

Acceptance commands, evidence requirements and replacement gaps are in
[`cluster/x/gitlab_spike/README.md`](../../x/gitlab_spike/README.md). No live acceptance
result is implied by successful synthesis, chart rendering or CI.

## Moving the existing Gitaly claims to SSD

Schedule a maintenance window before merging the storage-class change. Kubernetes makes
`volumeClaimTemplates` immutable. The running StatefulSet retains its claims on deletion
and scale-down, and both storage classes retain their PVs. A Helm upgrade alone cannot
move the repositories.

1. Record all three `repo-data-gitlab-spike-gitaly-default-{0,1,2}` claim UIDs, PV names,
   volume handles and node affinities. Check each old PV has reclaim policy `Retain`.
   Capture repository refs and the [Praefect replica checks](../../x/gitlab_spike/README.md)
   for the acceptance project. Confirm three Ready OVH control-plane nodes each have room
   for one 50 GiB `piraeus-ssd-local` volume and one Gitaly pod.
2. Suspend `Kustomization/ducktape-flux/gitlab-spike` and `HelmRelease/gitlab-spike/gitlab-spike`
   before the merge. Verify both are suspended and no upgrade is running. Block spike writes,
   drain background jobs, then stop Praefect and Gitaly. Verify all six pods have exited.
3. Mount each HDD claim read-only in a temporary pod on its original node. Archive the whole
   filesystem for each ordinal separately, including dotfiles, numeric ownership, permissions,
   hard links and extended attributes. Verify each archive against its source before releasing
   the mount. Keep the ordinal-to-PV mapping and the three retained HDD volumes for rollback.
4. Remove only the stopped Gitaly StatefulSet and its three inventoried PVCs. Create three
   50 GiB `ReadWriteOnce` PVCs with the same names and the new storage class. Restore each
   archive to its matching ordinal using a temporary restore pod. Give each pod a different
   OVH control-plane hostname **selector** and a control-plane toleration so the scheduler
   triggers `WaitForFirstConsumer` binding. Verify each restored tree against its archive,
   remove the restore pods and check SSD PV node affinities before starting Gitaly.
5. Apply the merged HelmRelease values via the app Kustomization and resume the HelmRelease.
   Confirm the new StatefulSet has three Ready replicas and Praefect is back at three replicas.
   Check the previously captured refs, Praefect health, generations and all replica checksums.
   Verify a push and fetch on the acceptance project before reopening external writes.

If restoration or verification fails before writes reopen, keep the spike offline. Return to
HDD values, stop Gitaly, and rebind the original retained HDD PVs by ordinal to their original
claim names. Verify refs and replica health before reopening. After any new writes, including
the test push, the HDD copies represent the pre-cutover state. Account for those writes before
rolling back. Retire the old PVs separately after accepting the migration.

## Recorded performance references

Median seconds from the [July investigation](../../debug/git_storage_latency/README.md):

| July topology on SeaweedFS SSD       | Version | Contents read | Contents write | Tiny push |
| ------------------------------------ | ------: | ------------: | -------------: | --------: |
| Forgejo, two replicas sharing RWX    |   0.349 |         0.499 |          3.356 |     1.630 |
| GitLab/Praefect, three Gitaly copies |   0.044 |         0.099 |          0.885 |     1.155 |

The [October HDD canary](../../debug/piraeus_migration/benchmarks/README.md) measured
single-writer Forgejo at `0.752 s` for contents writes / `1.140 s` for pushes on local
storage and `0.840 s` / `1.130 s` on two-copy Piraeus. That canary did not test failover.

Keep these historical rows separate from the new runs. Repeat balanced runs of both
suspended benchmark arms and report sample counts, errors, median, p95, client/app image
digests, placement and storage topology. The new comparison measures deployable product
topologies: shared RWX Forgejo versus Gitaly replication over independent local volumes.
It does not isolate application code from storage architecture. Record idle and loaded
resource use, clone/fetch behavior and observed recovery alongside request latency.

## OpenTofu controller handoff

The Crossplane Workspace uses the existing `gitlab_spike` PostgreSQL schema
and `default` workspace identity. The migration staged a suspended Terraform CR,
then ran the Workspace in observe-only mode before enabling writes. Suspension
does not stop an already-started Terraform run; never run both controllers at
once. Preserve the state and confirm the old runner has exited before handoff.

After activation, verify the Workspace is Synced and Ready, inspect its plan
and reconciliation logs, and check the GitLab project, Flux source, runner,
webhook and benchmark credentials without exposing their values. Keep the
Terraform CR's resource-destruction setting disabled and preserve state. For
rollback, pause the Workspace and confirm it is idle before restoring the old
Terraform CR and its source artifact, then resuming the CR. Do not remove state or credentials to force reconciliation.
