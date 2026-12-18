#!/usr/bin/env bash
# Borg (production settings) against rustic at the same chunk sizes, backing up raw-event windows
# in order into one repository each, as the daily archives do. Prints each repository's size after
# each window, so later rows show deduplication against earlier windows; the numbers behind
# docs/design.md § Alternatives. Hand-run: `nix shell nixpkgs#{borgbackup,rustic} -c
# llm_archive/demo_rustic_vs_borg.sh <scratch> <window-dir>...`.
set -euo pipefail
work=$(realpath "$1")/rustic-vs-borg
shift
rm -rf "$work" && mkdir -p "$work"
borg --version
rustic --version

export BORG_BASE_DIR=$work/borg-home BORG_UNKNOWN_UNENCRYPTED_REPO_ACCESS_IS_OK=yes
borg init --encryption none "$work/borg" >/dev/null

# rustic always encrypts; the password only satisfies it. Chunk sizes match llm_archive/borg.py
# `CHUNKER_PARAMS` (min 1 KiB, average 4 KiB, max 64 KiB); compression matches `zstd,10`.
r=(rustic --no-progress -r "$work/rustic" --password comparison-only --cache-dir "$work/rustic-cache")
"${r[@]}" init --set-chunker rabin --set-chunk-size 4KiB --set-chunk-min-size 1KiB \
  --set-chunk-max-size 64KiB --set-compression 10 >/dev/null 2>&1

raw=0
printf '%-24s %14s %14s %8s %14s %8s\n' window raw-cumulative borg ratio rustic ratio
for dir in "$@"; do
  name=$(basename "$dir")
  raw=$((raw + $(cat "$dir"/* | wc -c)))
  borg create --compression zstd,10 --chunker-params buzhash,10,16,12,4095 "$work/borg::$name" "$dir"
  "${r[@]}" backup "$dir" >/dev/null 2>&1
  borg_bytes=$(du -sb "$work/borg" | cut -f1)
  rustic_bytes=$(du -sb "$work/rustic" | cut -f1)
  printf '%-24s %14d %14d %7.1fx %14d %7.1fx\n' "$name" "$raw" \
    "$borg_bytes" "$(echo "$raw / $borg_bytes" | bc -l)" "$rustic_bytes" "$(echo "$raw / $rustic_bytes" | bc -l)"
done
