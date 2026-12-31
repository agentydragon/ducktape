# Agentplane system tests

These tests exercise a running Agentplane deployment: they create Environments through the app,
run Sessions on the harnesses, and check cross-component behavior and retained evidence. They
cover deployment behavior beyond what unit tests can establish; the egress contract is described
in [the egress spec](../egress/SPEC.md).

## Where things live

| Path                                  | Owns                                                     |
| ------------------------------------- | -------------------------------------------------------- |
| [`suites/`](suites/)                  | CI, manual and live test entrypoints                     |
| [`scenarios/`](scenarios/)            | Behaviors and assertions against a deployment            |
| [`driver/`](driver/)                  | Session, Environment, API, model and concurrency helpers |
| [`deployment/`](deployment/README.md) | Fixture charts, workloads and stack lifecycle            |
| [`k3s/`](k3s/README.md)               | Retained test node, bootstrap and networking             |
| [`vm/`](vm/README.md)                 | VM runtime, storage, guest image and evidence            |
| [`debug/`](debug/README.md)           | Dated investigations and evidence, with `k3s/debug/`     |

Offline tests stay beside the helper they exercise. The deployment guide owns stack setup and
artifacts; the VM guide owns guest details. The suite BUILD files and test modules are the source
of truth for exact case membership.

## Suite entrypoints

Each Bazel shard starts its own k3s fixture stack. Scenarios share a stack only when their
resource changes are compatible. `test_dispatcher` runs its cases serially because they change
the same Deployment. `test_dispatcher_crash` tests command delivery on a separate stack.
The fixture client presents the App service SVID for the Dispatcher RPCs.

| Target                                                                 | Coverage                                              |
| ---------------------------------------------------------------------- | ----------------------------------------------------- |
| `//agentplane/system_tests/suites:test_pod`                            | App-backed Pod Environment scenarios                  |
| `//agentplane/system_tests/suites:test_pod_storage`                    | Native Pod workspace replacement and Session deletion |
| `//agentplane/system_tests/suites:test_pod_platform`                   | Native Pod workload trust, Egress and CLI routes      |
| `//agentplane/system_tests/suites:test_dispatcher`                     | Dispatcher wake and controller succession             |
| `//agentplane/system_tests/suites:test_dispatcher_crash`               | Peer recovery after Runtime admission                 |
| `//agentplane/system_tests/suites/mcp:test_services_central`           | Native central-sampler service paths                  |
| `//agentplane/system_tests/suites:test_vm`                             | Required Claude and Codex VM scenarios on hosted KVM  |
| `//agentplane/system_tests/suites:test_vm_tcg`                         | Same VM cases on managed QEMU, manual comparison      |
| `//agentplane/system_tests/suites:test_real_model`                     | Real-model egress and Kubernetes account access       |
| `//agentplane/system_tests/suites:test_vm_manual`                      | Manual VM storage, ownership and suspend/resume cases |
| `//agentplane/system_tests/suites:test_vm_oom`                         | Manual Codex tool-OOM survival probe                  |
| `//agentplane/system_tests/suites:test_vm_profile`                     | Manual tool-OOM probe with guest profiling            |
| [`//agentplane/system_tests/x/vm_kvm:test_vm_kvm`](x/vm_kvm/README.md) | Cold KVM comparison, manual                           |

The Pod platform suite deploys Environments, Dispatcher, Actions, Egress and PolicyService for
trust, CLI reads and command box issuance.

