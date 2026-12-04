#!/usr/bin/env bash
set -euo pipefail

mode=$1
mount=$2
min_bytes=$3
case "$mode" in
  wait | pressured) ;;
  *) exit 2 ;;
esac
[[ "$min_bytes" =~ ^[0-9]+$ ]] || exit 2

while true; do
  available=$(df --block-size=1 --output=avail -- "$mount" | tail -n 1)
  if [[ ! "$available" =~ ^[[:space:]]*[0-9]+$ ]]; then
    echo "Could not measure available bytes on $mount" >&2
    exit 2
  fi
  if ((available >= min_bytes)); then
    [[ "$mode" == wait ]] && exit 0
    exit 1
  fi
  if [[ "$mode" == pressured ]]; then
    echo "$mount has $available bytes available, below the $min_bytes-byte action budget; draining executor"
    exit 0
  fi
  sleep 15
done
