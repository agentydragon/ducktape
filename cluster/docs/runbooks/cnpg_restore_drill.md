# CNPG restore drill

Prove a Cluster's barman-cloud backups restore: recover a throwaway Cluster from the source's
ObjectStore (latest base backup + all archived WAL), compare it with the source, delete it.
Manifest: `restore_drill.restore_drill` (<../../cdk8s/cnpg/restore_drill.py>). Backups
themselves: `backup.CnpgBackup` (<../../cdk8s/cnpg/backup.py>).

The drill lives in the source's namespace (the plugin resolves `barmanObjectName` there), outside
Flux, declares no WAL archiver (never writes the source's archive), and uses
`piraeus-ssd-local-delete`, so deletion frees its disk. Needs an identity that can create and
delete `clusters.postgresql.cnpg.io` and exec into Pods in that namespace; `haku` cannot.

Example source: `ntfy/ntfy-db` (2Gi, database and owner `ntfy`). Any `CnpgBackup` source works;
take `--database`/`--owner` from its `same_owner_initdb`/`initdb`, `--size` from its `size`.
The source must run `cluster.POSTGRES_IMAGE`'s PostgreSQL major.

## 1. Preconditions

```bash
NS=ntfy SRC=ntfy-db DRILL=ntfy-db-restore-drill SCRATCH=$(mktemp -d)
kubectl get backups.postgresql.cnpg.io -n $NS --sort-by=.metadata.creationTimestamp | tail -3
kubectl get cluster $SRC -n $NS -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.message}{"\n"}{end}'
```

Need a recent `completed` Backup and `ContinuousArchiving=True`.

## 2. Render and apply

```bash
bb run //cluster/cdk8s/cnpg:restore_drill_bin -- \
  --namespace $NS --source $SRC --database ntfy --owner ntfy --size 2Gi > "$SCRATCH/drill.yaml"
kubectl apply -f "$SCRATCH/drill.yaml"
```

## 3. Wait for recovery

```bash
kubectl get pods -n $NS -l cnpg.io/cluster=$DRILL -w   # $DRILL-1-full-recovery Job, then $DRILL-1
kubectl wait cluster/$DRILL -n $NS --for=condition=Ready --timeout=30m
```

Record the time from apply to Ready: that is the restore time for this size. A failing
`full-recovery` Job's `plugin-barman-cloud` and `full-recovery` container logs name the cause.

## 4. Compare with the source

Exact row counts of every `public` table, on both:

```bash
Q="select table_name, (xpath('/row/c/text()', query_to_xml(format('select count(*) as c from %I.%I',
  table_schema, table_name), false, true, '')))[1]::text::bigint
  from information_schema.tables where table_schema = 'public' and table_type = 'BASE TABLE' order by 1"
for c in $SRC $DRILL; do
  kubectl exec -n $NS "$(kubectl get pod -n $NS -l cnpg.io/cluster=$c,cnpg.io/instanceRole=primary -o name)" \
    -c postgres -- psql -d ntfy -Atc "$Q" > "$SCRATCH/$c.counts"
done
diff "$SCRATCH/$SRC.counts" "$SCRATCH/$DRILL.counts"
```

Same tables expected. Counts may lag the source by writes after the last archived WAL segment
(CNPG switches segments at least every `archive_timeout`, 5 min by default); a missing table, an
empty restore of a non-empty source, or a large gap is a failed drill.

## 5. Delete

```bash
kubectl delete cluster $DRILL -n $NS
kubectl get pvc,secret,svc,job -n $NS -l cnpg.io/cluster=$DRILL   # expect none
```

Owner references remove the Pods, PVC, Services and generated Secrets; the PV goes with the PVC.
Report the outcome, the backup it restored from and the restore time on the tracking issue or PR.

## Not yet periodic

A scheduled version needs a CronJob identity allowed to create/delete only `*-restore-drill`
Clusters (RBAC cannot restrict `create` by name, so a dedicated namespace with its own
ObjectStore pointing at the source bucket read-only), an image with `kubectl` and `psql`, a
NetworkPolicy to the API server, and a success metric with an alert on staleness.
