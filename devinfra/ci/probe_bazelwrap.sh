#!/bin/bash
# Throwaway CI probe (PR #20832, never merged): times each Bazel command bazel-diff runs.
s=$(date +%s.%N); bazel "$@"; rc=$?; e=$(date +%s.%N)
echo "PROBE_BAZEL start=$(date -d @${s%.*} +%T) dur=$(awk "BEGIN{printf \"%.2f\", $e - $s}") rc=$rc args=$(echo "$*" | cut -c1-120)" >&2
exit $rc
