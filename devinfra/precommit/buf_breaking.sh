#!/usr/bin/env bash
# `buf breaking` (WIRE_JSON) for Agentplane settings protos and the messages they import.
# Settings files are YAML/JSON keyed by field name, so a field renamed or removed without
# `reserved` (number and name) breaks deployed config.
# Compares the working tree with the `BUF_BREAKING_AGAINST` revision (default `HEAD`; CI passes the PR base).
# Runs as `agentplane-buf-breaking` (nix/packages/agentplane-buf-breaking.nix), which sets `BUF_DEPS` and the
# `*_VERSION` variables.
set -euo pipefail

# The Nix-pinned imported protos must match what Bazel builds against.
for dep in "protovalidate:$PROTOVALIDATE_VERSION" "googleapis:$GOOGLEAPIS_VERSION"; do
  name="${dep%%:*}"
  pinned="${dep#*:}"
  bazel="$(grep -oP "^bazel_dep\(name = \"$name\", version = \"\K[^\"]+" MODULE.bazel)"
  if [[ "$bazel" != "$pinned" ]]; then
    echo "MODULE.bazel has $name $bazel but nix/packages/agentplane-buf-breaking.nix pins $pinned; update the Nix pin." >&2
    exit 1
  fi
done

# Builds each side in a temporary workspace (buf.yaml, the proto tree, links to the Nix-pinned deps), so the
# checkout is never touched and a killed run leaves nothing in it.
workspace() {
  cp buf.yaml "$1/"
  mkdir "$1/.buf-deps"
  ln -s "$BUF_DEPS/protovalidate" "$1/.buf-deps/protovalidate"
  ln -s "$BUF_DEPS/googleapis" "$1/.buf-deps/googleapis"
  # An image, not a directory: buf maps `--path` onto a directory `--against` and rejects it.
  buf build "$1" -o "$1.binpb"
}

against="${BUF_BREAKING_AGAINST:-HEAD}"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT

mkdir "$scratch/head" "$scratch/base"
ln -s "$PWD/agentplane" "$scratch/head/agentplane"
workspace "$scratch/head"
git archive "$against" agentplane | tar -x -C "$scratch/base"
# The base uses the current buf.yaml: it may predate it.
workspace "$scratch/base"

mapfile -t paths < <(git ls-files ':(glob)agentplane/**/config.proto' ':(glob)agentplane/**/public_config.proto')
buf breaking "$scratch/head.binpb" --against "$scratch/base.binpb" "${paths[@]/#/--path=}"
