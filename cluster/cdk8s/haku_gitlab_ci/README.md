# haku-gitlab-ci — GitLab Runner for `haku/haku-state`

The GitLab counterpart of [haku-ci](../haku_ci/README.md). It runs the jobs in haku-state's
`.gitlab-ci.yml` entirely in-cluster, never on BuildBuddy or external CI. Forgejo stays
authoritative and haku-ci keeps running until the cutover in the
[migration plan](../../docs/plans/forgejo_to_gitlab_migration.md).

## Trust model

The jobs are Haku-authored, so they get haku-ci's containment:

- **Own namespace.** Haku has no RBAC in `haku-gitlab-ci`, only the generated log-read grant.
- **Egress fence.** DNS and in-cluster ports only (GitLab workhorse, Forgejo, oci-cache, the
  public Gateway names). Public hosts are reachable only through haku-ci's `haku-ci-egress` relay,
  as the same Identity and `haku-ci-build-fetch` PolicySet (`agentplane/actions_staging_policies.py`).
- **Per-job isolation.** The Kubernetes executor starts a fresh Pod per job and deletes it afterwards.
- **No privilege.** Unlike haku-ci there is no dind: no container is privileged, all run as UID 1000
  with every capability dropped, and the namespace enforces Pod Security `baseline`.
- **No job service-account token.** Jobs run as `haku-gitlab-job` without a token. Only the
  manager (`haku-gitlab-runner`) has a Role and reaches the API server.
- **Project-scoped runner.** `tf/gitops/gitlab` registers a locked runner on `haku/haku-state`
  alone, tagged `haku-ci`. The project has instance and group runners disabled, and pipelines
  accept no caller-supplied variables.
- **No scale-down deletion.** No autoscaler: one manager starts up to four job Pods and owns them.
  Its `preStop` sends SIGQUIT, so a rollout, eviction or drain lets running jobs finish
  (`terminationGracePeriodSeconds`: job timeout plus ten minutes). Job Pods are bare Pods, which
  `kubectl drain` refuses to delete without `--force`.
- **Credentials.** Every job mounts `haku-forgejo-git` (haku's Forgejo login, as haku-state's
  Forgejo workflows receive it) at `$HAKU_FORGEJO_CREDENTIALS`, for pushes to `haku/*` in the Forgejo
  registry. GitLab itself holds no job credential besides its own job token.

**Deviation from haku-ci:** the interception CA is only mounted at `/egress-proxy-ca`, with the
usual CA variables pointing at it, not overlaid on the system bundle. The runner cannot mount one
ConfigMap twice.

## Placement

The manager runs in `hil-ovh`. Job Pods prefer `hil-ovh` (node affinity, weight 100): each job
clones the ~300 MB haku-state pack from GitLab and pushes images to the registry, both in `hil-ovh`.
On 2026-12-12 a depth-1 clone ran at ~12 MB/s from an `hil-ovh` node and ~2 MB/s from the roaming
laptop `rugged`. Home and roaming nodes, which jobs tolerate as on haku-ci, are overflow for when
`hil-ovh` can't place a job. Control planes stay excluded by their taint.
