# KubeVirt image reuse on PRs, 2026-12-24 to 2026-12-25

The [image-store change](https://github.com/agentydragon/ducktape/pull/20585) kept useful
images for 52 of 82 distinct remote `//agentplane/system_tests/suites:test_vm` attempts
(63%). K3s still restarted. All 30 first uses imported 24 images. On reuse the fixture skipped
14–24 images, with just four complete hits. This sample answers the [PR hit-rate question](https://github.com/agentydragon/ducktape/issues/20575).

| Median, seconds                          | First use (30) | Reuse (52) | Paired saving (16) |
| ---------------------------------------- | -------------: | ---------: | -----------------: |
| Worker preparation including input fetch |           14.2 |        1.4 |               27.7 |
| Image imports                            |          159.7 |       18.8 |              108.8 |
| Stack setup including imports            |          233.8 |      105.0 |               87.4 |
| Test execution including setup           |          487.2 |      256.9 |               88.6 |
| Worker start through command completion  |          517.3 |      258.6 |              122.1 |

The [sample](vm_pr_attempts_2026_12_25.csv) covers 69 PRs with
accessible artifacts. It counts attempts separately, excludes test-result cache hits and collapses
joined builds by the digest of `test-spans.jsonl`. Preparation and test duration use
`setupTime` and `executionWallTime` from the test result. Import time sums the unskipped
`system_test.image.import` spans inside `system_test.stack.setup`. Imports overlap other work.

Count CSV data rows starting at one. `previous_row` links to the prior action on that
runner when present in the sample. The paired column uses only links to a first use.
In those 16 pairs, the second
`recycled-runner.json` names the first action as `previous_action` on the same `runner_instance`.
All 16 had shorter stack setup and test execution. The paired column takes the median of
the differences. The PRs can change images and other inputs between actions. For example, compared with
[the first run](https://app.buildbuddy.io/invocation/1c75e2ad-6989-5266-b00e-52437e3d1f66),
[its successor](https://app.buildbuddy.io/invocation/176d70de-2254-5057-90eb-94af05d989f5)
saved 114.7 s of stack setup and 60.8 s of test execution.

## Where cold imports ran

For 12 of the 30 first uses, one worker pod uniquely matched the BuildBuddy worker start.
Subtract `buildbuddy_remote_execution_running_task_progress_seconds` from each scrape timestamp,
require at least two samples within 0.2 s of that start, then join the pod to `kube_pod_info`.
The seven on wyrm2 spent 161–315 s importing images (median 283 s). The five across
ovh-ns1001419 and ovh-ns104963 spent 69–153 s (median 79 s). Coverage is incomplete and
the workers handled different revisions and loads. This comparison cannot isolate host effects.

For all seven on wyrm2, I used the first and last minute scrapes inside the import window.
Median fractions of those intervals were 75% work disk busy (`node_disk_io_time_seconds_total`
on vdb), 30% full I/O stall (`node_pressure_io_stalled_seconds_total`) and 0.3% memory
pressure (`node_pressure_memory_waiting_seconds_total`). The CSV reports these fractions
for the interval in `sample_s`. Blank cells indicate missing measurements. These clocks overlap. They cover
the whole guest, including controllers starting during imports.

## Same-source profile on wyrm2

I ran both guest scenarios twice at `d9fd16f700f` on the `kvm-vm` pool. For this
experiment I gave the image store a fresh runner recycling key and set
`CONTAINERD_IMAGE_IMPORT_PROFILE_SECONDS` to 140 so both native profiles
could finish before teardown. Both runs used the same two temporary edits.

```sh
bbr test --nocache_test_results --flaky_test_attempts=1 \
  --test_env=AGENTPLANE_PROFILE_IMAGE_IMPORTS=1 //agentplane/system_tests/suites:test_vm
```

The two actions had identical action digests. BuildBuddy reported tasks 1 and 2
on one executor and runner. The repeat's receipt linked to task 1, with the same
container hostname and runner instance. Both XML reports show Claude and Codex
passed. Their case clocks overlap. The [cleanup action](https://app.buildbuddy.io/invocation/3134a067-3c40-40d2-b3ea-aac958deb945)
requested disposal on the same runner after the pair.

| Seconds                                         | [First use](https://app.buildbuddy.io/invocation/a4153491-8681-4c2d-b3df-b5929c050c27) | [Reuse](https://app.buildbuddy.io/invocation/bbeda8e2-f8cc-4b01-9ecc-f3b27aafb2ee) |
| ----------------------------------------------- | -------------------------------------------------------------------------------------: | ---------------------------------------------------------------------------------: |
| Worker preparation                              |                                                                                  105.6 |                                                                                0.2 |
| Imports (24 on first use, all skipped on reuse) |                                                                                  170.3 |                                                                                  0 |
| Deployment wait                                 |                                                                                   58.9 |                                                                               37.9 |
| Stack setup                                     |                                                                                  246.9 |                                                                               84.3 |
| Claude case                                     |                                                                                  216.6 |                                                                              211.1 |
| Codex case                                      |                                                                                  226.9 |                                                                              220.8 |
| Test execution                                  |                                                                                  499.5 |                                                                              324.5 |
| Worker start through command completion         |                                                                                  605.1 |                                                                              324.7 |

This is one pair with a fully reusable image set. Both the worker input cache and
the nested containerd store were warm on the repeat. Worker preparation accounted
for 105.3 s of the 280.4 s difference.

The cold action first spent 52.7 s preparing its Docker image and 52.9 s staging
2,859,416,252 bytes of inputs. The 24 inner image spans ran from 00:15:32.341 to
00:18:25.021 UTC on December 26. The five KubeVirt images accounted for 68.5 s,
including 20.1 s for virt-launcher and 19.0 s for virt-api.

The executor hostname matched the firmware UUID of worker 6 on wyrm2.
The worker's vdb counters bracketed those spans from 00:15:31.419 through 00:18:31.419.
Over those 180 s the guest wrote 5.25 GiB, the device was busy 82% of the time
and full I/O stall accounted for 33%. A 60 s interval entirely inside the imports
gave 1.83 GiB, 84% busy and 33% full I/O stall. These are guest block device
counters. The underlying SSD serves other workloads too.

The complete 140 s containerd trace covered the first part of those imports.
For 79.3 s of that window at least one import or unpack goroutine was inside
`fsync` or `fdatasync`. Of those intervals, 48.4 s were in `fdatasync` under
containerd metadata database updates. The cold profile recorded 23.6 CPU seconds,
including 4.3 s under archive apply and 4.1 s under stream import. On reuse the daemon used 5.2 CPU seconds in
the same length window, which also covered the start of the guest cases. One goroutine
can make progress while another waits, so these durations cannot predict wall
time saved by a change.

Use the [profile artifacts](../process_trace_collection.md) for each invocation.
Run `go tool pprof -top -cum containerd-import.cpu.pprof` and
`go tool trace -pprof=syscall containerd-import.runtime.trace > syscall.pprof`.
The cold syscall profile reports 67.0 s of bbolt `fdatasync` across all goroutines.
To recover wall coverage, use `go tool trace -d=parsed` with Go 1.27.4. Match
`Running->Syscall` to the next exit from `Syscall` by goroutine ID. Keep completed
calls with leaf `syscall.Fsync` or `syscall.Fdatasync` and a stack containing
`importStream`, `Unpacker` or `content.WriteBlob`. Merge overlapping intervals before
summing. For the metadata subset also require `core/metadata.(*DB).Update` and
`syscall.Fdatasync`.

On the repeat the same filter found no sync calls in import or unpack goroutines.
Across all containerd goroutines, completed sync calls covered 90.6 s of the cold
window and 15.5 s on reuse.

The next storage experiment should isolate containerd metadata writes from bulk
layer writes on the same worker. Keep the metadata and snapshots together on
reuse and discard, verify digest and CRI pin checks, and measure both the cold
and subsequent warm action. This profile gives little reason to prioritize
[Python stream buffering](cold_import_producer.md).
