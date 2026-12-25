#!/usr/bin/env bash
set -euo pipefail

# The manifest is trusted, declarative host configuration. llama.cpp owns HTTP,
# retries, and resumable temporary downloads; this adapter enforces our digests
# and skips the downloader entirely for offline cache hits.
manifest=$1
model_store=$2
inbox="$model_store/import"
install -d -m 0700 "$inbox"
install -d "$model_store/blobs" "$model_store/.staging"

# Include nanosecond ctime so restoring mtime after a write still invalidates the check.
blob_metadata() {
  [[ -f $1 && ! -L $1 ]] && stat --format='%s:%d:%i:%.9Y:%.9Z' -- "$1"
}

remember_verified() {
  local stamp=$1 metadata=$2
  # A missing stamp only costs a rehash on the next run.
  if ! printf '%s\n' "$metadata" >"$stamp.tmp" || ! mv -T -- "$stamp.tmp" "$stamp"; then
    echo "Could not save verification: $stamp" >&2
  fi
}

verify_artifact() {
  local file=$1 digest=$2 size=$3 stamp=${4:-} before
  before=$(blob_metadata "$file") || return 1
  [[ $before == "$size:"* ]] || return 1
  # Only published blobs can reuse verification. Always hash staging inputs.
  if [[ -n $stamp && -f $stamp && ! -L $stamp && $(<"$stamp") == "$before" ]]; then
    return 0
  fi
  echo "Verifying SHA-256: $file" >&2
  echo "$digest  $file" | sha256sum --check --status || return 1
  [[ $(blob_metadata "$file") == "$before" ]] || return 1
  if [[ -n $stamp ]]; then
    remember_verified "$stamp" "$before"
  else
    # Rename changes ctime. Return the fields that must survive publication.
    echo "${before%:*}"
  fi
}

# Called in an if condition, so Bash disables errexit inside this function.
# Propagate each error explicitly and let the caller finish the manifest.
provision_artifact() {
  local artifact_id=$1 digest=$2 size=$3 source=$4 staged
  local destination="$model_store/blobs/sha256-$digest"
  local stamp="$model_store/.staging/$digest.verified" verified metadata
  echo "Checking $artifact_id ($size bytes)"
  if [[ -e $destination || -L $destination ]]; then
    # Fail closed, preserving corrupt cache objects for inspection.
    if ! verify_artifact "$destination" "$digest" "$size" "$stamp"; then
      echo "Invalid cached blob: $destination" >&2
      return 1
    fi
    echo "Ready: $artifact_id (cached)"
    return 0
  fi

  if [[ $source != *://* ]]; then
    staged="$inbox/$source"
    if ! verified=$(verify_artifact "$staged" "$digest" "$size"); then
      echo "missing or invalid pinned local GGUF for $artifact_id: $staged" >&2
      return 1
    fi
  else
    staged="$model_store/.staging/$digest.partial"
    if ! verified=$(verify_artifact "$staged" "$digest" "$size"); then
      rm -f -- "$staged" || return 1
      echo "Downloading $artifact_id ($size bytes)"
      llama download --model-url "$source" --model "$staged" || return 1
      if ! verified=$(verify_artifact "$staged" "$digest" "$size"); then
        rm -f -- "$staged"
        echo "artifact failed pinned SHA-256/size verification: $artifact_id" >&2
        return 1
      fi
    fi
  fi
  mv --no-target-directory -- "$staged" "$destination" || return 1
  metadata=$(blob_metadata "$destination") || return 1
  [[ ${metadata%:*} == "$verified" ]] || return 1
  remember_verified "$stamp" "$metadata"
  echo "Ready: $artifact_id"
}

failed=0
artifacts=$(jq -er '.artifacts | to_entries[] | [.key, .value.sha256, (.value.size_bytes | tostring), (.value.local_file // .value.url)] | @tsv' "$manifest")
while IFS=$'\t' read -r artifact_id digest size source; do
  if ! provision_artifact "$artifact_id" "$digest" "$size" "$source"; then
    echo "Failed: $artifact_id" >&2
    failed=1
  fi
done <<<"$artifacts"
exit "$failed"