See [CI executor routing](../../devinfra/ci/README.md#where-bazel-ci-runs-tests) for pool selection and the paired evidence.
The [VM fixture comparison](deployment/vm_fixture_architecture.md) summarizes the required route and
measured cache trials. Open experiments and revival gates live in the
[comparison plan](plans/vm_fixture_comparison.md).

`test_vm_tcg`, `test_vm_manual`, `test_vm_oom`, `test_vm_kvm` and `test_vm_profile` carry the `manual` tag. The staging check
[`test_session_latency`](suites/live/test_session_latency.py) carries both `manual` and `no-remote-exec`.
See the [live-test instructions](#running-live).

Pod, MCP Actions, and VM harness cases use the same bounded batch runner. Pytest selection determines
which callbacks run; each pytest item reports its own result and traced execution time. Fixtures
own shared deployment/model-server lifetime, while each callback owns its clients, guests, and
cleanup. The storage case owns a separate stack with no other Environments. A case's timeout bounds its own coroutine,
even while pytest is awaiting a different case.

`case_timeout(seconds)` starts with the scenario, after shared deployment setup. It is separate
from pytest's process-budget watchdog, which still covers setup, execution and teardown within
the Bazel deadline. Batched targets use `junit_duration_report=call`: testcase durations contain
the actual concurrent callback time (including its owned cleanup), while JUnit's suite duration
retains total elapsed time. Pytest's `--durations=0` reports the separate setup/call/teardown
durations; shared setup and teardown appear against the items that request/finalize the fixture.
Concurrent testcase durations can sum to more than the suite's wall time.

The common [`conftest.py`](conftest.py) owns shared tracing, harness selection and scripted-model
fixtures. App-backed tests explicitly load [`app_fixtures.py`](app_fixtures.py) for App clients,
model discovery and warmup, per-scenario resources and App Environment ownership. The neutral [`environment.py`](driver/environment.py)
contains the backends tests launch on and the launch callable type. App lifecycle behavior lives in
[`app_environment.py`](driver/app_environment.py), with its focused tests in
[`test_app_environment.py`](driver/test_app_environment.py) (`//agentplane/system_tests/driver:test_app_environment`).

The Pod batch has four sequential workers, each owning one lazily created Environment.
For matched concurrency experiments, override the slot count with
`--test_env=AGENTPLANE_POD_CASE_LIMIT=2` (or another positive count). Claude and Codex
open separate Sessions on that same Environment. Protocol cases reuse their worker's Environment; a
fresh-guest case deletes its worker's cache before creating its own guests. Current nonexclusive
cases, including auxiliary impostor guests, need at most two Environments per worker. Failed guest
cleanup aborts the batch before further allocations.

For current test names and arguments, inspect the suite modules, such as
[`test_pod.py`](suites/test_pod.py) and [`test_dispatcher.py`](suites/test_dispatcher.py). Scenario modules are libraries called by suite
entrypoints; helper unit tests live beside their implementation. Use the [deployment
README](deployment/README.md) for stack behavior and the [VM Environments guide](deployment/README.md#vm-environments)
for VM image layout and lifecycle.

## What needs a running cluster?

Use the [test tiers](../docs/test_tiers.md) for new cases. In the scripted Pod suites,
keep a cluster case only for the part of the contract that crosses these boundaries:

- [Pod cases](suites/pod_cases.py): route both harnesses through the Pod proxy, then grant
  policy on the same live Pod. The preset case checks queuing a Session while the Pod is gone.
  The two-harness case checks that the replacement renews the runner credential, resumes each
  harness with only its own context and preserves Codex's standing instructions. The
  [Runtime instruction tests](../env/e2e/test_instructions.py) force automatic compaction after
  quiescing and restarting the Runtime under a new incarnation. The idle case covers a separate
  replacement. The Dispatcher roll case runs alone first. A live Session keeps its
  Pod, workspace and History while old and new Dispatcher Pods are Ready together. The [dispatcher CLI component test](../controlplane/session_dispatcher/test_workload_cli.py)
  covers listing, creation authority and receipt replay after grant removal with a registered workload SVID.
  Messages between Environment identities are host tests:
  [TestIdentityWorkloadMessagesASessionOnlyWithItsGrant](../controlplane/session_dispatcher/dispatcher/mailbox_integration_test.go)
  sends under a Session `send_inbox_message` grant with workload SVIDs, and
  [TestMailboxNoticeWorkerSubmitsOneNoticeForAppendedEntries](../controlplane/session_dispatcher/dispatcher/mailbox_integration_test.go)
  queues its notice as one Session input.
- [Platform](suites/test_pod_platform.py): present wrong-issuer leaves at deployed listeners,
  exercise CLI and command-box SVIDs, and delete a cert-manager Secret. The command box reads
  through an impersonated Kubernetes account at the real API server. Sharing an account and
  losing it is [TestTwoIdentitiesActAsOneAccountUntilOneLosesItsUseRule](../egress/internal/proxy/gate_test.go);
  a standing registration and its revocation are
  [TestAStandingWorkloadIsRecordedWithoutASourcePod](../egress/internal/proxy/gate_test.go).
  [Storage](suites/test_pod_storage.py) checks mounts across Pod replacement and volume retention across deletion.
- [Deletion](scenarios/session_deletion.py), a case of the storage suite, uses admission policy to hold a quiesced Pod.
- [Dispatcher](#dispatcher-queue-and-replicas): replace the owner after Runtime admission,
  rebind a stopped Environment and check opt-in wake with a new incarnation. Ordinary admission belongs to
  [TestOnlyRunnerAdmissionRecordsAdmission](../controlplane/session_dispatcher/internal/store/store_integration_test.go).
- [Session delegation](scenarios/session_delegation.py): create and drive another Identity's Session
  from a Pod through the workload CLI. Keep a subscribe/read/ack round trip there;
  [TestSubscriptionLifecycle](../controlplane/session_dispatcher/dispatcher/subscriptions_integration_test.go)
  owns retry identity and [TestOwnerAndLostReceipt](../action_service/internal/subscriptions/provider_test.go)
  checks ordered Action events, routing and recovery across workers.
- [Central sampler](scenarios/central_sampler.py): replace the executor Pod while the sampler stays
  fixed. A sampler killed mid-turn runs on the host in
  [`test_sampler_crash`](../sampler/test_sampler_crash.py). Runtime proxy outages (roll, crash, resume budget exhausted,
  exec-server lost meanwhile) run on the host in
  [`test_runtime_proxy_outage`](../sampler/test_runtime_proxy_outage.py). Test retries and
  forbidden dispatch directly in
  [TestReconnectBudgetExhaustionIsNotDispatchedAndKeepsRetainedSession](../sampler/internal/executor/transport/transport_test.go).

## Behavior-specific anchors

- Workload Echo execution, Action argument matching and binding expiry are exercised by
  `//agentplane/action_service/cmd:no_kube_startup_test` using a registered workload SVID,
  PostgreSQL, and a loopback MCP tool. The `test_pod` Session delegation case covers native harness CLI calls
  through PolicySet grants. The App process suite tests operator decisions.

- [`bridge_test_cases.py`](../app/bridge_test_cases.py), run once per harness, checks concurrent typed History readers,
  cursor resume, command identity, and turns that complete without a reader. These cases use the App
  process fixture and a real Runtime with envtest, outside k3s. History can settle
  streamed deltas, so readers apply reported corrections and compare the retained archive.
- [`suspend_resume.py`](scenarios/suspend_resume.py) checks that a new Environment incarnation keeps
  the same storage and archived event prefix while native Sessions continue. Restart and attach
  failure boundaries belong to `//agentplane/env/e2e:test_restart` and `//agentplane/env/e2e:test_attach`.
- The Pod suite also checks explicit resume after idle suspension: the Environment UID stays fixed, its
  Pod is replaced, and a prior failed turn remains retained before a new command is sent.
- `//agentplane/mcp_edge/cmd:external_actions_integration_test` checks external MCP delegation
  without an App process or Kubernetes. The sampler gateway process suite drives native and central
  child Sessions through the real `agentplane` CLI and workload sidecar.
- [`dcr.md`](dcr.md) covers external-client dynamic registration: the SDK component test
  `//agentplane/mcp_edge/internal/authserver:sdk_dcr_test` and the App's Connection consent and denial test.
- `Agent.run` returns only after a completed turn. Non-completed statuses and a failed command or
  harness launch stop the case before assertions about tool effects; it does not replay admitted input.
- Pod protocol cases create fresh Sessions, HTTP streams and model-request queues while reusing
  their worker's Environment. Queue checks finish before another case uses it; a failed or cancelled
  case discards it. Worker teardown deletes any cached Environment before the shared deployment stops
  ([`test_pod.py`](suites/test_pod.py), [`pod_worker.py`](suites/pod_worker.py),
  [`pod_cases.py`](suites/pod_cases.py)). When cancellation interrupts a Pod scenario, the worker
  snapshots Runtime status and Session views in `test.outputs/pod-interrupted-<environment-uid>.json`
  before deletion. The reads run concurrently with a ten-second deadline each. A failed read leaves
  its error type alongside the evidence that was available.
- Test markers must agree with the selected stack backend; deployment setup rejects scripted-model
  cases on the real-model stack and vice versa ([`pytest_plugin.py`](deployment/pytest_plugin.py)).

## Model and egress evidence

Model-driven scenarios use either a scripted model served by the scenario or the real-provider
`test_real_model` stack. A scripted result demonstrates the harness-to-scenario path, not external
provider acceptance. The real standing-instructions case uses a marker absent from its prompt and a
control Session with the same prompt but no instructions; the instructed reply must contain the
marker and the control reply must not. Run it without k3s in the [native harness fixture](../env/e2e/test_live_instructions.py)
with `bbr test //agentplane/env/e2e:test_live_instructions --test_tag_filters=live_openai_api`. Real-model tests receive
`OPENAI_API_KEY` as a BuildBuddy test secret and carry the `live_openai_api` tag; do not print or
save credentials ([`test_real_model`](suites/BUILD.bazel)).

For proxy behavior, compare the agent's report with the Egress decision history. The report says
what the agent claims to have done; a proxy decision records what the proxy admitted. The egress
scenario checks both, including a private ConfigMap read through the proxy using a fixture ServiceAccount credential
and a denied request to an unlisted host ([`egress.py`](scenarios/egress.py)). For absence checks,
require an executed command's explicit verdict; a model refusing to print a secret is not proof of
absence. The egress case checks the random ConfigMap value as well as proxy decision history.

## Central sampler

The [Pod resume scenario](scenarios/central_sampler.py) verifies that suspension removes the Pod,
resume creates a new Pod with the same workspace, and History records the actual Pod UIDs.
Run setup, tool execution and retained History checks in
[the host gateway suite](../sampler/test_gateway_integration.py) and cross-Session interruption in
[the Sampler acceptance tests](../sampler/internal/acceptance/interrupt_test.go).
The [service guide](../sampler/README.md) covers the image and runtime contract.

The [Sampler Gateway integration test](../sampler/test_gateway_integration.py) stops History during
an active turn admitted by Dispatcher. It checks journal progress, backfill at the original cursor,
active projection, one settlement per command, and successful input after History returns.

The Pod suite also creates a native Session using a workload's own SVID: creation is refused
without an explicit environment `bind_session` grant, admitted with the exact Environment and
`boundIdentity:self` selector, and retains the Environment's live Identity. Retrying the exact creation
UUID after removing the grant recovers its receipt without creating another Session. The
`identity-bind-session.json` output records those checks. Dispatcher integration tests separately
cover delegated actor/creator attribution, grant revocation, concurrent rebind and receipt-only
creator scope across Identities.

## Dispatcher queue and replicas

The [Dispatcher PostgreSQL integration test](../controlplane/session_dispatcher/dispatcher/queue_recovery_integration_test.go)
queues a command while the Environment is stopped, drains the accepting Dispatcher, and
observes the original receipt and its eventual admission through a ready peer. Both replica
watches must see the terminal receipt when the Environment is later deleted.

The K3s mid-delivery crash case first verifies the queued command leaves a stopped Environment
unchanged. After resuming it, the test gates database settlement after Runtime admission, kills
the exact delivering process after kubelet observes Pod deletion, and observes recovery through
the ready peer after expiring the Session's PostgreSQL lease. The test checks the retained
attempt, one Runtime journal admission for that command ID, and a subsequent admitted command.
The real Environment identity probe rejects mutation while running and checks that a stopped
rebind cannot deliver commands using the retained Session's old Identity. The suite restores
Sessions to one replica. The Dispatcher wake suite covers opted-in app and GitHub Observer
submissions sharing a wake generation and graceful Pod replacement while a Runtime is live.

Shared Session polling lives in [`dispatcher_operations.py`](driver/dispatcher_operations.py).
Runner mount inspection, archives and cleanup evidence capture live in
[`environment_diagnostics.py`](driver/environment_diagnostics.py).

The [Dispatcher guide](../controlplane/session_dispatcher/dispatcher/README.md) owns the command delivery contract.

## Phase tracing

K3s suites use the shared [`tracing.py`](driver/tracing.py) tracer. New stages use it instead of
stopwatch logs. Completed driver spans flush immediately to `test.outputs/test-spans.jsonl`; a killed
test retains completed spans, but unfinished spans are absent. The test log's totals are inclusive,
so concurrent spans overlap. Use `test.xml` for the verdict.

Stack services and Runners export to `test.outputs/process-spans.jsonl`. The fixture-owned receiver
flushes each export immediately, but SDK batching can lose final spans if a process dies before it
flushes. Driver HTTP calls propagate trace context; asynchronous controller or Runner work may start
separate traces, which can be joined by `session.id`, `environment.uid` or the native Codex `thread.id`.

Use bounded identity and outcome attributes only: no credentials, headers, request bodies or model
content. Common case/scenario/readiness and cleanup spans separate Environment suspend acceptance,
effective suspension, delete acceptance and actual deletion
([`app_environment.py`](driver/app_environment.py)). See the
[deployment guide](deployment/README.md) for export paths and the [VM guide](vm/README.md) for retained
guest artifacts. VM journals live under `vm-artifacts/journals/<state-volume>/<machine-id>/`; inspect
or verify them with `journalctl --directory=<machine-id-directory>` or
`journalctl --verify --directory=<machine-id-directory>`.

## Running live

The two `suites/live` targets exercise staging and are marked `manual` and `no-remote-exec`. Run
them directly with `bazelisk` from a controlled NixOS host, devbox/VM or FHS-compatible container
that has the required kubeconfig and network access. Do not send their test process to a remote
runner: it needs the caller's Kubernetes identity and network path. Agent pods must use `bbr`/CI;
they do not have an approved runner with staging identity and connectivity. Keep remote execution
and caching enabled for other tests.

The default deployment is `https://agentplane-staging.allegedly.works` in namespace
`agentplane-staging`. Set `AGENTPLANE_SYSTEM_TEST_TOKEN` to an operator ID token accepted by the
target app; the live suite does not mint an app ServiceAccount token. Do not print or save credentials.

| Variable                           | Default                                      |
| ---------------------------------- | -------------------------------------------- |
| `AGENTPLANE_SYSTEM_TEST_URL`       | `https://agentplane-staging.allegedly.works` |
| `AGENTPLANE_SYSTEM_TEST_TOKEN`     | Required operator ID token                   |
| `AGENTPLANE_SYSTEM_TEST_NAMESPACE` | `agentplane-staging`                         |

Check the local seams before a long run:

```bash
command -v bazelisk kubectl
bazelisk version
kubectl config current-context
test -n "${AGENTPLANE_SYSTEM_TEST_TOKEN:-}"
```

The caller-supplied token must not be printed or saved. A Bazel module-loading failure is a caller's
Bazel/repository-rule issue, not a staging failure.

Run a staging Session latency check with:

```bash
bazelisk test //agentplane/system_tests/suites/live:test_session_latency --test_output=streamed --test_arg=-s
```

`test_session_latency` times a model turn and the cold and warm reads used to open its Session view; its
module docstring defines the stages and limits. The test writes evidence under `test.outputs/`.
A rerun replaces local outputs, so save evidence first if needed.

Use the first failure to choose the next investigation:

| Observation                              | Likely seam                                                               |
| ---------------------------------------- | ------------------------------------------------------------------------- |
| No `systest-*` Environment appears       | Bazel client, repository rules, kubeconfig or token setup                 |
| Environment never becomes ready          | Scheduling, image pull, runner startup or staging capacity                |
| App rejects the first API request        | Token audience, subject allowlist or app ingress                          |
| Turn hangs and decision history is empty | Environment proxy variables, proxy route or model ingress                 |
| Egress history denies an expected host   | Policy, binding or destination URL                                        |
| Assertions pass but teardown fails       | Cleanup or reconciliation; inspect the named Environment before rerunning |

Keep test output with proxy and app decision evidence. The transcript explains what the agent
attempted; decision history is authoritative for what the proxy served. Teardown watches the live
inventory until the created Environment's exact UID has effective `Suspended` mode before requesting
deletion. It rejects a replacement UID and does not reconnect a dropped watch; a delete acknowledgment
does not prove deletion completed ([`app_environment.py`](driver/app_environment.py)). After teardown, confirm no
`systest-*` Environments remain in the selected namespace (the command below uses the default). The
Dispatcher database holds the Environment records:

```bash
kubectl -n agentplane-staging exec svc/postgres-rw -c postgres -- psql -d session_dispatcher -tAc \
  "SELECT name FROM environment_records.environment_record WHERE namespace = 'agentplane-staging' AND name LIKE 'systest-%'"
```

A killed test process cannot run fixture teardown. The fixture cleans up Environments it created, but
a name prefix alone is not safe for an automated sweep because a user could choose the same prefix.
Add a suite-owned label or namespace before implementing that cleanup.
