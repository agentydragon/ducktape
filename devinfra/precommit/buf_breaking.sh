#!/usr/bin/env bash
# `buf breaking` (WIRE_JSON) for Agentplane settings protos and the messages they import.
# Settings files are YAML/JSON keyed by field name, so a field renamed or removed without
# `reserved` (number and name) breaks deployed config.
# Compares the working tree with the `BUF_BREAKING_AGAINST` revision (default `HEAD`; CI passes the PR base).
set -euo pipefail

against="${BUF_BREAKING_AGAINST:-HEAD}"
scratch="$(mktemp -d)"
trap 'rm -rf "$scratch"' EXIT

mkdir "$scratch/base"
git archive "$against" agentplane | tar -x -C "$scratch/base"
# Build the base with the current config: it may predate buf.yaml or its deps.
cp buf.yaml buf.lock "$scratch/base/"
# An image, not a directory: buf maps `--path` onto a directory `--against` and rejects it.
buf build "$scratch/base" -o "$scratch/base.binpb"

mapfile -t paths < <(git ls-files ':(glob)agentplane/**/config.proto' ':(glob)agentplane/**/public_config.proto')
buf breaking --against "$scratch/base.binpb" "${paths[@]/#/--path=}"
