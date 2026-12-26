# Restarting a stopped KubeVirt control plane

The required VM suite starts a fresh K3s API per action and can reuse the compatible
runner's stopped OCI store. A previous live baseline with two controllers scaled down
used 1.74 GiB of the shared 2 GiB paused-runner cap. This probe tests keeping the API
state on disk while stopping K3s, containerd and the workload containers. [Required route](../../../deployment/vm_fixture_architecture.md) · [Live baseline trial](https://app.buildbuddy.io/invocation/0e7e7e43-8160-40a9-8c9c-68edf740de8d)

The [cross-action trial](#cross-action-comparison-with-both-guests) below
adds the required guest cases, reclamation and a fresh-API control.

## Fixture-only probe

One KVM Docker TestRunner ran the three arms in order. The cold seed warmed the OCI store.
The fresh-API arm reset the API and reinstalled KubeVirt, Kyverno and PKI from the same
pinned inputs. The stopped-API arm kept the K3s `server/` directory after the previous
arm passed cleanup and stopped. It restarted K3s and ran the standard warm fixture setup
with the same infrastructure fingerprint. The test ran on `fd25d028e0f` plus a scratch
patch. It used a separate recycling key and requested runner disposal. Its workload
coverage is fixture startup and teardown. [Probe invocation](https://app.buildbuddy.io/invocation/c12cc711-7772-44d4-a0ff-037fbbf9d3c8)

## Fixture-only result

All three arms passed on one worker. Times are seconds inside the test process.

| Arm           | Images skipped |  Setup | Certified cleanup | Stop | Whole arm |
| ------------- | -------------: | -----: | ----------------: | ---: | --------: |
| Seed          |           0/24 | 161.69 |             27.20 | 5.58 |    203.73 |
| Fresh API     |          24/24 |  99.88 |             30.06 | 5.76 |    145.84 |
| Restarted API |          13/13 |  68.71 |             26.64 | 5.61 |    109.36 |

The restarted API had a new K3s PID and retained the same node and controller UIDs.
It passed a live EndpointSlice reconciliation probe. The nine KubeVirt, Kyverno and
PKI Pods kept their UIDs, started new containers and were Ready at stack startup.
The workload namespace, PostgreSQL Pod, root Certificate and Secret, collector namespace
and storage class had fresh UIDs. Each arm passed fixture cleanup. The two warm arms reused
the ext4 OCI store and had 28.37 and 28.30 GB free before import. The probe reuses the
store within one action, so it bypasses the cross-action store admission check.

Cgroup memory immediately after stopping was 3.10 GiB with the fresh API and 3.13 GiB
with the restarted API. Both include page cache and exceed the 2 GiB paused-runner cap.
The disposable runner skipped reclaim. The later guest trial measures memory
after reclaim and verifies reuse across actions. The receipt records exit status zero, a discard request and
zero cgroup OOM events.

The 31.17 s setup gain compares two warm OCI stores on the same worker. The required
route skips retained-state cleanup since it discards the API. The restarted arm spent
26.64 s in cleanup, including 7.13 s of resource close that the required route also
runs. Workload namespaces took 12.80 s and the collector namespace took 5.46 s.
The remaining 19.51 s of cleanup consumes most of the setup gain and leaves about
12 s on this accounting. These single warm arms exclude queue time and input staging.

The [scratch patch](stopped_control_plane_2026_12_26.patch) applies to `fd25d028e0f`
via `git apply --unidiff-zero`. Run in an isolated worktree with the normal devshell.

```bash
bbr test --nocache_test_results --flaky_test_attempts=1 \
  --test_arg=--discard-recycled-runner \
  //agentplane/system_tests/x/vm_kvm:test_stopped_control_plane_probe
```

## Cross-action comparison with both guests

The stopped API survived runner reclamation and served both guest cases in a
second BuildBuddy action. With warm images in both arms, the restart reached the
first guest case **53.8 s earlier** and finished the test process **39.9 s
sooner**. This is one ordered pair on one worker. Keep the fresh API in
required CI pending repeated trials and failure recovery.

Three uncached `//agentplane/system_tests/suites:test_vm` actions ran in order
on executor `56d782e2-cffa-4fb1-ad30-a8d062c410c5`. The receipts link consecutive
actions on Docker runner `0e88e797-df35-4f15-bab6-ee7a30f3b549`.
All six Claude and Codex cases passed, including the ordinary trace and shutdown
checks. The two warm arms used the same ext4 image store and Bolt mount.
The control recreated the API from scratch. It ran normal suite teardown
plus a final unmount and disposal request to close the experiment. That
extra cost is included in its process time.

| Measurement                       | [Cold seed] | [Restarted API] | [Fresh API] |
| --------------------------------- | ----------: | --------------: | ----------: |
| Queue, s                          |        0.11 |            0.12 |        0.11 |
| Worker input fetch, s             |        1.44 |            0.39 |        0.63 |
| Images skipped                    |        0/24 |           13/13 |       24/24 |
| Stack setup, s                    |      161.14 |           57.78 |      114.13 |
| Worker start to first case, s     |      177.28 |           72.22 |      126.02 |
| Concurrent guest cases, s         |      125.63 |          117.41 |      124.91 |
| Last case end to process exit, s  |       41.68 |           44.79 |       23.68 |
| Test process, s                   |      342.99 |          233.99 |      273.89 |
| Output upload, s                  |        0.90 |            0.87 |        0.86 |
| Worker start to completion, s     |      345.49 |          235.29 |      275.47 |
| Cgroup memory before reclaim, MiB |       2,378 |           2,460 |       2,308 |
| Cgroup memory after reclaim, MiB  |         436 |             457 |         468 |

[Cold seed]: https://app.buildbuddy.io/invocation/11eb6f98-4870-4cde-a1d4-ae4d6582254b
[Restarted API]: https://app.buildbuddy.io/invocation/e6f04007-cad8-4640-b03a-7c5cee87504f
[Fresh API]: https://app.buildbuddy.io/invocation/0936de9d-cbba-4152-b0f3-b8a27ee17ef7

The case interval spans the first `system_test.case` start through the last
case end. The remaining process time includes startup, diagnostics, shutdown
and reclamation. The restart spent 31.43 s certifying cleanup, including
10.09 s closing resources, then 5.83 s stopping K3s. After the last
case it took 21.11 s longer than the control. Guest execution itself was
7.50 s shorter. Subtracting the case interval from each process leaves
116.59 s versus 148.98 s, a 32.39 s difference outside the cases.
The guest speed difference and the control's 14.54 s virtualization
readiness wait can vary between runs.

The restart used a new K3s process and kept the original Kubernetes node,
system namespace and controller UIDs. The workload and collector namespaces,
PostgreSQL Pod, root Certificate and Secret, and storage class all had new
UIDs. Both retained-state cleanups released two workspace loop devices.
No cgroup OOM events occurred. All three measurements after reclaim fit the 512 MiB
target within the shared 2 GiB budget. The executor accepted the stopped
runner twice. The successful restart spent 10.45 s on the full EndpointSlice
probe, including creation and cleanup.

### Restart readiness

A [first seed](https://app.buildbuddy.io/invocation/98032249-78dc-4ac3-bcd7-98e3a1bde410)
passed both guest cases and reclaimed to 430 MiB. The
[next action](https://app.buildbuddy.io/invocation/f36b66d9-65b9-4dd2-ac31-251c2f6646e4)
reused that Docker runner and image store. It read the saved node as Ready,
but the five-second EndpointSlice creation check timed out before either
guest could start. The controller manager was still starting. The probe span
ended at 05:27:02.468 UTC and K3s logged token cache sync at 05:27:02.605.
The executor discarded the failed runner.

The new trial keeps the same create, reconcile and delete checks, allowing
45 seconds per operation during bootstrap. The probe exits as soon as each
condition holds. A reading of the saved node alone cannot confirm controller
readiness.

### Method

The [guest probe](stopped_guests_2026_12_26.patch) applies to `cd154d2a282`
with `git apply --unidiff-zero`. Use an isolated worktree and a unique recycling
key for each trial. Run the following command three times in sequence.

```bash
bbr test --nocache_test_results --flaky_test_attempts=1 \
  //agentplane/system_tests/suites:test_vm
```

Each new Docker runner starts at the seed. The next action on that runner
restarts the certified API. The third action uses the required fresh-API
path with the same image store, then requests disposal after measuring
reclaim. Check `recycled-runner.json` for the arm, runner ID and predecessor.
A different runner starts a new sequence. All three actions use the usual
disk-backed layers, in-memory Bolt metadata and 512 MiB reclaim target.

The scratch patch assumes a clean predecessor. It requires a clean
stop, a compatible image store, the same boot and infrastructure fingerprint,
matching Kubernetes identities, a new K3s PID and a successful EndpointSlice
reconciliation. It fails on a mismatch. Required CI would also need atomic
state publication, freshness and ownership checks, recovery from interrupted
cleanup and a bounded fresh-API fallback.

## Pod teardown diagnostics

Each A/B/B/A comparison ran on one worker with fresh workloads, one excluded warmup and
two arms per variant. The measured changes parallelize diagnostic reads while the node
and fixture resources are still available.

| Candidate                                                                                             | Mean resource close, s | Mean cleanup, s | Mean fixture lifecycle, s |
| ----------------------------------------------------------------------------------------------------- | ---------------------: | --------------: | ------------------------: |
| [Storage API reads](https://app.buildbuddy.io/invocation/e2e4722b-4b2a-45f0-b1e6-e33b5f560eee)        |            4.21 → 3.54 |   22.13 → 21.14 |             51.53 → 57.78 |
| [Public certificate reads](https://app.buildbuddy.io/invocation/216de8c9-70ad-4f21-8e56-d1b531bde23e) |            4.08 → 2.67 |   21.73 → 20.08 |             62.30 → 62.21 |

All five arms passed in each comparison. Both changes together passed the Pod platform
suite, certificate and executor persistence tests, and library build and lint. The
cleanup gains were under two seconds and startup varied enough to obscure them at the
fixture level. The candidates were set aside. [Combined verification](https://app.buildbuddy.io/invocation/8a2c39a4-3c1d-41e5-8d16-94c43b0195ee)

Retaining more Pod/MCP images would need a memory budget. In a recent warm action the MCP
suite reused its extra images and reimported nine shared images. The Pod platform suite
reused every declared image. The earlier removal experiment reclaimed about 1 GiB of
unpacked layers in one paired comparison. This evidence supports keeping the shared
family's current eviction policy. [Recent Pod and MCP action](https://app.buildbuddy.io/invocation/a0e0bd2d-8ba0-5550-965d-5a6ba4e4e8de) · [Earlier eviction trial](https://github.com/agentydragon/ducktape/pull/15215)
