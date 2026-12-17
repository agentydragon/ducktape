#!/bin/bash
# Drops the monthly partitions of `langfuse.events_full` and `langfuse.events_core` that are older
# than the current UTC month minus `RETENTION_MONTHS`. With `DRY_RUN=true` it only lists them.
# Env: CLICKHOUSE_HOST, CLICKHOUSE_PORT, CLICKHOUSE_USER, CLICKHOUSE_PASSWORD, RETENTION_MONTHS, DRY_RUN.
set -euo pipefail

case "$DRY_RUN" in true | false) ;; *)
  echo "DRY_RUN=$DRY_RUN: want true or false" >&2
  exit 1
  ;;
esac
if ! [[ $RETENTION_MONTHS =~ ^[1-9][0-9]*$ ]]; then
  echo "RETENTION_MONTHS=$RETENTION_MONTHS: want a positive integer" >&2
  exit 1
fi

q() { clickhouse-client --host="$CLICKHOUSE_HOST" --port="$CLICKHOUSE_PORT" --query="$1"; }
tables="'events_full', 'events_core'"
parts="FROM system.parts WHERE database = 'langfuse' AND table IN ($tables) AND active"

# Langfuse owns this schema. A missing table or a partition ID that is not `YYYYMM` means it
# changed: fail (the CronJob alerts) rather than silently stop deleting.
found=$(q "SELECT count() FROM system.tables WHERE database = 'langfuse' AND name IN ($tables)")
if [ "$found" != 2 ]; then
  echo "found $found of the 2 tables ($tables) in database langfuse" >&2
  exit 1
fi
unexpected=$(q "SELECT DISTINCT table || ' ' || partition_id $parts AND NOT match(partition_id, '^[0-9]{6}\$')")
if [ -n "$unexpected" ]; then
  echo "partitions not named YYYYMM:" >&2
  echo "$unexpected" >&2
  exit 1
fi

cutoff=$(q "SELECT toYYYYMM(addMonths(toStartOfMonth(now('UTC')), -$RETENTION_MONTHS))")
drops=$(q "SELECT table, partition_id, formatReadableSize(sum(bytes_on_disk)) $parts
	AND toUInt32(partition_id) < $cutoff GROUP BY table, partition_id ORDER BY table, partition_id FORMAT TSV")
echo "dry_run=$DRY_RUN retention_months=$RETENTION_MONTHS: dropping partitions before $cutoff"
[ -n "$drops" ] || exit 0
while IFS=$'\t' read -r table partition size; do
  echo "langfuse.$table partition $partition ($size on this replica)"
  # One shard: a replicated table drops the partition on every replica. Its months outgrow
  # the server's 50 GB `max_partition_size_to_drop` guard, which this deliberate drop lifts.
  [ "$DRY_RUN" = true ] \
    || q "ALTER TABLE langfuse.$table DROP PARTITION ID '$partition' SETTINGS max_partition_size_to_drop = 0"
done <<<"$drops"
