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

link_deps() {
  mkdir -p "$1/.buf-deps"
  ln -sfn "$BUF_DEPS/protovalidate" "$1/.buf-deps/protovalidate"
  ln -sfn "$BUF_DEPS/googleapis" "$1/.buf-deps/googleapis"
}

against="${BUF_BREAKING_AGAINST:-HEAD}"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT

link_deps .
mkdir "$scratch/base"
git archive "$against" agentplane | tar -x -C "$scratch/base"
# Build the base with the current config: it may predate buf.yaml.
cp buf.yaml "$scratch/base/"
link_deps "$scratch/base"
# An image, not a directory: buf maps `--path` onto a directory `--against` and rejects it.
buf build "$scratch/base" -o "$scratch/base.binpb"

mapfile -t paths < <(git ls-files ':(glob)agentplane/**/config.proto' ':(glob)agentplane/**/public_config.proto')
buf breaking --against "$scratch/base.binpb" "${paths[@]/#/--path=}"
