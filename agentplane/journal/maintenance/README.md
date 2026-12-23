# Guarded Sampler journal maintenance

Staging has a [hold on protection and journal deletion](../../plans/task_dag.md#sampler_journal_retention_design--decide-how-much-exported-history-sampler-keeps).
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
the read-only History credential. Only explicit, distinct `--range=UUID:after:through` values
are valid with `--apply`. Apply uses workload mTLS for History protection and verification,
without direct History SQL access. The minimum local tail is 4,096 entries.

The fixed Job name `http-body-prune` excludes overlapping runs with the pinned historical
[HTTP cleanup](../../plans/storage_representations.md#complete-the-historical-http-body-migration).
Keep the existing monitor role, Secret and network policy while the journal guard uses them.
Verify that no previous Job or orphaned Pod remains. Check the deployed image, scope, current
[disk inventory](metrics.go) and guard thresholds before launching a reviewed preview.

```bash
staging_kubectl create -f "$workdir/preview.yaml"
staging_kubectl get pods -l batch.kubernetes.io/job-name=http-body-prune
staging_kubectl logs job/http-body-prune -c monitor
staging_kubectl logs job/http-body-prune -c sampler
staging_kubectl get job http-body-prune -o yaml
```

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

## Empty stored Code Mode host frames

`prune-code-mode-frames` empties the payload of every `javascript` boundary record, the frames
[`journal_code_mode_frames`](../../sampler/README.md#code-mode-host-frames) records. Each entry
keeps its cursor and every other field, so source links, export and journal proof digests stay
valid. Backups are disabled, so an applied rewrite cannot be undone.

Run it only after a `central-sampler` image with the setting is live and no other `http-body-prune`
Job exists. Run the Sampler pass first. Export resumes from the cursor History announces, so an
entry that reaches History after the Sampler pass arrives already empty. The History pass then
finds every remaining copy.

```bash
history_image=$(staging_kubectl get deployment history-service -o jsonpath='{.spec.template.spec.containers[0].image}')
bb run //agentplane/journal/maintenance/ops -- render-code-mode-frames \
  --sampler-image "$sampler_image" --all --dry-run > "$workdir/sampler-preview.yaml"
bb run //agentplane/journal/maintenance/ops -- render-code-mode-frames \
  --sampler-image "$sampler_image" --history-image "$history_image" --all --dry-run > "$workdir/history-preview.yaml"
```

Run each preview as above, one Job at a time. The worker container is `sampler` or `history`.
Each Session logs its frame count and byte estimate. Review failures and skips, then render
the same commands with `--apply` instead of `--dry-run`: Sampler first, History after the
Sampler Job has stopped. A second dry run of each should find no frames. The monitor always
uses the Sampler image. The History pass reads the `history-service-config` ConfigMap and the
History database credential.
