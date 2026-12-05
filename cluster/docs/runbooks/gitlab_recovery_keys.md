# GitLab recovery keys

The GitLab Helm chart creates `gitlab/gitlab-rails-secret` (Rails encryption and signing keys) and
`gitlab/gitlab-gitlab-shell-host-keys` (SSH host identity). Database and Toolbox backups omit both Secrets.
Keep their versioned SOPS ciphertext in Ducktape on GitHub, separate from the archives in SeaweedFS.
The age recipients in the `secrets/gitlab-recovery.sops.json` rule are operator identities.
Flux leaves this recovery file outside its applied paths.

## Capture and verify

From the Ducktape devshell, verify the kubectl context selects production GitLab.
After initial installation and before importing real repositories, run:

```bash
cluster/scripts/gitlab_recovery_keys.sh capture
```

The script reads only the two named Secrets, strips all Kubernetes metadata and verifies that its
ciphertext decrypts to the exact live data before replacing the escrow file. Commit only
`secrets/gitlab-recovery.sops.json` and push through the normal GitHub PR workflow. Record its Git
revision alongside the GitLab version and backup ID. From the merged revision, use an operator
recovery identity to run:

```bash
cluster/scripts/gitlab_recovery_keys.sh verify
```

Verify after a Helm upgrade or key rotation. Capture and publish a new revision when the keys
change. An archive from before a rotation can require an older escrow revision.

## Recover into a replacement namespace

Check out the escrow revision that matches the archive. With the replacement `gitlab` namespace
present and the GitLab HelmRelease suspended before its first install, run:

```bash
kubectl config current-context
cluster/scripts/gitlab_recovery_keys.sh restore
```

The script preflights both Secrets, creates missing ones and compares their bytes with the escrow.
It stops on a conflicting existing identity. A retry can complete an interrupted creation.
Resume installation after both Secrets match, then follow the
[GitLab chart restore procedure](https://docs.gitlab.com/charts/backup-restore/restore/).
