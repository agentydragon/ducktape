# Hosted RBE k3s persistence · 2026-11-01

**Selected pairs.** Warm setup was 71–78% shorter across five non-VM suites. Retaining PostgreSQL showed no additional benefit.
See [natural exposure](baseline_reuse_census_2026_11_12.md) for a separate
sample. Neither measures fleet hit rate, eviction or end-to-end CI savings.

These are historical hosted targets. For today's pools, retention and
cleanup see [deployment](../../../deployment/README.md) and
[k3s](../../README.md). In particular,
[`test_vm`](../../../suites/BUILD.bazel) now retains only the image store.

## Classifying a warm attach

- Require matching boot ID, k3s PID/start, node and `kube-system` UIDs and
  four PKI Deployment UIDs. VM trials also matched six KubeVirt/Kyverno
  resource UIDs. Restoring a VM or retaining images alone counted as cold.
- Require fresh application namespace, PostgreSQL Pod, root Certificate,
  root Secret and collector namespace UIDs. Fresh model endpoints, MCP
  fixtures and VM workspace storage. Check cleanup before certifying reuse.
- Separate physical executions from logical tests. A passing result may
  hide a lost runner. Fixtures and setup times below are per action.

## Non-VM pairs

`4a190b1991a0748884e0431d84371901c1074f52` · [Cold wave](https://app.buildbuddy.io/invocation/8752f1b1-ad4d-412f-a7f2-dccbe85a0f71)
failed on VM. All five non-VM pairs passed identical JUnit cases without
skips. [Pod, Dispatcher and real-model](https://app.buildbuddy.io/invocation/e7fcb343-9437-495a-97fa-1815a9631a4b) and [MCP](https://app.buildbuddy.io/invocation/544152d9-3e5f-4882-8c0a-6c0077aecc40)
repeats matched cold seeds. Pod and Dispatcher reused an MCP Actions seed.
The five fresh UID fields differed across all ten actions. Cleanup passed.
TestRunner wall fell 32–40% in these pairs. Worker and cache differences
limit causal attribution.

| Suite        | Cases per action | Cold setup | Warm setup | Cold TestRunner wall | Warm TestRunner wall |
| ------------ | ---------------: | ---------: | ---------: | -------------------: | -------------------: |
| Pod          |               13 |    141.7 s |     37.6 s |              329.5 s |              224.6 s |
| Dispatcher   |                3 |    136.6 s |     39.6 s |              264.2 s |              167.3 s |
| Real-model   |                4 |    146.1 s |     40.3 s |              286.7 s |              189.6 s |
| MCP Actions  |                5 |    176.2 s |     39.1 s |              352.4 s |              212.3 s |
| MCP Services |                5 |    196.1 s |     51.8 s |              349.9 s |              213.7 s |

## VM teardown and final wave

Profile and manual VM bodies passed, then teardown mistook Kyverno
ClusterPolicy deprecation warnings for surviving resources.
`4e5ce89345f5a547d158f6420666aa5c62ee55fc` checked stdout separately
from stderr. Successful cleanup still logged the warnings.

[Repaired wave](https://app.buildbuddy.io/invocation/fd9d3fc8-81f8-44af-a21c-2cf7d798a178) · normal/profile rebuilt cold on the new
fingerprint with digest-addressed images retained. Setup 95.0/95.5 s,
TestRunner 374.2/368.2 s. Each released three loop devices.
Manual VM hit the PVC failure below.

[Final wave](https://app.buildbuddy.io/invocation/a690a9d1-34b8-4b9a-ada6-2689937e3f83) · same repair, 35 JUnit cases, no failures,
errors or skips. 863 s includes manual and live targets. Each batch case
ran three concurrent scenarios. Profile used its image defaults without
`AGENTPLANE_VM_NATIVE_PROFILE=1`.

| Suite        |   Cases | Baseline outcome                       |   Setup | Successful TestRunner wall |
| ------------ | ------: | -------------------------------------- | ------: | -------------------------: |
| Pod          |      13 | Cold rebuild                           |  71.2 s |                    256.5 s |
| Dispatcher   |       3 | Cold rebuild                           |  80.6 s |                    203.6 s |
| Real-model   |       4 | Cold rebuild                           |  65.2 s |                    192.2 s |
| MCP Actions  |       5 | Cold rebuild                           |  71.4 s |                    244.6 s |
| MCP Services |       5 | Cold rebuild                           |  74.7 s |                    235.0 s |
| VM           | 1 batch | Warm                                   |  38.6 s |                    303.8 s |
| VM manual    |       3 | Warm                                   |  41.6 s |                    857.7 s |
| VM profile   | 1 batch | Cold fallback after a physical failure | 123.0 s |                    560.4 s |

Non-VM boots survived but helper changes invalidated fingerprints and
replaced k3s/PKI identities. Normal and manual VM matched the repaired
normal seed. Profile passed cold after a separate physical failure, so
warm profile reuse remains unproven. All eight cleanups passed with
distinct fresh UID fields. Each VM used a new StorageClass and released
three loop devices.

### Failures hidden by later passes

- **Manual VM.** A 10 s PVC-list read timeout killed the provisioner
  after the first storage case. Two unbound claims hit 300 s readiness
  waits. Teardown exposed the worker error and left the baseline dirty.
  [Bounded list retries](../../../vm/block_storage.py) followed in
  [#16201](https://github.com/agentydragon/ducktape/pull/16201). Surface
  terminal failures promptly. Preserve claim UID checks and never replay
  uncertain PV creation.
- **Normal VM.** After a status-14 physical failure without JUnit, another
  execution passed its scenarios but failed [boot evidence](../../../vm/guest_logs.py).
  The monitor notified systemd, then exited 1 without a readiness receipt.
  The reporter saw the failed unit. The console lacked the receipt itself.
  Need guest command diagnostics for the gap. The later stdout fix runs
  after boot validation.
- **Original normal and final profile VM.** `serverLogs.vm_log_tail.txt`
  showed Linux 5.15 scheduler faults, panic, then Firecracker exit.
  `error pausing VM` and the refused socket followed during
  [output sync](https://github.com/buildbuddy-io/buildbuddy/blob/acaf608b95780c2b0681b0205182c38bf5b6237d/enterprise/server/remote_execution/containers/firecracker/firecracker.go#L3307-L3355). Both actions later returned logical results.
  No proof of a save failure or persistence cause. The
  [kernel follow-up](../../../../../devinfra/buildbuddy/debug/2026_11_02_scheduler_kernel_panic.md) found two more crashes,
  including a fresh boot. Faulting instructions match the vulnerable
  implementation. Exact corruption and hosted rollout need provider evidence.

### Reproduction and rollout evidence

Historical `bbr test --config=ci --test_tag_filters= --nocache_test_results`
on `//agentplane/system_tests/suites:` targets `test_{pod,dispatcher,vm,vm_manual,vm_profile,real_model}`
and `suites/mcp:test_{actions,services}`. Final wave added
`--test_arg=--log-cli-level=WARNING`. Real-model needed `OPENAI_API_KEY`.

- `0e453d3e5a7b1b6124481cf93b106ec9dadd061a` · [Eight targets and library checks](https://app.buildbuddy.io/invocation/4fd95865-e48a-496b-b099-972f9935283a),
  [lifecycle and 13 Pod cases](https://app.buildbuddy.io/invocation/0e1d24b8-9d8e-483a-922f-c747862a32c5).
- `4994d4f86a4f9c8b84eb7aeeae3d8a47211df6ab` · [Merge CI](https://app.buildbuddy.io/invocation/5ca7fb3e-a586-5644-9092-692289673982)
  rebuilt cold. Pod, Dispatcher, VM and MCP Actions, Services, Delegation
  and Parent Delegation all recorded cleanup in `persistence-suite.json`.
  VM released three loops. This predates the executor permission gate.
- [Executor override](https://github.com/buildbuddy-io/buildbuddy/blob/acaf608b95780c2b0681b0205182c38bf5b6237d/enterprise/server/remote_execution/executorplatform/executorplatform.go#L343-L355) · hosted `bb execute` injected
  `AGENTPLANE_K3S_EXECUTOR_PERSISTENCE=1` only with the property. Lifecycle
  permission, no security attestation. One fallback restored a retained
  snapshot despite a recycling-key header override. A live kubelet kept
  a Pod cgroup busy. The diagnostic rerun stopped the exact marker owner,
  removed its Pods and marker, then started and stopped a fresh server.

## PostgreSQL reuse: no measured benefit, removed

[Five actions](https://app.buildbuddy.io/invocation/7729cdcc-b174-488a-85ef-71c26683d01b) · 13 cases each passed at
`59a66d10cad8e9f672a5471ced8de756e1af01cb`.
Verifying the retained server took ~1 s, resetting seven databases 3–4 s,
LLM ingress readiness 23–25 s. [Original experiment](https://github.com/agentydragon/ducktape/blob/c57ec9ebe9d81271c5a295c37407d6daa8f00ff0/agentplane/debug/k3s_persistence_spike.md).

| Retained        | Warm setup (s)  | Warm TestRunner (s) |
| --------------- | --------------- | ------------------- |
| k3s and PKI     | 42.572 / 39.954 | 233.994 / 220.454   |
| Plus PostgreSQL | 45.001 / 42.998 | 243.190 / 230.097   |

Too few pairs to infer a causal regression. Keep this result scoped to
the full Pod fixture.

## Snapshot experiments

### v1–v5 · process lifetime and cleanup

- v1 restored an older seed twice. v2 advanced lineage with remote saves
  but [Bazel 9.2 process-group cleanup](https://github.com/bazelbuild/bazel/blob/9.2.0/tools/test/test-setup.sh#L280-L283) killed k3s.
  v3 detached the server and matched live identity across two bare API
  actions under default policy (32.731/12.827 s).
- v4 passed 13 Pod cases. Cert-manager GC raced explicit CertificateRequest
  removal. Teardown failed and a local snapshot retained a dirty marker.
  v5 used idempotent deletion and a new key.

`de5f671002f516e952c3dfafcbf06659a4bc731b` · historical target only.

```sh
bbr test --config=rbe --config=ci --test_tag_filters=-live_openai_api --nocache_test_results --test_output=all //agentplane/system_tests/suites:test_pod_persistence_spike
```

| Full Pod action | BuildBuddy invocation                  | Cases     | Stack setup span | TestRunner wall | TestRunner CPU | Peak memory |
| --------------- | -------------------------------------- | --------- | ---------------: | --------------: | -------------: | ----------: |
| Cold            | `7ef08fcc-d50a-402a-bef7-f54fb1e3f8c8` | 13 passed |         109.43 s |       285.051 s |      693.425 s |    4.934 GB |
| Warm            | `182acac7-a360-4f2e-9818-2eb8860e209a` | 13 passed |          35.54 s |       214.168 s |      465.318 s |    4.991 GB |

Both clean. Setup fell 73.89 s, wall 70.883 s. Queue 0.060/0.058 s,
preparation 1.411/0.236 s. Warm `lastExecutedTask` named the cold seed.
Same worker `891471c9-f4e0-4c51-8a39-87e493a92c02` and VM
`4a52b958-2a4e-4a92-80c7-8de2fad63766`. Local-only seed, so changed
inputs repeatedly rebuilt cold under the same key.

### v6 · refreshing a changed fingerprint

Manual trial only. `allow-remote-snapshots=true`,
`remote-snapshot-save-policy=always`, `snapshot-read-policy=newest`.
[Save gates](https://github.com/buildbuddy-io/buildbuddy/blob/acaf608b95780c2b0681b0205182c38bf5b6237d/enterprise/server/remote_execution/containers/firecracker/firecracker.go#L1439-L1527) reject restored local-only updates before
policy evaluation. [Manifest selection](https://github.com/buildbuddy-io/buildbuddy/blob/acaf608b95780c2b0681b0205182c38bf5b6237d/enterprise/server/remote_execution/snaploader/snaploader.go#L503-L566) can still use a local
manifest. Concurrent revisions can replace a seed. Compatibility still
depends on the fingerprint. Public BuildBuddy source
`acaf608b95780c2b0681b0205182c38bf5b6237d`, hosted revision unconfirmed.
[Reuse is best effort](https://www.buildbuddy.io/docs/rbe-microvms/#preserving-microvm-state-across-actions).

[Lifecycle probe](https://app.buildbuddy.io/invocation/1d31b8ce-0af9-424d-8708-de21087320de) · one case, 67.698 s. Post-start identity
failure stopped the process without a marker. Clean attach preserved it.
Dirty state with a leaked namespace, changed inputs and a dead server
rebuilt cold. A forged PID marker spared the unrelated process.

Bare cross-action probe · B changed only a comment in `certificates.py`.
Same recycling key, VM and properties. B's actions shared an action digest.
All three uncached executions passed one case each. Native lineage linked
cold B to A, warm B to B. `savedRemoteSnapshot=true` didn't isolate save
completion, duration or bytes.

| Input | Invocation                                                                            | Result                                   | TestRunner wall |
| ----- | ------------------------------------------------------------------------------------- | ---------------------------------------- | --------------: |
| A     | [1d31b8ce](https://app.buildbuddy.io/invocation/1d31b8ce-0af9-424d-8708-de21087320de) | Cold, snapshot save reported             |        38.345 s |
| B     | [18adc39c](https://app.buildbuddy.io/invocation/18adc39c-0100-4a1f-8ef7-f84217432df7) | Changed input rebuilt cold               |        31.122 s |
| B     | [d91821fb](https://app.buildbuddy.io/invocation/d91821fb-d1ff-46e8-9e67-fea22f4d4942) | Warm, same process/cluster identity as B |        16.901 s |

### v6 · hardware partitions

| Full Pod action                 | Invocation                                                                            | Cases     | Setup span | TestRunner wall |
| ------------------------------- | ------------------------------------------------------------------------------------- | --------- | ---------: | --------------: |
| Cold seed                       | [430df10f](https://app.buildbuddy.io/invocation/430df10f-12dc-432f-ba75-acd071e21b11) | 13 passed |  119.027 s |       318.886 s |
| Concurrent run 1, cold fallback | [7326cb8f](https://app.buildbuddy.io/invocation/7326cb8f-c6c8-4982-92d1-3038f41a4c92) | 13 passed |   171.84 s |       363.312 s |
| Concurrent run 2, warm          | [7326cb8f](https://app.buildbuddy.io/invocation/7326cb8f-c6c8-4982-92d1-3038f41a4c92) | 13 passed |   24.994 s |       209.368 s |

`--runs_per_test=2` gave distinct runs on different workers, overlapping
209.368 s. Run 2 matched the seed's PKI and k3s identities and
`lastExecutedTask`. Run 1 had no prior task, different VM ID and snapshot
version. Fingerprint, platform hash and requested resources matched
(4000 milliCPU, 10,000,000,000 bytes RAM, 53,687,091,200 bytes free disk).

Read-only REAPI manifest comparison isolated `host_cpuid.family` as the
only differing serialized `VMConfiguration` field. Recomputed hashes matched
the workers. [Configuration](https://github.com/buildbuddy-io/buildbuddy/blob/acaf608b95780c2b0681b0205182c38bf5b6237d/proto/firecracker.proto#L31-L79) · [host identity](https://github.com/buildbuddy-io/buildbuddy/blob/acaf608b95780c2b0681b0205182c38bf5b6237d/enterprise/server/remote_execution/containers/firecracker/firecracker.go#L4469-L4475).

| Family                   | Configuration hash | [Repeat](https://app.buildbuddy.io/invocation/716dea8f-8867-4748-8d6d-4775ddc1dd6f) warm snapshot |    Setup | TestRunner |
| ------------------------ | ------------------ | ------------------------------------------------------------------------------------------------- | -------: | ---------: |
| 25 (cold run 1)          | `b506fa68...`      | `f91b6928...`                                                                                     | 42.572 s |    234.0 s |
| 26 (seed and warm run 2) | `ee99195a...`      | `136f284c...`                                                                                     | 39.954 s |    220.5 s |

After seeding both families, both repeats matched their respective seed,
overlapping 220.396 s. Each of the five full actions passed 13 cases with
distinct fresh-resource UIDs. The first three reported complete cleanup.

### v6 provenance

- Base `64f78edc9865201457ef8f1d151252283042c690`, patch A SHA-256
  `a9d9f47476535a045091080f02b31d7ba41e28f51c4a7d394f0a77a65014ee3f`,
  temporary patch B `fa88f7044c840a1988f0e2bb01a935eb8381b6107d935a4fa3a4b206bd50d905`.
- Repeat `27aa8b8733a975a079a3ad91bfe7515fcd841bfc` had matching
  Python/Starlark inputs. Preflights `5bb3fa76-aa90-459d-a342-5abceab6a1c6`
  and `b983915a-b0ac-4c2a-8f92-4c61b50c04b0` excluded manual tests and
  executed no TestRunners.
