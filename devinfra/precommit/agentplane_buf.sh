#!/usr/bin/env bash
# `agentplane-buf lint|breaking`: buf checks over the Agentplane protos (root buf.yaml).
#   lint      buf lint, with the rule set in buf.yaml.
#   breaking  buf breaking: the binary rules (WIRE, from buf.yaml) for every proto, and WIRE_JSON for the protos
#             read as JSON by field name and the messages they import. There, a field renamed or removed without
#             `reserved` (number and name) breaks the files and requests written for the other release. Compares
#             the working tree with `BUF_BREAKING_AGAINST` (default `HEAD`; CI passes the PR base).
# Runs as `agentplane-buf` (nix/packages/agentplane-buf.nix), which sets `BUF_DEPS` and the `*_VERSION` variables.
set -euo pipefail

mode="${1:-}"
if [[ "$mode" != lint && "$mode" != breaking ]]; then
  echo "usage: agentplane-buf lint|breaking" >&2
  exit 2
fi

# The Nix-pinned imported protos must match what Bazel builds against.
for dep in "protovalidate:$PROTOVALIDATE_VERSION" "googleapis:$GOOGLEAPIS_VERSION"; do
  name="${dep%%:*}"
  pinned="${dep#*:}"
  bazel="$(grep -oP "^bazel_dep\(name = \"$name\", version = \"\K[^\"]+" MODULE.bazel)"
  if [[ "$bazel" != "$pinned" ]]; then
    echo "MODULE.bazel has $name $bazel but nix/packages/agentplane-buf.nix pins $pinned; update the Nix pin." >&2
    exit 1
  fi
done

# Runs buf in temporary workspaces (buf.yaml, the proto tree, links to the Nix-pinned deps), so the checkout is
# never touched and a killed run leaves nothing in it.
workspace() {
  mkdir "$1"
  cp buf.yaml "$1/"
  mkdir "$1/.buf-deps"
  ln -s "$BUF_DEPS/protovalidate" "$1/.buf-deps/protovalidate"
  ln -s "$BUF_DEPS/googleapis" "$1/.buf-deps/googleapis"
}

scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT
workspace "$scratch/head"
ln -s "$PWD/agentplane" "$scratch/head/agentplane"

if [[ "$mode" == lint ]]; then
  # From inside the workspace, so findings name repository-relative paths.
  (cd "$scratch/head" && buf lint)
  exit
fi

against="${BUF_BREAKING_AGAINST:-HEAD}"
workspace "$scratch/base"
git archive "$against" agentplane | tar -x -C "$scratch/base"
# The base uses the current buf.yaml: it may predate it.
# Images, not directories: buf maps `--path` onto a directory `--against` and rejects it.
buf build "$scratch/head" -o "$scratch/head.binpb"
buf build "$scratch/base" -o "$scratch/base.binpb"

# Both passes run, so one failure doesn't hide the other's findings.
status=0
buf breaking "$scratch/head.binpb" --against "$scratch/base.binpb" || status=$?

# Settings files are YAML keyed by field name.
mapfile -t json_read < <(git ls-files ':(glob)agentplane/**/config.proto' ':(glob)agentplane/**/public_config.proto')
json_read+=(
  # The browser sends the App a SessionSpec as JSON; `agentplane session-dispatcher create --spec` reads one.
  agentplane/proto/session.proto
  # `agentplane notifications subscribe create --request-file` reads a CreateSubscriptionRequest; closing a
  # Session writes the cancelled Sources into its mailbox as JSON.
  agentplane/subscriptions/api/notifications.proto
  # The Crossplane provider fills these from declared resources (cluster/providers/agentplane).
  agentplane/policy/api/resourcev1/policy_types.proto
)
# Same exception as buf.yaml.
json_rules='{"version": "v2", "breaking": {"use": ["WIRE_JSON"], "except": ["FIELD_SAME_ONEOF"]}}'
buf breaking "$scratch/head.binpb" --against "$scratch/base.binpb" --config "$json_rules" "${json_read[@]/#/--path=}" \
  || status=$?
exit "$status"
