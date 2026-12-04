#!/usr/bin/env bash
set -euo pipefail
export LC_ALL=C

work_dir=$1
output_dir=$2
work_device=$(stat --format=%d -- "$work_dir")
# A workspace hardlink to a cached input belongs to the file cache. GNU du
# remembers hardlinks across operands of a single invocation.
stores=(filecache docker containerd k3s remotebuilds)
paths=()
declare -A sizes
for store in "${stores[@]}"; do
  path="$work_dir/$store"
  sizes[$store]=0
  if [[ -e "$path" || -L "$path" ]]; then
    if [[ ! -d "$path" || -L "$path" ]] || [[ $(stat --format=%d -- "$path") != "$work_device" ]]; then
      printf 'Expected a store directory on the work filesystem: %s\n' "$path" >&2
      exit 1
    fi
    paths+=("$path")
  fi
done

scan_file=$(mktemp "$output_dir/.store-scan.XXXXXX")
metrics_file=$(mktemp "$output_dir/.store-metrics.XXXXXX")
trap 'rm -f -- "$scan_file" "$metrics_file"' EXIT
if ((${#paths[@]})); then
  du --summarize --one-file-system --block-size=1 --null -- "${paths[@]}" >"$scan_file"
  while IFS=$'\t' read -r -d '' bytes path; do
    sizes[${path##*/}]=$bytes
  done <"$scan_file"
fi

{
  printf '# HELP buildbuddy_kvm_worker_store_allocated_bytes Filesystem blocks assigned to a top-level BuildBuddy work store.\n'
  printf '# TYPE buildbuddy_kvm_worker_store_allocated_bytes gauge\n'
  for store in "${stores[@]}"; do
    printf 'buildbuddy_kvm_worker_store_allocated_bytes{store="%s"} %s\n' "$store" "${sizes[$store]}"
  done
} >"$metrics_file"
chmod 0644 "$metrics_file"
mv -T -- "$metrics_file" "$output_dir/buildbuddy-kvm-work-stores.prom"
