#!/bin/sh
# Run in the volume pod. Emit selected Go symbols only, never dump raw stacks.
set -eu
base=http://127.0.0.1:9325
dev=$(df -k /data0 | awk 'END {sub("^/dev/", "", $1); print $1}')
i=0
while [ "$i" -lt "${1:-30}" ]; do
  date -u '+%Y-%m-%dT%H:%M:%SZ'
  awk -v d="$dev" '$3==d {print "disk", $4, $7, $8, $11}' /proc/diskstats
  wget -T 2 -qO- "$base/metrics" | awk '$1=="process_cpu_seconds_total" {print "cpu", $2}'
  wget -T 2 -qO- "$base/debug/pprof/goroutine?debug=2" | awk '
        function emit() {
            if (heartbeat || commit) print (heartbeat ? "sender" : "commit"), state, stack
        }
        /^goroutine / {
            emit()
            state=substr($3, 2); sub(/[^a-zA-Z0-9_.].*$/, "", state)
            stack=""
            heartbeat=commit=0
            count++
            next
        }
        /^[^[:space:]]/ && !/^created by/ {
            fn=$1
            sub(/\([^()]*$/, "", fn)
            sub(/\([^()]*\)$/, "", fn)
            sub(/^.*\//, "", fn)
            if (fn ~ /\.doHeartbeatWithRetry$/) heartbeat=1
            if (fn ~ /\.CommitCompact$/) commit=1
            stack=stack " " fn
        }
        END {emit(); if (!count) exit 1}
    '
  i=$((i + 1))
  if [ "$i" -lt "${1:-30}" ]; then sleep 2; fi
done
