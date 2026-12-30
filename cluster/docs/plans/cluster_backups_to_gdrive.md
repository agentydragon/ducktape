# Offsite cluster backups on Google Drive

**Proposed** for the operator's 2 TB Google One account. Start with one
Grocy config PVC, then cover both households and other small app configs.
Exclude large media. Keep local recovery independent of Google availability.

```text
consistent app export → VolSync Restic → SeaweedFS S3 → rclone copy → Drive
```

Replicate the [complete Restic repository](https://restic.readthedocs.io/en/stable/100_references.html),
including encrypted packs, keys, config, indexes and snapshots. Keep the passphrase separate. Require a restore
point that survives [an empty source](../plan.md#next-actions), pruning
and loss of the cluster.

## Prepare one application

- Keep [Grocy's `rsyncTLS` copy](../../cdk8s/grocy/app.py) during the trial.
  A direct copy of live SQLite can capture inconsistent writes. Stage a
  [consistent export](https://sqlite.org/backup.html) with the matching
  config or quiesce writes for the copy. [Home Assistant](../../cdk8s/home_assistant/app.py)
  similarly relies on app backups within the copied volume.
- Reuse [`ResticBackup`](../../cdk8s/restic_backup.py) for retention,
  mover policy, repository Secret and egress. Stagger sources in their
  PVC namespaces. Check access, scheduling and volume attachment.
  Choose a shared bucket with app prefixes (original preference) or
  per-app buckets for isolation. Check prefix support and writer scope
  before sharing. Prefer a separate read/list-only S3 identity for export.
- Generate a distinct `RESTIC_PASSWORD` per repository. Keep it in
  [SOPS](../secrets.md) and verify recovery without the cluster. The
  copy job needs neither the password nor Grocy credentials.

## Establish Drive access

- Add a dedicated [Airlock provider](../../cdk8s/airlock/app.py) for
  [`drive.file`](https://developers.google.com/workspace/drive/api/guides/api-specific-auth).
  Leave `google` and `google-write` grants unchanged. Confirm the operator
  account, quota, registered [callback](../../../airlock/oauth/routes.py)
  and consent before relying on unattended refresh.
- Check client choice and `_provider_client_credentials`. The shared Google
  client is documented as Testing. Verify live status. Under external
  Testing, [refresh tokens for this scope expire after seven days](https://developers.google.com/identity/protocols/oauth2#expiration).
  Prove the recovery client can find and read the files after reauthorization.
- Keep [Airlock](../../../airlock/oauth/refresh.py) as sole refresher. Mount
  only the [access Secret](../../../airlock/oauth/provider.py) for Drive
  in the proposed `airlock` CronJob. Map `expires_at` to rclone's `expiry`.
  Bound runs by remaining lifetime and retry with fresh access after expiry.
  Alert on revocation, refresh failure, missed copies and stale recovery points.

## Preserve an independent restore point

- Copy only after backup success. Coordinate with writers and pruning
  throughout the copy. A fixed delay cannot guarantee a consistent set.
- Define recoverable generations and retention before enabling deletion.
  [`rclone sync`](https://rclone.org/commands/rclone_sync/) can propagate
  deletions. [`copy`](https://rclone.org/commands/rclone_copy/) leaves
  extra files but can still overwrite objects. Keep the previous verified
  generation until its successor passes. Budget for overlap and test
  interruption, an empty source and a full destination.
- Drill local restore from S3, then simulate loss of S3 and Airlock.
  Recover the chosen Drive generation to an empty repository in isolation.
  Run [`restic check --read-data`](https://restic.readthedocs.io/en/stable/045_working_with_repos.html),
  restore a specific snapshot to a fresh PVC and verify application data
  from before the simulated loss. Record snapshot, validation results,
  elapsed time and gaps without logging private payloads. Decide per
  household whether to retire `rsyncTLS` only after both paths work.

## Separate decisions

- [Tana and Grocy MCP OAuth state](../../cdk8s/mcp_oauth_state.py) shares
  `mcp-oauth-state-db`. Use the [CNPG plan](../plan.md#cnpg-backup-strategy)
  for offsite protection of a [base backup and matching WAL](../../cdk8s/cnpg/backup.py).
  Include the other databases in the access review and restore drill.
- If Drive access or retention proves impractical, compare B2 and R2 as
  offsite object stores against the same recovery criteria.
