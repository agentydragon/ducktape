#!/bin/bash
# Throwaway CI probe (PR #20838, never merged): times each Bazel command bazel-diff runs.
A=/home/buildbuddy/workspace/artifacts/command-0; mkdir -p "$A"
extra=()
for a in "$@"; do [ "$a" = mod ] && { n=$(date +%s%N); extra=("--profile=$A/mod-$n.profile.gz"); break; }; done
s=$(date +%s.%N); bazel "$@" "${extra[@]}"; rc=$?; e=$(date +%s.%N)
line="PROBE_BAZEL start=$(date -d @${s%.*} +%T) dur=$(awk "BEGIN{printf \"%.2f\", $e - $s}") rc=$rc args=$(echo "$*" | cut -c1-120)"
echo "$line" >&2; echo "$line" >> "$A/bazel-commands.log"
exit $rc
