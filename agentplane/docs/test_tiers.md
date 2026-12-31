# Test tiers

Decided by the operator, 2026-10-21. A test runs in the cheapest tier that has the real thing it depends on.

| Tier      | What is real                                                                                                                                                       | What it tests                                                                                                         |
| --------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------- |
| Unit      | the code, in process                                                                                                                                               | pure logic                                                                                                            |
| Component | one service, PostgreSQL in Docker, an envtest API server ([`kubernetes_apiserver.py`](../testing/kubernetes_apiserver.py) mints Pod-bound tokens), real neighbours | RBAC, watches, admission, token review, a service's API and storage; a neighbour is faked only to inject a fault      |
| Harness   | the Go runner, Claude Code and Codex, a scripted model                                                                                                             | harness protocols, Codex code mode included                                                                           |
| System    | the [k3s stack](../system_tests/deployment/README.md) with the scripted model                                                                                      | behavior requiring Kubernetes, such as Pod replacement, PVCs, deployed network policy or workload identity; CI on PRs |
| Live      | a deployment with real models                                                                                                                                      | only where the model's behavior is under test ([system tests README](../system_tests/README.md))                      |

Use host processes for multi-service tests unless the behavior requires Kubernetes. A test that
only needs the API server can use envtest. Reserve k3s for cases that need a running cluster,
and keep assertions about protocol behavior in the cheaper tier.

The System tier's k3s fixtures stay single-replica; a two-replica nested k3s roll and the associated RBE kernel change are waived.

## k3s targets

Keep cases that need a running cluster (Pods, PVCs, deployed policy) in separate Bazel targets.
Put new cases that can run without the cluster in a cheaper target. When touching a k3s target,
move any such cases out.

The KVM suite uses Rai's constrained self-hosted BuildBuddy pool (`test.Pool=kvm-vm`,
`test.use-self-hosted-executors=true`). The Pod, Dispatcher and MCP suites use managed executors.
`K3S_TAGS` adds `requires-network`; it does not select a pool.
See [execution properties](../system_tests/k3s/defs.bzl) and
[CI routing](../../devinfra/ci/README.md#where-bazel-ci-runs-tests).

## Timers and leases

Operator rule, 2026-12-23: a test never sits out a production-length timer (lease, claim, idle timeout,
expiry, backoff). Hardcoding a production value in the binary and sleeping past it in a test makes the
test an expensive sleep. In order of preference:

1. **Cause the condition directly** where the test still proves the same thing: expire the lease row or
   move the stored deadline, then wake the waiter through the path it already listens on. Examples:
   `TestEnvironmentOwnerTakeover` sets `controller_until` to now; the Dispatcher's `expireSessionLease` test
   helper ends a delivery lease; Go component tests use `testing/synctest` or an injected `Now`. One test of the real timer in the cheapest tier covers the duration itself (e.g.
   `postgres/lease`'s `TestExpiredLeaseIsTakenOverAndItsFenceRejected`).
2. **Otherwise make the duration a setting**, e.g. when the timer lives only in a process's memory.
   Render the production value for the deployment and a short one in the fixture. Validate the real
   constraint between related settings (a claim outlasts two writer passes), not a fixed floor.

A duration the test chooses itself, such as a bounded grant's lifetime, is as short as the step that
must finish before it allows.

## Session failure matrix

Use the named synchronization point before injecting a fault. Check recovery on the same
Session. A successful follow-up alone cannot prove what happened to the original operation.

- **Environment owner lost mid-write.** Component tests hand the Environment to a successor at each step:
  [TestLostPodCreateReplyAcrossRestart](../controlplane/environments/internal/controller/controller_test.go)
  (Pod create), [TestStaleEmptyWorkloadCannotUnbindSuccessor](../controlplane/environments/internal/controller/controller_test.go)
  and [TestWriterLossDuringCredentialRevocation](../controlplane/environments/controlplane/writer_test.go)
  (credential bind and revoke), [TestLostQuiesceReplyAcrossLeaderChange](../controlplane/environments/internal/controller/controller_test.go)
  (quiesce) and [TestADeletionRequestKeepsTheRecordUntilRemove](../controlplane/environments/internal/recordstore/writes_integration_test.go)
  (removal). [TestScopedWriterHandoff](../controlplane/environments/controlplane/catalog_test.go) checks that
  a lost database connection frees the writer. On k3s, `test_controller_succession_preserves_runtime`
  replaces the owning replica with a live Runtime, and `test_dispatcher_crash` kills it mid-delivery.
- **Dispatcher lost after admission.** [test_replica_dies_after_runtime_admission_and_peer_recovers_session](../system_tests/suites/test_dispatcher_crash.py)
  holds settlement in PostgreSQL until the delivering Pod is killed. The peer's receipt
  must match the single admission in the archived Runtime journal. A second command must
  advance its cursor. This tests command admission, not exactly-once external execution.
- **Gateway lost during execution.** [test_live_read_resumes_across_runtime_proxy_outage](../sampler/test_runtime_proxy_outage.py)
  rolls or kills the Runtime proxy during a dispatched read. Check the read resumes the same
  native session, one marker append and the next input. [TestMutationsAreNeverReplayedAfterLostReply](../sampler/internal/executor/transport/transport_test.go)
  covers the ambiguous mutation reply on the host.
- **Sampler lost with a pending tool.** [TestRestartSettlesLiveJavaScriptAndContinues](../sampler/internal/acceptance/code_mode_test.go)
  waits for a yielded cell to append a marker, then restarts the service. Check committed
  loss, unchanged event prefix, one effect and a completed next turn.
  [test_sampler_crash_settles_live_work_once_and_continues_the_turn](../sampler/test_sampler_crash.py)
  kills the sampler during the active turn and checks abandonment ordering and the History feed.
- **History unavailable.** [test_gateway_shell_patch_and_history_survive_executor_loss](../sampler/test_gateway_integration.py)
  stops History with a turn active. Finish the turn, restart History and compare its backfill
  with the exact sampler event suffix before submitting more input.
- **Executor replaced after suspension.** [test_pod_central_sampler_exec_resumes_after_environment_suspend_resume](../system_tests/suites/mcp/test_services_central.py)
  requires a new Pod UID under the same Environment and records the incarnation transition.
  [two_harness_sessions_keep_their_context_after_environment_suspend_resume](../system_tests/scenarios/suspend_resume.py)
  checks credential replacement, the archived prefix and each resumed conversation.
- **Interrupt during notification delivery.** [TestInterruptDiscardsQueuedNotifyOutput](../sampler/internal/acceptance/interrupt_test.go)
  holds the provider request until a cell notification is durably queued. Interrupt, restart
  and check for exactly one discard record and no stale notification in the next turn.
  This is sampler cell delivery, separate from the Dispatcher mailbox.

Two related fences have their own host tests.
[TestAnyServerReplicaObservesAndCallsOneRuntime](../controlplane/environments/runtimeproxy/runtime_observer_test.go)
calls the production Runtime listener with stale Environment, incarnation and boot metadata and checks that
neither its Runtime nor its Executor handler runs.
[TestSessionWakeCannotBypassCancelledCommandAssessmentAfterRestart](../controlplane/session_dispatcher/dispatcher/wake_integration_test.go)
recreates the delivery worker and checks that a later notice cannot bypass the
cancelled command's wake assessment.
