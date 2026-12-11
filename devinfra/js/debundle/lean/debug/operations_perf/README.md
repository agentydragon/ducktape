# Operations CLI profiling

Tools behind the 2026-11-30 profile of `//devinfra/js/debundle/lean:operations` on a private production app (6.6 MB entry chunk, 9.7 MB vendor chunk). The measured breakdown and what remains are in [PLAN § Scale](../../operations/PLAN.md). Fixes: #21124–#21127, #21136, #21137, #21141.

- [`pmp.py`](pmp.py) is a GDB stack sampler that works with the default build. Usage is in its docstring.
- [`phase.py`](phase.py) `SAMPLES` buckets samples by CLI phase: frontend wait, JSON reads, input decode, move check, output decode.
- [`sub.py`](sub.py) `SAMPLES KEY [DEPTH]` gives the innermost-frame distribution of the samples whose stack contains `KEY`.

Use `perf record` without `-g` for flat per-symbol shares, and `strace -f -tt -e trace=execve,openat` for wall-clock phase boundaries around the frontend's JSON files. Build the binary in its own output base and copy it out before timing. Other worktrees share the session output base and can overwrite `operations_core` mid-run.

## Lean caller stacks with perf on Linux

The default build can give flat symbol samples but may not unwind Lean caller
chains. The [BuildBuddy Operations profile](https://app.buildbuddy.io/invocation/78e0eda3-fe72-4edc-ba02-0c9f2441df1f)
used the same optimized build with frame pointers enabled for Lean-generated C.
You can reproduce it with a temporary override of the already-patched
`rules_lean` repository. Run the build and recording on the same Linux host
with permission to record `perf` events:

```bash
set -euo pipefail
profile_root="${TMPDIR:-/tmp}/agents/$(date +%Y_%m_%d)/operations-frame-pointers"
mkdir -p "$profile_root"

# Materialize the repository with the checkout's existing rules_lean patches.
bazelisk build //devinfra/js/debundle/lean:operations_core
output_base=$(bazelisk info output_base)
cp -aL "$output_base/external/rules_lean+" "$profile_root/rules_lean"

python3 - "$profile_root/rules_lean/lean/private/rules.bzl" <<'PYTHON'
from pathlib import Path
import sys

path = Path(sys.argv[1])
source = path.read_text()
old = 'arguments = ["-c", "-o", obj.path, c_file.path, "-O3", "-DNDEBUG"],'
assert source.count(old) == 1
flags = '"-DNDEBUG", "-g", "-fasynchronous-unwind-tables", "-fno-omit-frame-pointer", "-mno-omit-leaf-frame-pointer"'
path.write_text(source.replace(old, old.replace('"-DNDEBUG"', flags)))
PYTHON

bazelisk build --remote_download_outputs=all \
  --override_repository="rules_lean+=$profile_root/rules_lean" \
  //devinfra/js/debundle/lean:operations_core
cp -L bazel-bin/devinfra/js/debundle/lean/operations_core "$profile_root/operations_core"

# Replace the arguments after operations_core with those of the workload.
MIMALLOC_ALLOW_THP=0 perf record -e cpu-clock:u -F 97 --call-graph fp \
  -o "$profile_root/perf.data" -- "$profile_root/operations_core" SOURCE.js OPS.json OUT
perf report --stdio -i "$profile_root/perf.data"
perf script -i "$profile_root/perf.data" > "$profile_root/stacks.txt"
```

If the workload needs the Node module loader, set `DEBUNDLE_LEAN_MODULE_IO` to
the same loader path the normal launcher uses.

In a [small Lean probe](https://app.buildbuddy.io/invocation/f733bab3-8972-4701-a74d-caf6433923fa),
`perf --call-graph fp` recovered both known callers in all 181 sampled leaf
stacks, while the DWARF mode recovered that chain once. The Operations
profile recovered usable caller chains too. The `-g` data maps to generated C
source lines. The prebuilt Lean runtime may still truncate a stack. Keep the
default build for before/after timing; this build is for attribution.
