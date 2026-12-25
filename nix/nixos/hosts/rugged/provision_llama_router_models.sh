#!/usr/bin/env bash
set -euo pipefail

# The manifest is trusted, declarative host configuration. llama.cpp owns HTTP,
# retries, and resumable temporary downloads; this adapter enforces our digests
# and skips the downloader entirely for offline cache hits.
manifest=$1
model_store=$2
inbox="$model_store/import"
install -d -m 0700 "$inbox"

# Only the one-time migration reads an external directory. Never publish
# files owned by another user or replace a manually staged checkpoint.
if [[ ${3:-} == --stage-from ]]; then
  files=$(jq -er '.artifacts[] | select(.local_file) | [.local_file, .sha256, .size_bytes] | @tsv' "$manifest")
  while IFS=$'\t' read -r name digest size; do
    source="$4/$name"
    if [[ -e $model_store/blobs/sha256-$digest || -e $inbox/$name ]]; then
      continue
    fi
    if [[ ! -f $source || -L $source || $(stat --format=%s -- "$source") != "$size" ]]; then
      echo "Skipping missing or invalid migration source: $name" >&2
      continue
    fi
    cp --reflink=auto -T -- "$source" "$inbox/$name.partial"
    mv -T -- "$inbox/$name.partial" "$inbox/$name"
  done <<<"$files"
  exit 0
fi

install -d "$model_store/blobs" "$model_store/.staging"

verify_artifact() {
  local file=$1 digest=$2 size=$3
  [[ -f $file && ! -L $file ]] \
    && [[ $(stat --format=%s -- "$file") == "$size" ]] \
    && echo "$digest  $file" | sha256sum --check --status
}

failed=0
artifacts=$(jq -er '.artifacts | to_entries[] | [.key, .value.sha256, (.value.size_bytes | tostring), (.value.local_file // .value.url)] | @tsv' "$manifest")
while IFS=$'\t' read -r artifact_id digest size source; do
  echo "Checking $artifact_id ($size bytes)"
  destination="$model_store/blobs/sha256-$digest"
  if [[ -e $destination || -L $destination ]]; then
    # Fail closed, preserving corrupt cache objects for inspection.
    verify_artifact "$destination" "$digest" "$size"
    echo "Ready: $artifact_id (cached)"
    continue
  fi

  if [[ $source != *://* ]]; then
    staged="$inbox/$source"
    if ! verify_artifact "$staged" "$digest" "$size"; then
      echo "missing or invalid pinned local GGUF for $artifact_id: $staged" >&2
      failed=1
      continue
    fi
  else
    staged="$model_store/.staging/$digest.partial"
    if ! verify_artifact "$staged" "$digest" "$size"; then
      rm -f -- "$staged"
      echo "Downloading $artifact_id ($size bytes)"
      llama download --model-url "$source" --model "$staged"
      if ! verify_artifact "$staged" "$digest" "$size"; then
        rm -f -- "$staged"
        echo "artifact failed pinned SHA-256/size verification: $artifact_id" >&2
        exit 1
      fi
    fi
  fi
  mv --no-target-directory -- "$staged" "$destination"
  echo "Ready: $artifact_id"
done <<<"$artifacts"
exit "$failed"
