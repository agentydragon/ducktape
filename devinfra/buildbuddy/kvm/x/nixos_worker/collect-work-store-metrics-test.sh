#!/usr/bin/env bash
set -euo pipefail

collector=$(rlocation "$1")
work="$TEST_TMPDIR/work disk"
metrics="$TEST_TMPDIR/metrics"
mkdir -p "$metrics" "$work"/{filecache,docker,k3s,remotebuilds}
dd if=/dev/zero of="$work/filecache/cached" bs=4096 count=16 status=none
ln "$work/filecache/cached" "$work/remotebuilds/cache-link"
dd if=/dev/zero of="$work/docker/layer" bs=4096 count=8 status=none
ln "$work/docker/layer" "$work/docker/shared-layer-link"
truncate -s 1G "$work/docker/sparse"
printf 'action output\n' >"$work/remotebuilds/output"
printf 'retained state\n' >"$work/k3s/state"

allocated_bytes() {
  local blocks
  blocks=$(stat --format=%b -- "$@" | paste -sd+)
  printf '%s\n' "$((512 * (blocks)))"
}

bash "$collector" "$work" "$metrics"
file="$metrics/buildbuddy-kvm-work-stores.prom"
diff -u <(
  printf '# HELP buildbuddy_kvm_worker_store_allocated_bytes Filesystem blocks assigned to a top-level BuildBuddy work store.\n'
  printf '# TYPE buildbuddy_kvm_worker_store_allocated_bytes gauge\n'
  printf 'buildbuddy_kvm_worker_store_allocated_bytes{store="filecache"} %s\n' "$(allocated_bytes "$work/filecache" "$work/filecache/cached")"
  printf 'buildbuddy_kvm_worker_store_allocated_bytes{store="docker"} %s\n' "$(allocated_bytes "$work/docker" "$work/docker/layer")"
  printf 'buildbuddy_kvm_worker_store_allocated_bytes{store="containerd"} 0\n'
  printf 'buildbuddy_kvm_worker_store_allocated_bytes{store="k3s"} %s\n' "$(allocated_bytes "$work/k3s" "$work/k3s/state")"
  printf 'buildbuddy_kvm_worker_store_allocated_bytes{store="remotebuilds"} %s\n' "$(allocated_bytes "$work/remotebuilds" "$work/remotebuilds/output")"
) "$file"
test "$(stat --format=%a "$file")" = 644

# Preserve the last complete sample if a store is invalid.
cp "$file" "$TEST_TMPDIR/previous"
ln -s "$work/docker" "$work/containerd"
if bash "$collector" "$work" "$metrics"; then
  echo 'collector unexpectedly accepted a symlinked store' >&2
  exit 1
fi
cmp "$TEST_TMPDIR/previous" "$file"
