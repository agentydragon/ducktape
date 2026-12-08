# Lean CI speed

Measured 2026-11-30/12-01 on BuildBuddy managed RBE (Firecracker, `EstimatedComputeUnits=3`) via
`bazel-ci` and `bbr`. Numbers are single runs unless stated; RBE per-action noise is large (below).

## Where the time goes

`bazel-ci / Test & Build` on split_proof PRs: p50 ≈ 9.4 min per head (#21105–#21121, 8 merged heads:
165–630 s). Always the last required gate; Pre-commit ≈ 1 min, Build artifacts 1.5–3 min.

Inside one job (#21112, 630 s): GitHub → `bb remote` start ≈ 40 s; bazel-diff + queries ≈ 60 s; inner
`bazel test` 502 s (critical path 484 s: queue 0.3 %, setup 10 %, process 89 %); post ≈ 20 s.

The inner critical path is a chain of Lean actions, one per module:

| Change class                               | Dominant chain (RBE seconds per action)                                                                                                          |
| ------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------ |
| `LinkedInput` (#21112, before #21167)      | `LinkedCertificate.Proof` 111 → `Probe` 75 → `LinkedBehaviorExamples` 137 → `corejs_axioms_test_check` 160                                       |
| `LinkedInput` / `LinkedBehavior` (current) | `LinkedInput` → `Indexed*` (~10 modules, 30–130 s each) → `Operations.{Move,Graph,Main}` → `operations_core` link → integration test; 633–1023 s |
| `JSString` (root)                          | 28-module import chain `JSString` → … → `OrderedPlan.Main`; 1047 s                                                                               |

Same module, same inputs, different runs: `IndexedInlinePlan` 56 s vs 323 s; `VisibleElementsModelTest`
once 603 s. Compare chains across runs only with that noise in mind.

An Operations build on 2026-12-07 had an 843 s critical path from `Scope` through
`Move`, the opaque request frames, and `Operations.Graph` to the CLI. Lean's internal profiler on
three modules ([invocation](https://app.buildbuddy.io/invocation/e43169eb-55e7-49d9-a4ea-4754fa5bbf8f))
reported 72 s cumulative tactic execution in `Scope`, including repeated slow simplifications;
`NativeRecord` spent 12.7 s in `rfl`; and `ExactLiteralMove` spent 60 s in type checking and 26 s
in tactics, including several `cbv` calls. These are instrumented, cumulative times, not a clean
comparison of action wall time. Profile individual declarations before rewriting proofs.

## Operations build after the request-frame split

On 2026-12-08, compare `//devinfra/js/debundle/lean:operations_core` at
`4f86b50f` (before #22933 and #22934) and `099ce673` (after both). Warm the
remote action cache for each tree, then in each make the same proof-body edit:
change `frames_pure`'s `Preserves.refl` term in `OpaqueFrame.lean` to
`by exact Preserves.refl …`, leaving its statement unchanged. Run both
`bbr build … --config=nolint` arms concurrently. The trees also differ by
an intervening artifact-pin commit; this is one pair of runs, not a controlled
estimate of the PRs' independent effects.

| Measurement                               |                Before |                After |
| ----------------------------------------- | --------------------: | -------------------: |
| Cached build, elapsed                     |                4.44 s |               4.13 s |
| Proof edit, elapsed                       |              520.43 s |             490.75 s |
| Proof edit, critical path                 |              517.69 s |             488.22 s |
| Fresh `LeanCompile` executions            |                    91 |                   88 |
| `Reachability` on critical path           |     26.60 s, executed |       0.01 s, cached |
| `OpaqueFrame` input tree on critical path | 15,661 files, 2.67 GB | 7,814 files, 1.11 GB |

[Before build](https://app.buildbuddy.io/invocation/773130cd-eb8d-4a4c-8f08-a6db245c3c31),
[after build](https://app.buildbuddy.io/invocation/98b5fb3f-12e8-43da-87c3-e5b862130383).
A separate pair adding a private declaration took 554 s in both versions; the
proof-body pair's 30 s difference could also reflect host variation. Neither
shows a broad speedup for all edits. The after build still recompiles many
non-module consumers of `OpaqueFrame`, and its critical path runs through
`LinkedPivotCertificate` and the Operations CLI chain.

An attempted `Scope.free_mem` tactic rewrite avoided repeating a simplification
and compiled successfully. One profiled pair showed 113 s versus 101 s
cumulative tactic time, but a simultaneous uninstrumented pair on the same
worker took 77.16 s versus 77.40 s elapsed. Do not assume that tactic change
speeds up the build. [Baseline](https://app.buildbuddy.io/invocation/8d7ea991-e432-4653-89cc-6ba2eb346054),
[candidate](https://app.buildbuddy.io/invocation/7c14e30a-8f6f-450b-9183-8ef19adb66c1).

A targeted [Lean profiler run of `LinkedPivotCertificate`](https://app.buildbuddy.io/invocation/abe57b40-8536-4bfd-b1fb-3251476a3d01)
took 41.70 s elapsed; its cumulative profiler reported 2.22 s of tactic
execution and 3.22 s of type checking. These counters can overlap and do not
account for all process time. Together with the large imported toolchain and
host variance below, this makes a proof-tactic rewrite a weak first bet; measure
import and IO costs on this module before restructuring it.

## Root cause: per-action Firecracker overhead

`LinkedBehaviorExamples` compiles in 15 s on a workstation (139 % CPU), 40–135 s on RBE. In PR CI, fresh
Lean actions run at CPU/wall ≈ 0.3. Per action:

- **Fresh workspace, recycled VM.** CI runners do recycle: 258/261 fresh actions of a split_proof run
  resumed a VM snapshot (one platform hash; snapshot age p50 6.5 h, p90 16 days). Recycling cannot keep
  inputs warm: each task gets a new ext4 workspace image built on the host from its input tree and
  hot-swapped into the VM ([Runner recycling](#runner-recycling)).
- **Toolchain materialization.** Every `LeanCompile`/`LeanProofCheck` input tree carries rules_lean's
  `compile_files`: 2.6 GB, 15,269 files (`bin/**`, `lib/lean/**` minus `*.a`), copied into a fresh ext4
  workspace. Critical-path `setup` per action 1–41 s.
- **Cold `.olean` reads.** Lean opens 0.9–1.24 GB of toolchain `.olean`/`.olean.server`/`.olean.private`
  per compile (`import Lean.Elab.Tactic.Cbv` alone: 1146 MB; `Init` alone: 366 MB). Cold read in a
  cold-booted probe VM 13–75 s at 25–175 MB/s, sys-heavy; warm 2–12 s.
- **Host variance.** Single-thread Python loop: Xeon 2.7 GHz 3.6 s, EPYC 1.6 s, workstation 1.75 s.

Probe method (re-runnable): a throwaway rule with the Lean toolchain and a module's `LeanInfo` deps,
`execution_requirements = {"no-remote-cache": "1"}`, whose script logs `uptime`, `nproc`, `free -m`, CPU
model, `time` of `cat`-ing every toolchain `.olean*` twice (cold, warm), then `time lean --setup … <src>`
twice. Run with `bbr build`; read the log with `bbapi artifact cat <invocation> <name>.log`. Any extra
`exec_properties` key gives the probe its own platform hash, hence a cold boot on a host without a
snapshot for it; keep the CI platform to measure recycled VMs.

## Runner recycling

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

Best lever for Lean actions: the toolchain on the rootfs of a Lean-only image (option B below); it
removes the per-task 2.6 GB `mke2fs` and serves `Init`/`Std`/`Lean` `.olean` pages from snapshot-backed,
host-cached chunks. No platform property tried or found in source avoids the per-task image. For
BuildBuddy: whether `sjc-prod-*` executors run nested and how hosts are overcommitted.

## Ruled out

- **Triggering.** bazel-diff selects only split_proof targets (46–715 per PR); no `//...` fallback; one
  `pull_request` run per head; obsolete runs retired by `cancel-obsolete-pr-ci`; GitHub queue 1–5 s, RBE
  queue < 1 % of the critical path.
- **Caching.** #21112: 11,221 action-cache hits, 267 executed. A nonce `def` rebuilds exactly the
  downstream chain; an identical rerun hits. Lean outputs reproduce.
- **Granularity.** rules_lean already runs one action per module and per audit.
- **Resources.** 3 CU = 6 vCPU, 7.2 GB; Lean peaks 0.5–1.1 GB. `EstimatedComputeUnits=8` and
  `init-dockerd=false`: 40–135 s, no gain (8 variants). `workload-isolation-type=podman`: "no registered
  executors … podman" in the managed pool.

## Done

| Change                                                                                                           | Effect (measured)                                                                                                                                                            |
| ---------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| #21144: axiom audit walks only the checked modules' constants                                                    | Local `corejs_axioms_test_check` 7.5 → 1.4 s, same 7447 declarations. RBE, 102 audits: CPU 3093 → 2463 s; wall within noise                                                  |
| #21164: `Proof.lean` drops `Lean.Elab.Tactic.Cbv`                                                                | `Proof` closure 1338 → 1029 MB, `Probe` 1361 → 1058 MB; RBE CPU 29 → 17 s and 30 → 22 s; critical path unchanged (207 vs 214 s)                                              |
| #21167: linked-certificate approach moved to `approaches/linked_certificate` (since deleted), own `manual` audit | `corejs_axioms_test_check` finishes at 229–307 s instead of 605–757 s on a `LinkedInput` change; job critical path unchanged (the `Indexed*` → `Operations` spine dominates) |
| #21175: the four `linked_certificate_*` libraries tagged `manual` too                                            | Removes 3–4 RBE compiles per CoreJS-core change; no critical-path change                                                                                                     |

## Options not taken (yet)

Expected wins assume the per-action numbers above; none is measured unless stated.

- **Lean on the CI runner** (#21147, closed: the owner prefers RBE). `build:ci --strategy={LeanCompile,
LeanProofCheck,LeanCc,LeanLink}=local`; tests stay on RBE, results still upload. Measured, concurrent
  arms: `Proof.lean` change 267 → 53 s critical path; `JSString.lean` change (396 Lean actions) 1047 →
  396 s, bound by the import chain, not runner CPU. No repin.
- **Lean in the main RBE image** (`devinfra/buildbuddy/images/rbe/Dockerfile`, toolchain at a fixed path,
  rules_lean toolchain for the RBE platform only). Removes materialization; rootfs reads come from a
  host-cached image. Expect 15–60 s per Lean action. Image +2.7 GB. Repin: worst; the digest is in every
  RBE action key and the Firecracker snapshot key, so every Lean bump invalidates the whole repo.
- **Separate Lean RBE image** via `exec_properties` `container-image` on Lean actions (exec group or a
  `rbe_lean_linux_x64` platform). Same win; repin confined to Lean actions, which change on a Lean bump
  anyway. Costs: image target in `container-images.yml` + `image_pins.json`, toolchain wiring, a first
  fetch per executor host. Validate with one probe action, then the A/B below. Deferred by the owner.
- **Persistent volume.** Not offered on managed executors. Only the self-hosted `kvm-vm` pool could mount
  one; it is sized for k3s system tests, so this means capacity and placement work.
- **D1: trim `compile_files`** in `patches/martianoff_rules_lean_proof_gates.patch`: drop `*.ilean`
  (88 MB, 2.5k files), `Lake*` (114 MB), `LeanExport`, non-`lean` `bin/` (76 MB): −5k files (33 %),
  −280 MB (11 %). Setup-only win, a few seconds per action. No repin. Keep `.ir`/`.ir.sig`: the
  interpreter (`#guard`) needs them (`unknown declaration … _redArg` without).
- **D2: Lean `module` files** with `public import`. Importers skip `.olean.private` (1.37 GB
  toolchain-wide) and most `.server`, likely more than halving cold reads. Migrates ~400 files under
  concurrent edits; no repin.

## Re-measuring

**A/B nonce.** Append a fresh `namespace CiSpeedNonce def nonceX : Nat := N end CiSpeedNonce` to the
module under test, start `bbr test //devinfra/js/debundle/lean/... --config=nolint --keep_going`,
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
