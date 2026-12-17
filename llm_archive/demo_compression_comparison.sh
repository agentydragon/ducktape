#!/usr/bin/env bash
# Stored size of one directory of raw events under each candidate archive format; the numbers
# behind docs/design.md. Hand-run: `nix shell nixpkgs#{borgbackup,restic,kopia,zstd} -c
# llm_archive/demo_compression_comparison.sh <dir> <scratch>`. Prints `<format> <bytes> <ratio>`.
set -euo pipefail
src=$(realpath "$1")
work=$(realpath "$2")/compression-comparison
rm -rf "$work" && mkdir -p "$work"
raw=$(cat "$src"/* | wc -c)
row() { printf '%-40s %12d %6.1fx\n' "$1" "$2" "$(echo "$raw / $2" | bc -l)"; }
borg --version
restic version | head -1
kopia --version | head -1
zstd --version
row "raw" "$raw"

perfile=0
for f in "$src"/*; do perfile=$((perfile + $(zstd -9 -q -c "$f" | wc -c))); done
row "zstd -9, per file" "$perfile"
for window in 24 27 31; do
  row "zstd -9 --long=$window, concatenated" "$(cat "$src"/* | zstd -9 --long=$window -T0 -q -c | wc -c)"
done

export BORG_BASE_DIR=$work/borg-home BORG_UNKNOWN_UNENCRYPTED_REPO_ACCESS_IS_OK=yes
# Average chunk targets 2 MiB (Borg's default), 64 KiB, and 4 KiB (production, llm_archive/borg.py).
for chunker in buzhash,19,23,21,4095 buzhash,14,20,16,4095 buzhash,10,16,12,4095; do
  for compression in zstd,10 zstd,19; do
    repo=$work/borg-$chunker-$compression
    borg init --encryption none "$repo" >/dev/null
    borg create --compression "$compression" --chunker-params "$chunker" "$repo::a" "$src"
    row "borg $chunker $compression" "$(du -sb "$repo" | cut -f1)"
  done
done

export RESTIC_PASSWORD=comparison-only
restic init -q -r "$work/restic" --repository-version 2
restic -r "$work/restic" backup -q --compression max "$src" >/dev/null
row "restic --compression max" "$(du -sb "$work/restic" | cut -f1)"

export KOPIA_PASSWORD=comparison-only KOPIA_CHECK_FOR_UPDATES=false
for splitter in DYNAMIC-128K-BUZHASH DYNAMIC-4M-BUZHASH; do
  k=(kopia --config-file "$work/kopia-$splitter.config" --log-dir "$work/kopia-logs")
  "${k[@]}" repository create filesystem --path "$work/kopia-$splitter" \
    --cache-directory "$work/kopia-cache-$splitter" --object-splitter "$splitter" >/dev/null 2>&1
  "${k[@]}" policy set --global --compression zstd-better-compression >/dev/null 2>&1
  "${k[@]}" snapshot create "$src" >/dev/null 2>&1
  row "kopia $splitter zstd-better" "$(du -sb "$work/kopia-$splitter" | cut -f1)"
done
