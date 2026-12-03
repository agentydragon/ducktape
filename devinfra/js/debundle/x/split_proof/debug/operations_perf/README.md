# Operations CLI profiling

Tools behind the 2026-11-30 profile of `//devinfra/js/debundle/x/split_proof:operations` on a private production app (6.6 MB entry chunk, 9.7 MB vendor chunk). The measured breakdown and what remains are in [PLAN § Scale](../../approaches/operations/PLAN.md). Fixes: #21124–#21127, #21136, #21137, #21141.

- [`pmp.py`](pmp.py) is a gdb stack sampler, since `perf` call graphs give no Lean frames. Usage is in its docstring.
- [`phase.py`](phase.py) `SAMPLES` buckets samples by CLI phase: frontend wait, JSON reads, input decode, move check, output decode.
- [`sub.py`](sub.py) `SAMPLES KEY [DEPTH]` gives the innermost-frame distribution of the samples whose stack contains `KEY`.

Use `perf record` without `-g` for flat per-symbol shares, and `strace -f -tt -e trace=execve,openat` for wall-clock phase boundaries around the frontend's JSON files. Build the binary in its own output base and copy it out before timing. Other worktrees share the session output base and can overwrite `operations_core` mid-run.
