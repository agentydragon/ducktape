# Restarting a stopped KubeVirt control plane

The required VM suite starts a fresh K3s API per action and can reuse the compatible
runner's stopped OCI store. A previous live baseline with two controllers scaled down
used 1.74 GiB of the shared 2 GiB paused-runner cap. This probe tests keeping the API
state on disk while stopping K3s, containerd and the workload containers. [Required route](../../../deployment/vm_fixture_architecture.md) · [Live baseline trial](https://app.buildbuddy.io/invocation/0e7e7e43-8160-40a9-8c9c-68edf740de8d)

## Probe

One KVM Docker TestRunner ran the three arms in order. The cold seed warmed the OCI store.
The fresh-API arm reset the API and reinstalled KubeVirt, Kyverno and PKI from the same
pinned inputs. The stopped-API arm kept the K3s `server/` directory after the previous
arm passed cleanup and stopped. It restarted K3s and ran the standard warm fixture setup
with the same infrastructure fingerprint. The test ran on `fd25d028e0f` plus a scratch
patch. It used a separate recycling key and requested runner disposal. Its workload
coverage is fixture startup and teardown. [Probe invocation](https://app.buildbuddy.io/invocation/c12cc711-7772-44d4-a0ff-037fbbf9d3c8)

## Result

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
The disposable runner skipped reclaim, so its memory after reclaim and cross-action
residency remain open. The receipt records exit status zero, a discard request and
zero cgroup OOM events.

The 31.17 s setup gain compares two warm OCI stores on the same worker. The required
route skips retained-state cleanup since it discards the API. The restarted arm spent
26.64 s in cleanup, including 7.13 s of resource close that the required route also
runs. Workload namespaces took 12.80 s and the collector namespace took 5.46 s.
The remaining 19.51 s of cleanup consumes most of the setup gain and leaves about
12 s on this accounting. Establish the required-route effect with a paired test that
includes both guests, normal teardown and actual runner reclamation. These single
warm arms exclude queue time and input staging.

Keep the required route until that comparison. A stopped API would also need a
durable clean-stop receipt, ownership and freshness checks, bounded recovery and a
fresh-API fallback on incompatibility that can keep the compatible OCI store.

The [scratch patch](stopped_control_plane_2026_12_26.patch) applies to `fd25d028e0f`
via `git apply --unidiff-zero`. Run in an isolated worktree with the normal devshell.

```bash
bbr test --nocache_test_results --flaky_test_attempts=1 \
  --test_arg=--discard-recycled-runner \
  //agentplane/system_tests/x/vm_kvm:test_stopped_control_plane_probe
```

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
