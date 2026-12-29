#!/usr/bin/env bash
# Builds the unreleased bb CLI at buildbuddy master 6f32c5939f41 (includes #14097).
# Usage: build_bb.sh <buildbuddy-src-dir> <output-path>
set -euo pipefail

src=$1
out=$2

expected_sha=6f32c5939f415457fdbb7edbe5523a831e38eac3
actual_sha=$(git -C "$src" rev-parse HEAD)
if [[ "$actual_sha" != "$expected_sha" ]]; then
  echo "source at $actual_sha, expected $expected_sha" >&2
  exit 1
fi

# Emit every STABLE_ key a genrule consumes (cli/version and server/version
# BUILDs). server/version's genrules run under set -e -o pipefail without a
# grep fallback, so a missing key fails the build rather than defaulting.
status_script=$(mktemp)
cat >"$status_script" <<STATUS
#!/usr/bin/env bash
echo "STABLE_CLI_VERSION_TAG 5.0.518-6f32c59"
echo "STABLE_VERSION_TAG 5.0.518-6f32c59"
echo "STABLE_COMMIT_SHA $expected_sha"
STATUS
chmod +x "$status_script"

# --config=static is //platforms:linux_x86_64_musl, so the output is fully static.
(cd "$src" && bazelisk build \
  --workspace_status_command="$status_script" \
  --stamp \
  --compilation_mode=opt \
  --strip=always \
  --config=static \
  //cli/cmd/bb)

install -m 0755 "$src/bazel-bin/cli/cmd/bb/bb_/bb" "$out"
"$out" version
