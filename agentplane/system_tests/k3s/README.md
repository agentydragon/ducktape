# Retained k3s infrastructure

This package owns the node that a system-test deployment runs on: k3s startup and shutdown,
bootstrap, networking, pinned release loading, PKI controllers, and baseline compatibility and
cleanliness checks. `baseline.py` manages the retained node; `defs.bzl` selects its artifacts and
execution properties for each suite.

Application charts, databases, certificates issued for a particular run, the pytest deployment
adapter, and workload cleanup belong to [`deployment/`](../deployment/README.md). Optional
KubeVirt controllers, VM volumes and guest evidence belong to [`vm/`](../vm/README.md).

Retention requires the executor-injected `AGENTPLANE_K3S_EXECUTOR_PERSISTENCE=1` permission;
`AGENTPLANE_K3S_RETAIN_RUNNING=0` stops K3s between actions. The required KubeVirt suite can
[restart a certified API](../vm/stopped.py) from the runner's private disk. A missing, unhealthy, dirty
or incompatible baseline rebuilds cold. Infrastructure fingerprints
cover [server launch and Pod egress](server.py), the API audience, bootstrap, iptables,
[release application](release_manifests.py), cleanup helpers, rendered infrastructure and pinned
images. Keep daemon configuration in `server.py` and PKI installation writes in `release_manifests.py`.
Changes to PKI waits, diagnostics and stopped-store preparation do not invalidate a running server.
For an incompatible lifecycle change outside those helpers, bump the version in `baseline.fingerprint`.
Snapshot publication uses BuildBuddy's default save policy.

For stopped, recycled KubeVirt fixtures, containerd keeps blobs and snapshots on disk and its Bolt
metadata on a 64 MiB tmpfs inside the runner. A missing mount or database forces a cold rebuild of
the whole store, even after a clean stop. The `system_test.image_store.prepare` span records reuse
and storage choices. See `storage/*/filesystems.txt` for mount usage.

A stopped baseline is eligible for 24 hours from its original cold start. It requires a matching
infrastructure fingerprint, a clean image store with its original mounts and database, and a clean
shutdown after certifying workload and volume cleanup. The preceding action's successful exit and
absence of a discard request must match the owner in `stopped.json`. The next action consumes that
file before touching the API. A stale or interrupted handoff starts a fresh API and may still reuse
compatible images. The live daemon ownership marker remains separate.

A warm attach checks that the EndpointSlice controller can reconcile a new headless Service,
then confirms that the probe objects are gone. A restored Node can report Ready from its previous
boot. A restarted controller has up to 45 seconds to create the slice, compared with five for a live
attach. The restart also verifies the Node, kube-system namespace, PKI, KubeVirt and Kyverno identities
before creating workloads. A failed restart preserves `k3s-restart-failed.log` and starts a fresh
API once, only after successful shutdown. A cleanup failure fails the action and requests disposal.
Admin API reads alone can succeed after a runner
resumes with expired controller credentials. A failed live attach rebuilds the owned cluster and
preserves its logs under `retained-reuse-failure/`.

`AGENTPLANE_K3S_DATA_DIR` can select an absolute data directory and participates
in compatibility checks. Docker recycling experiments use a container-private
path so other actions cannot reset a paused runner's live state through the
worker's shared image-cache mount. `discard_executor_runner()` requests removal
of the current authorized BuildBuddy runner after output upload.

### Diagnosing cold starts

Check `system_test.k3s.baseline.open` in the
[deployment traces](../deployment/README.md). [`open_baseline`](baseline.py)
sets `persistence.outcome` only after a successful open. On error inspect
the span and `persistence.reason`. Compare `persistence.fingerprint`,
`persistence.previous_fingerprint` and `persistence.previous_state`.

- Clean mismatch → compare both sets of fingerprint inputs.
- Dirty marker, unhealthy server, changed identity or EndpointSlice probe
  failure → inspect cleanup and retained logs.
- Missing marker on a stable key → check executor and snapshot lineage.
  [Reuse census](debug/retained_baseline/baseline_reuse_census_2026_11_12.md)
  shows the limits of client-side evidence.

### Native image import profiles

Native containerd CPU and runtime profiles around guest image imports are opt-in. The strict
`AGENTPLANE_PROFILE_IMAGE_IMPORTS` test environment variable defaults to `0`; set it to exactly
`1` to collect them. Values other than `0` and `1` fail stack setup. Ordinary image import spans,
setup tracing, JUnit durations, watchdogs and failure diagnostics run with either setting.

On a cold baseline rebuild, the CPU and runtime captures each request 420 seconds and start before
the first baseline image import. On a warm baseline, the legacy guest image captures request 15
seconds for CPU and 5 seconds for runtime. An opt-in profile can therefore extend a normal short
fixture teardown until its requested window ends. If fixture failure closes it early, the client is
cancelled and sidecar metadata records `status: cancelled` and `complete: false`; the partial bytes
must not be treated as a completed profile.

The profile's native duration describes the sampler request. `capture_started_unix_ns` is the test
host wall-clock time immediately before launching `k3s ctr pprof`; the image-import phase timestamps
use the same host wall clock. The server does not acknowledge its sampling start, so phase offsets
measure overlap with the client request window rather than prove exact sample coverage.
`process_exit_observed_after_seconds` is when the test observes process exit and can lag sampling
completion while the scenario runs. `context_exit_wait_seconds` measures only the wait for that
process at context exit; it excludes output drain and metadata writes.

For example, collect the native profiles on a VM suite with
`bbr test --test_env=AGENTPLANE_PROFILE_IMAGE_IMPORTS=1 //agentplane/system_tests/suites:test_vm`.

See the [deployment guide](../deployment/README.md) for the composed lifecycle, image handling,
diagnostics and suite behavior, and [persistence evidence](debug/retained_baseline/k3s_persistence.md) for the
original measurements.
