# Guarded Sampler journal maintenance

Staging has a [hold on protection and journal deletion](../../plans/task_dag.md#sampler_journal_prune_trial--test-one-protected-prefix).
Backups are disabled and deleted. Do not re-enable them. Preview is read-only. Rendering a Job
writes YAML locally and never starts a scan. No serving process or Flux resource schedules this Job.

## Reclaim selected Sampler journal ranges

Follow the [Sampler procedure](../../sampler/README.md#preview-and-reclaim-multiple-journal-pages)
for scope, proof and approval. Use a reviewed Kubernetes context and a private scratch directory.

```bash
staging_kubectl() {
  kubectl --context "$context" -n agentplane-staging "$@"
}
staging_kubectl rollout status deployment/central-sampler
sampler_image=$(staging_kubectl get deployment central-sampler -o jsonpath='{.spec.template.spec.containers[0].image}')
bb run //agentplane/journal/maintenance/ops -- render-journal \
  --sampler-image "$sampler_image" --all --dry-run > "$workdir/preview.yaml"
cat "$workdir/preview.yaml"
```

Preview all Sessions with `--all` or specify repeated `--session UUID` values. Preview uses
History's database login in read-only transactions. Only explicit, distinct `--range=UUID:after:through` values
are valid with `--apply`. Apply uses workload mTLS for History protection and verification,
without direct History SQL access. The minimum local tail is 4,096 entries.

The fixed Job name `http-body-prune` excludes overlapping runs with the pinned historical
[HTTP cleanup](../../debug/storage/2026_12_19_cleanup.md#http-body-cleanup).
Keep the existing monitor role, Secret and network policy while the journal guard uses them.
Verify that no previous Job or orphaned Pod remains. Check the deployed image, scope, current
[disk inventory](metrics.go) and guard thresholds before launching a reviewed preview.

For a reviewed preview, create the rendered Job in `agentplane-staging`. Inspect the
`monitor` and `sampler` logs for the current Job UID.

The monitor alone receives the `http_body_monitor` login. It reads replication and archive
statistics from the primary and disk samples from Mimir every five seconds. The guard pauses
between batches on missing, stale or unsafe measurements. Disk readings may be up to 75 seconds
old at collection and a published round may be up to 30 seconds old. The default archive floor
is 8 GiB plus an 80 GiB reserve on each disk and backing pool. This cannot guarantee a backup.

Use `--bytes-per-second` to change the default 1 MiB/s rate. The 48-hour deadline includes
pauses. To pause manually, create `/control/pause` in the control container and remove it to
resume. An in-flight transaction may finish. There are no automatic retries. Save the Job UID,
summary, skips and logs before removing a Job. Check that the Pod with that controller UID has
also stopped. After a primary change, review fresh measurements and render a new preview.
