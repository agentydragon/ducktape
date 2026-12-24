# Lean CI speed

Measured 2026-12-23 on BuildBuddy managed RBE through `bbr`, at `c55b122c`, unless a section gives its own date.

## Where the time goes

A rebuild is a chain of Lean compiles, one action per module. Most links in the chain take about 6 s.
RBE has spare capacity: 368 compiles after an `ObjectModel` edit queue for 0.06 s each.

Critical path of `//devinfra/js/debundle` after adding a public theorem to one module, with the unmodified tree cached.
"After" has #27611 (`private_deps`), #27612 (private imports), #27613 (`MachineResumeFrame`) and #27614 (`HostFrame`).
None of the four was merged at the time. Each number is one run.

| Edited module          | Before, s     | After, s | Compiles  |
| ---------------------- | ------------- | -------- | --------- |
| `ObjectModel`          | 397, 413      | 378, 416 | 368 → 368 |
| `VisibleFrame`         | 284, 293, 294 | 241, 253 | 88 → 74   |
| `BindingFrame`         | 269, 274, 281 | 123, 126 | 71 → 36   |
| `Request.Property`     | 259, 266, 268 | 67, 68   | 68 → 11   |
| `MachineResumeFrame`   | 206           | 43       | 45 → 3    |
| `MachineCallIsolation` | 158, 160, 187 | 33, 33   | 44 → 10   |

Runs: `ObjectModel` [before](https://app.buildbuddy.io/invocation/c2e02e73-c635-4c9b-b05d-0e4eb2300232),
[after](https://app.buildbuddy.io/invocation/5cf20c05-84fa-46f0-8c60-01cfdfec0b5b); `VisibleFrame`
[before](https://app.buildbuddy.io/invocation/500c79de-fc9c-4959-a424-13b6afd82931),
[after](https://app.buildbuddy.io/invocation/64060919-fbf1-4066-bb66-a513d439c3ef).

What decides whether a module recompiles:

- **Proof edits stop early.** An edit that leaves a module's public `.olean` unchanged reruns that module and its audits.
  A `local macro` counts as public data, so editing one also reruns direct importers.
- **Public import closure.** A changed public `.olean` reruns every module that reaches it through public imports.
  `private_deps` cuts the edges that only proofs need ([rule](../AGENTS.md#lean-targets)).
- **Lowest modules reach everything.** Public statements mention `State`, `Machine` and `ReachFrame` nearly everywhere, so
  private imports do not help an `ObjectModel` edit. Its chain has about 50 modules.

## Per-module floor

Medians over the 368 compiles of one `ObjectModel` edit: queue 0.06 s, setup 0.08 s, input fetch 0.11 s, execution 5.4 s
(p10 4.1, p90 8.0), upload 0.04 s; 6.5 s CPU, 491 MB peak memory.

Most of the execution time is a cold start. For `Checker.RecordRotation`, run repeatedly inside one action:

| Step                   | First run | Later runs  |
| ---------------------- | --------- | ----------- |
| `lean --version`       | 0.7–1.2 s | 0.1–0.3 s   |
| Compile the module     | 4.5–9.8 s | 0.6–2.1 s   |
| Same, on a workstation |           | about 0.3 s |

A median compile loads 126 MB of toolchain `.olean`s and 23 MB of project ones. Few modules on the chain have more than
2 s of real work. Known exceptions, warm: `MachineResumeFrame` 10 s (26 s before #27613), `Request.Property` 4 s.
Two slow modules sit beside the longest chain: `NativeRecord` (71 s and 74 s as an action; #27615 cuts one in-action
compile from 56 s to 3 s) and `MachineFuel` (30 s and 33 s as an action).

A timing model sums per-module durations from these runs along the import graph. For the "after" tree it gives 377 s for
`ObjectModel` and 242 s for `VisibleFrame`. Replacing about 6 s of floor with 1.5 s gives 180 s and 105 s. That is an
estimate; no build has run with such a floor.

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
- **Evidence.** `GetExecution` with `inlineExecuteResponse: true` returns `firecracker.VMMetadata`
  (`lastExecutedTask` set: resumed from a snapshot; `savedLocalSnapshot`: cold boot saved one) and
  `ExecutionAuxiliaryMetadata` (`executorHostname`, `vmMetrics`, `runnerMetadata`); `bbapi execution`
  omits them:

  ```bash
  curl -s https://app.buildbuddy.io/rpc/BuildBuddyService/GetExecution \
    -H "Content-Type: application/json" -H "x-buildbuddy-api-key: $BUILDBUDDY_API_KEY" \
    -d '{"executionLookup":{"invocationId":"'"$INV"'"},"inlineExecuteResponse":true}'
  ```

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

Best lever for Lean actions: the toolchain on the rootfs of a Lean-only image ([options](#options)). It would serve
`Init`/`Std`/`Lean` `.olean` pages from snapshot-backed, host-cached chunks. No platform property
tried or found in source avoids the per-task image. For BuildBuddy: whether `sjc-prod-*` executors run nested and how hosts are overcommitted.

## Ruled out

- **Triggering.** bazel-diff selects only affected targets; no `//...` fallback; obsolete runs are retired by
  `cancel-obsolete-pr-ci`.
- **Caching.** An unchanged tree is fully cached, and Lean outputs reproduce.
- **Resources.** `EstimatedComputeUnits=8` and `init-dockerd=false` gave no gain (8 variants, 2026-12-01).
- **Making every eligible import private.** 465 modules would change. Outside `LinkedExchange`, 14 of them give the whole
  predicted gain.
- **Moving `MachineFramed` and its parts earlier**, so the unwind, loop and resume frames compile beside the invocation
  frames. Predicted gain 4 s: the path through `StatementFrame` is as long.
- **Dropping unused imports.** `lake shake` cuts the median toolchain load from 126 MB to about 110 MB.

## Options

Predictions come from the timing model unless stated.

- **Toolchain in a separate Lean RBE image**, through `exec_properties` `container-image` on Lean actions. It targets the
  cold start directly; the 1.5 s floor above is the best case, not a measurement. The repin stays confined to Lean
  actions. Costs: an image target in `container-images.yml` and `image_pins.json`, toolchain wiring, and a first fetch per
  executor host. Validate with one probe action first. Deferred by the owner.
- **Lean in the main RBE image.** Same effect, but every Lean bump would invalidate every action in the repository.
- **Compile a run of serial modules in one action.** Only the first module pays the cold start. Rough estimate for
  `ObjectModel`: 250–290 s. It gives up per-module caching inside the group, so it needs a prototype.
- **Lean on the CI runner** (#21147, closed: the owner prefers RBE). Measured then: 1047 → 396 s for a root edit.
- **`LinkedExchange` private imports.** Up to 60 s for `VisibleFrame` and `PrivateReset` edits.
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
