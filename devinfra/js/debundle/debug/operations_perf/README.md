# Debundle CLI profiling

[Experiment plan](../../plans/performance.md)

For timings, use the default build and a fixed workload. Copy `debundle_core`
out of the output base before a concurrent rebuild can replace it.
Match the [launcher](../../cli/launcher.sh.in) with `MIMALLOC_ALLOW_THP=0`.

- Flat symbol shares — `perf record` without `-g`.
- Stacks without frame pointers — [GDB sampler](pmp.py). It launches the
  inferior itself and captures all threads. Pauses distort wall time.
- [`phase.py SAMPLES`](phase.py) assigns each snapshot to the first
  matching phase in a historical symbol list. Check the names against
  the build. [`sub.py SAMPLES KEY [DEPTH]`](sub.py) groups inner Lean
  frames for snapshots containing `KEY`. Both consume GDB output.

## Compare two builds

1. Fix the entry bytes, spec, host promises and flags. Complete bundles with checked-in specs:
   [library splits](../../integration/library_splits/COMPLEXITY_LADDER.md#strict-checks-on-complete-bundles).
2. Give each run a fresh output path. Discard one warm-up per build.
3. Alternate the builds on one host and compare pairs. Differences between remote runners are larger than most gains.
4. Measure from CLI launch to exit. On Linux a fresh Python wrapper per run can read
   `getrusage(RUSAGE_CHILDREN).ru_maxrss` for peak memory.
5. Require the same verdict, exit status and emitted bytes from both.

## Lean caller stacks with perf on Linux

The default build can give flat symbol samples but may not unwind Lean caller
chains. The [BuildBuddy Debundle profile](https://app.buildbuddy.io/invocation/78e0eda3-fe72-4edc-ba02-0c9f2441df1f)
used the same optimized build with frame pointers enabled for Lean-generated C.
You can reproduce it with a temporary override of the already-patched
`rules_lean` repository. Run the build and recording on the same Linux host
with permission to record `perf` events:

```bash
set -euo pipefail
profile_root="${TMPDIR:-/tmp}/agents/$(date +%Y_%m_%d)/operations-frame-pointers"
mkdir -p "$profile_root"

# Materialize the repository with the checkout's existing rules_lean patches.
bazelisk build //devinfra/js/debundle:debundle_core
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
  //devinfra/js/debundle:debundle_core
cp -L bazel-bin/devinfra/js/debundle/debundle_core "$profile_root/debundle_core"

# Supply the same complete workload and CLI flags as in the timed run.
MIMALLOC_ALLOW_THP=0 perf record -e cpu-clock:u -F 97 --call-graph fp \
  -o "$profile_root/perf.data" -- "$profile_root/debundle_core" SOURCE.js OPS.json OUT
perf report --stdio -i "$profile_root/perf.data"
perf script -i "$profile_root/perf.data" > "$profile_root/stacks.txt"
```

In a [small Lean probe](https://app.buildbuddy.io/invocation/f733bab3-8972-4701-a74d-caf6433923fa),
`perf --call-graph fp` recovered both known callers in all 181 sampled leaf
stacks, while the DWARF mode recovered that chain once. The Debundle
profile recovered usable caller chains too. The `-g` data maps to generated C
source lines. The prebuilt Lean runtime may still truncate a stack. Keep the
default build for before/after timing; this build is for attribution.
