# Lean CI speed

Measured 2026-12-23 on BuildBuddy managed RBE through `bbr`, at `c55b122c`, unless a section or column says otherwise.

## Where the time goes

A rebuild is a chain of Lean compiles, one action per module. Most links took about 6 s, and take about 4.5 s with
#27648, which reads a compile's imports into memory in parallel.
RBE has spare capacity: 369 compiles after an `ObjectModel` edit queue for 0.06 s each.

Critical path of `//devinfra/js/debundle` after adding a public theorem to one module, with the unmodified tree cached:

| Edited module          | `c55b122c`, s | #27611–#27614, s | `39391e1fff`, s         | Same with #27648, s     | Compiles        |
| ---------------------- | ------------- | ---------------- | ----------------------- | ----------------------- | --------------- |
| `ObjectModel`          | 397, 413      | 378, 416         | 407, 408, 409, 413, 574 | 312, 321, 328, 352, 365 | 368 → 368 → 369 |
| `VisibleFrame`         | 284, 293, 294 | 241, 253         | 243, 249, 256, 256, 260 | 197, 198, 204, 213, 220 | 88 → 74 → 74    |
| `BindingFrame`         | 269, 274, 281 | 123, 126         |                         |                         | 71 → 36         |
| `Request.Property`     | 259, 266, 268 | 67, 68           |                         |                         | 68 → 11         |
| `MachineResumeFrame`   | 206           | 43               |                         |                         | 45 → 3          |
| `MachineCallIsolation` | 158, 160, 187 | 33, 33           |                         |                         | 44 → 10         |

