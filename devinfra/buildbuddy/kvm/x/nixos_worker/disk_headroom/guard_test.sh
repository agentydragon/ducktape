#!/usr/bin/env bash
set -euo pipefail

guard=$(rlocation "$1")
mkdir -p "$TEST_TMPDIR/bin"
export PATH="$TEST_TMPDIR/bin:$PATH"
cat >"$TEST_TMPDIR/bin/df" <<'MOCK'
#!/usr/bin/env bash
set -eu
[[ "$*" == "--block-size=1 --output=avail -- /buildbuddy" ]]
cat "$TEST_TMPDIR/available"
MOCK
cat >"$TEST_TMPDIR/bin/sleep" <<'MOCK'
#!/usr/bin/env bash
set -eu
[[ "$1" == 15 && ! -e "$TEST_TMPDIR/slept" ]]
touch "$TEST_TMPDIR/slept"
echo '  100' > "$TEST_TMPDIR/available"
MOCK
chmod +x "$TEST_TMPDIR/bin/"*

echo 99 >"$TEST_TMPDIR/available"
bash "$guard" pressured /buildbuddy 100
bash "$guard" wait /buildbuddy 100
test -e "$TEST_TMPDIR/slept"
if bash "$guard" pressured /buildbuddy 100; then
  echo 'Unexpected drain at the exact budget' >&2
  exit 1
fi
bash "$guard" wait /buildbuddy 100
echo invalid >"$TEST_TMPDIR/available"
if bash "$guard" wait /buildbuddy 100; then
  echo 'Invalid disk measurement permitted startup' >&2
  exit 1
fi