Each number is one run. The last two time columns ran in alternation. #27611 adds `private_deps`, #27612 private imports;
#27613 and #27614 speed up `MachineResumeFrame` and `HostFrame`. Runs with the median time:
`ObjectModel` [without](https://app.buildbuddy.io/invocation/013796eb-44b9-49e9-aa35-8423addc453a) and
[with #27648](https://app.buildbuddy.io/invocation/ac7db756-a04b-4ad2-b039-2152a6536d3b).

What decides whether a module recompiles:

- **Proof edits stop early.** An edit that leaves a module's public `.olean` unchanged reruns that module and its audits.
  A `local macro` counts as public data, so editing one also reruns direct importers.
- **Public import closure.** A changed public `.olean` reruns every module that reaches it through public imports.
  `private_deps` cuts the edges that only proofs need ([rule](../AGENTS.md#lean-targets)).
- **Lowest modules reach everything.** Public statements mention `State`, `Machine` and `ReachFrame` nearly everywhere, so
  private imports do not help an `ObjectModel` edit. Its chain has about 50 modules.

## Per-module floor

Median action after an `ObjectModel` edit, without #27648: queue 0.06 s, setup and input fetch 0.19 s, execution
5.6–6.1 s, upload up to 0.04 s. Little of the execution is Lean's own work. Two small modules, `Checker.RecordRotation`
and `CoreJS.OperatorFrame`, compiled inside one action:

| State of the VM                              | Compile, s |
| -------------------------------------------- | ---------- |
| First compile                                | 5.0–6.8    |
| Repeat, page cache dropped (9 runs)          | 1.6–1.7    |
| Repeat, warm                                 | 0.4–0.7    |
| First compile after touching 900 MB (6 runs) | 2.6–3.3    |

- **Fresh VM memory costs most.** Every compile resumes a VM from a snapshot, so its memory is loaded as it is first
  touched. Touching 900 MB takes 9.3–10.5 s, a second pass 0.3–0.7 s, and six processes together 2.7–3.4 s.
  [Probe](https://app.buildbuddy.io/invocation/9c8381d0-0a4d-4af6-a591-93668dbc28c4),
  [parallel probe](https://app.buildbuddy.io/invocation/0411f58f-d00b-4994-8296-8523d13ba972). The delay itself happens on
  the host, which we cannot observe; the [mechanism](#source-answers-buildbuddy-fb94bce2) is from the source.
- **Lean touches it on one thread.** A compile opens about 2,300 files and `finalizeImport` reads them page by page.
  #27648 has four processes read them at the same time. In single compiles on fresh VMs (16 runs each) that cut 6.1 → 3.9 s
  and 5.5 → 4.0 s. It raises median CPU per action from 6.8 to 8.1 s.
- **Input staging is not the cost.** Actions with 0 to 1.1 GB of toolchain inputs all run in about 0.3 s.
- **Slow hosts.** An action nearly always returns to the host its output path selects: 2,214 compiles in six rebuilds used 289
  hosts. VMs with configuration `19eb60…` run at 1.36 times the median, the usual ones at 0.95. `RealmLayout` compiles in
  about 1 s warm but takes 8–17 s on its host.
- **Slow downloads.** 1–2% of actions wait 1.5–26 s for their inputs, usually one 3 MB file. This moves a critical path by
  tens of seconds.

Lean's own work, warm: `MachineFuel` 20–24 s (beside the longest chain), `MachineResumeFrame` 10–13 s,
`LexicalRead` 6 s, `Checker.Graph` 5 s, `MachineEntryFrame` 4 s, `Request.Property` 4 s. Most others take about 1 s.

## Runner recycling

Measured 2026-11-30/12-01, before the Lean module system, when each action carried the full 2.6 GB toolchain.
BuildBuddy master `fb94bce2` (2026-11-30), managed executors, `workload-isolation-type=firecracker`,
`recycle-runner=true`:

- **Key.** `snaploader.SnapshotKeySet`: instance name, platform hash, VM configuration hash (host kernel,
  Firecracker version, CPU/RAM/disk, `init-dockerd`; differs between `sjc-prod-*` and `gke-prod-*` hosts),
  git ref (empty for RBE actions). Without `allow-remote-snapshots` the snapshot is local to its host.
- **Save.** After a clean run the VM is paused into a local snapshot; RBE actions save only if none exists
  for the key (`shouldSaveLocalSnapshot`), so a host keeps its first snapshot (hence the 16-day-old ones).
- **Placement.** `task_router`: the affinity router keys by platform plus the action's first output path,
  so only re-runs of the same action prefer the same host; the recyclable-runner router needs
  `allow-remote-snapshots`. One CI run spread 261 actions over 210 hosts.
- **Workspace.** `createWorkspaceImage` builds a new ext4 image from the action's inputs per task.
  `preserve-workspace=true` copies the whole workspace back to the host after each task and does not ride
  along in snapshots, so it adds work without warming inputs.
- **Evidence.** `bbapi execution "$INV" --json` has `firecracker.VMMetadata` (`lastExecutedTask` set: resumed from a
  snapshot; `savedLocalSnapshot`: cold boot saved one) and `ExecutionAuxiliaryMetadata` (`executorHostname`, `vmMetrics`,
  `runnerMetadata`) under `executeResponse.result.executionMetadata.auxiliaryMetadata`.
- **Slow resumed actions.** `IndexedInlinePlan` on a resumed VM: 8.5 s CPU / 14 s wall in a quiet run
  (`a7a171ee`), 35.7 s CPU / 322 s wall in CI (`2ad4f6ce`, `sjc-prod-*` host, snapshot from 2026-11-14).
  Across 524 `LeanCompile` executions in six runs, per target relative to its cheapest run: `sjc-prod-*`
  (436 executions) CPU ×1.25, wall/CPU 2.6; `gke-prod-*` (64) CPU ×1.0, wall/CPU 1.8. Host class and
  load, not recycling, dominate (below).

### Source answers (BuildBuddy `fb94bce2`)

- **Resume.** `firecracker.loadSnapshot` starts the VM with a UFFD memory backend; `uffd.Handler` resolves
  each guest fault by copying from a `copy_on_write.COWStore` whose chunks are mmapped from the executor's
  local filecache (`Mmap.fetch` → `snaputil.GetArtifact`; remote only with remote snapshots, which RBE
  actions lack). Without remote snapshots a chunk evicted from the filecache cannot be fetched again (`Mmap.fetch` errors). Fault service runs in the executor process: it stalls vCPUs (wall) but is not VM CPU time, so it
  does not explain ×4 CPU. Snapshot age is irrelevant while chunks stay in the filecache. Confidence: high
  on mechanism, medium on attribution.
- **CPU.** `vcpuCount` = max(1, milliCPU/1000) + `executor.firecracker_overprovision_cpus` (default 3):
  3 CU → 6 vCPUs, 8 CU → 11. `tasksize.GetCgroupSettings`: `cpu.weight` from the estimate, quota 30
  cores. `cpuset.CPULeaser.Acquire` pins each VM to the least-loaded host CPUs; leases are not exclusive,
  so VMs share CPUs under weight-based scheduling. Contention therefore shows as wall > CPU and as
  inflated CPU on SMT/shared cores. Whether `sjc-prod-*` executors are VMs (nested KVM), and their
  overcommit, is infrastructure outside the source. Confidence: medium.
- **Properties** (`server/util/platform/platform.go`):
  - `recycle-runner`: enables local snapshot resume; `runner-recycling-key`, `runner-recycling-max-wait`:
    keying and wait for CI runners.
  - `allow-remote-snapshots`: remote chunk sharing; also enables the recyclable-runner router, but the
    affinity router (first output path) is checked first and applies to every RBE action
    (`task_router.New` strategy order), so routing does not change.
  - `remote-snapshot-save-policy`, `min-time-between-snapshot-writes`, `skip-local-snapshot-save`,
    `skip-remote-snapshot-save`, `snapshot-read-policy`, `snapshot-salt`, `allow-universal-snapshot`,
    `max-stale-fallback-snapshot-age`: snapshot freshness and selection; none affects inputs.
  - `preserve-workspace`, `clean-workspace-inputs`, `overlayfs-workspace`: workspace handling; overlayfs
    is not used by Firecracker; `preserve-workspace` copies the whole workspace back per task.
  - `enable-vfs`, `vfs-prefetch-mode`: lazy inputs over the VM's VFS server.
  - `persistent-volumes`: OCI isolation only, behind `executor.oci.enable_persistent_volumes`.
- **Warm read-only inputs.** Inputs are hardlinked from the host filecache into the action dir
  (`server/cache/dirtools`), then
  `createWorkspaceImage` runs `mke2fs -d` over the whole tree (`ext4.DirectoryToImage`) into a new image
  per task: 2.6 GB / 15k files for every Lean action. Firecracker has no persistent volume or
  input-reuse path; `enable-vfs` replaces the image with lazy reads. Measured, 3 copies each on
  `IndexedInlinePlan`: CI platform 14–26 s wall / 8–17 s CPU; `enable-vfs` 55–146 s / 97–194 s CPU;
  with `vfs-prefetch-mode=none` 30–79 s / 63–126 s (`a7a171ee`; new platform hash, so cold boots, but
  the CPU gap rules it out). Only the container image rootfs is snapshot-backed and shared.

For BuildBuddy: whether `sjc-prod-*` executors run nested and how hosts are overcommitted.

## Ruled out

- **Triggering.** bazel-diff selects only affected targets; no `//...` fallback; obsolete runs are retired by
  `cancel-obsolete-pr-ci`.
- **Caching.** An unchanged tree is fully cached, and Lean outputs reproduce.
- **Resources.** `EstimatedComputeUnits=8` and `init-dockerd=false` gave no gain (8 variants, 2026-12-01).
- **Making every eligible import private.** 465 modules would change. Outside `LinkedExchange`, 14 of them give the whole
  predicted gain.
- **Moving `MachineFramed` and its parts earlier**, so the unwind, loop and resume frames compile beside the invocation
  frames. Predicted gain 4 s, from module times summed along the import graph: the path through `StatementFrame` is
  as long.
- **Dropping unused imports.** `lake shake` cuts the median toolchain load from 126 MB to about 110 MB.
- **Lean in an RBE image.** The owner decided against it (2026-12-23).
- **Fewer staged inputs or outputs.** Staging is free (above), and writing the `.c` file takes about 1 ms.
- **Lean `-j1` or `-j2`, and disabling huge pages.** No consistent gain in 6 runs each.
- **More prefetching.** 8 or 16 readers, `Std` as well, or the exact file list were no better than #27648.
- **Splitting `resume_frame` into four theorems** that Lean checks in parallel. 10–13 s → 5–6 s warm, about 3% of a
  `VisibleFrame` rebuild, for a macro that restates the whole theorem.

## Options

- **Compile a run of serial modules in one action.** Only the first module pays for the fresh VM. Measured in a prototype
  with prefetching, 6 runs each, on modules from the `ObjectModel` chain
  ([run](https://app.buildbuddy.io/invocation/58a5e8cf-3218-4628-9760-69bb5a1f2797)):

  | Modules                             | One action each, s | One action, s |
  | ----------------------------------- | ------------------ | ------------- |
  | `BindingUpdate` … `ConstructFrame`  | 39.9 (10 actions)  | 12.8          |
  | `Host.Interaction` … `ProgramLink`  | 35.0 (10 actions)  | 8.7           |
  | `BindingUpdate` … `CheckpointRoots` | 12.7 (4 actions)   | 4.8           |

  That is about 3 s per module merged. The two groups of ten would take about 53 s off an `ObjectModel` rebuild of 328 s;
  that total is an estimate, since no full rebuild ran with groups. An edit to any member recompiles the whole group, and
  modules that need an early member wait for the last one. It also changes the
  [one-library-per-module rule](../AGENTS.md#lean-targets).

- **Lean on the CI runner** (#21147, closed: the owner prefers RBE). Measured then: 1047 → 396 s for a root edit.
- **`LinkedExchange` private imports.** Predicted at `c55b122c`: up to 60 s for `VisibleFrame` and
  `PrivateReset` edits.
- **Persistent volume.** Not offered on managed executors.

## Re-measuring

**A/B nonce.** Append a fresh `namespace CiSpeedNonce def nonceX : Nat := N end CiSpeedNonce` to the
module under test, start `bbr build //devinfra/js/debundle --config=nolint`,
wait for the runner log's `git apply` line (the patch is captured), revert, switch to the other arm,
repeat with a different nonce. Run arms concurrently on the same base commit (`git checkout --force` in
the runner log shows it). Unique nonces force identical cold work in both arms.

**Queries** (`bbapi`, see the `buildbuddy` skill):

```bash
# CI invocations of a window; the inner test is `test` with "... and N more".
bbapi invocation list --repo https://github.com/agentydragon/ducktape \
  --updated-after "$SINCE" --updated-before "$UNTIL" --count 200 --all --json
bbapi tool-log cat "$INV" "critical path"   # chain with per-action setup/process split
bbapi tool-log cat "$INV" "process stats"
bbapi execution "$INV" --json > executions.json   # per action: worker clocks, cpuNanos, peakMemoryBytes
```

Per-action wall, setup and CPU from `executions.json`: `executionStart`→`executionCompleted` (wall),
`workerStart`→`executionStart` (setup), `usageStats.cpuNanos`; keep `invocationLinkType == 1` (fresh).
Import closure of one compile: `strace -f -e trace=openat lean --setup <module>.setup.json …` in a local
output base, then sum sizes of the opened `.olean*` files.
