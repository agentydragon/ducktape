# Sandbox Identity cutover, 2026-11-12

[Staging evidence](evidence.json) — release and rollback revisions,
serving digests, resource UIDs, grants, tool outputs, limits and cleanup.
[Current recovery procedure](../workload_authentication.md#environment-rollout-and-recovery)

## Release and reconciliation

[Switch #15742](https://github.com/agentydragon/ducktape/pull/15742) ·
[cleanup #15744](https://github.com/agentydragon/ducktape/pull/15744) ·
[switch release](https://github.com/agentydragon/ducktape/actions/runs/43194005237) ·
[cleanup release](https://github.com/agentydragon/ducktape/actions/runs/43194719868)

The planned holds never ran. GitOps advanced schema and configuration before
image publication, with an empty Sandbox inventory. This did not test continuity
of existing work. No database reset, archived sampler resume or rollback.

At 10:24 UTC all three Flux owners were healthy. The controller converged
despite resource-version retries and without ServiceAccount list access.
The Sandbox CRD exposed `spec.identity` and had no `spec.policySets`. The sampler
served its separate Identity-to-History fix.

## Live checks

The operator created each initial Identity and selected binding with Kubernetes
credentials. The app's `CreateEnvironment` facade launched the Pod and VM.
This bypassed browser OIDC Identity and grant creation. Both used the default
ServiceAccount with token automount disabled. No implicit grant or per-Sandbox
account appeared.

- **Pod.** The credential pinned the Identity and Pod UIDs. Kubernetes through
  egress identified `shared-diagnostics`. Pod reads succeeded and a dry-run
  Secret delete returned 403. Codex/Luna completed two turns with verified tool
  output. Suspend removed the Pod and credential but kept PVCs. Resume preserved
  the Sandbox and Identity UIDs, replaced the Pod and credential and completed
  another tool turn in the same Session. A fresh central sampler/Luna Session
  completed two tool turns.
- **Denials.** Direct Session creation returned `PERMISSION_DENIED`. The
  auto-approved caller-delegated Action failed with `EXECUTION_ERROR_KIND_BACKEND_REFUSED`.
  Neither created a child. Missing Identity failed before creation. A changed
  same-name launch preserved the original objects. CI alone exercised Identity replacement.
- **VM.** The same launch reached Ready and connected after the initial image
  pull exceeded the first observation window. The credential pinned Identity
  and VMI UIDs and projected the launcher Pod UID.

## Operator approval, cleanup and test transport

[Web repair #15860](https://github.com/agentydragon/ducktape/pull/15860)
reached both replicas and the public bundle. At 11:35:17 UTC the operator
approved the [original broker request](https://agentplane-staging.allegedly.works/#/actions/ca00e722-ec5b-46a1-a6a5-2e103f2f82d8).
The broker launched `environment-tools` with only basic Identity and shared
diagnostics grants. Its dual-owned launcher binding allowed the parent only
`orchestration_v1/list_sessions` for the exact Sandbox name and UID. That
request matched the rule and returned an empty list. Broker authority was
independent of the denied direct and delegated calls.

App suspension and deletion removed all three test Sandboxes. Their separate
Identities survived until explicit deletion after reference checks with UID and
resourceVersion preconditions. No owned workloads, grants, credentials or
disposable PVCs remained. Both Pod Sessions' History remained readable.
Preserve those Sessions and subsequent user data in any repair. The operator's
archived-thread waiver does not cover them.

The manual Ollama fixture expected a DNS SAN on a SPIFFE-only Dispatcher
certificate. [#15834](https://github.com/agentydragon/ducktape/pull/15834)
fixed host transport. The [rerun](https://app.buildbuddy.io/invocation/ca3866a7-bb62-4b7c-bf32-ea17481841c2)
reached admission and input delivery but timed out after 300 s awaiting the
first Gemma output. The Sandbox was cleaned up. Ollama end-to-end remains
unproven by this run.

[Prompt guidance](https://github.com/agentydragon/ducktape/pull/15844)
changed no authorization. [Verifier follow-up](https://github.com/agentydragon/ducktape/pull/15893)
closed the optional-configuration item in the snapshot. Standing workload
subjects have separate automated coverage.

## Automated acceptance

These links preserve the checks used during the cutover and follow-up work.
[Managed account provisioning](https://github.com/agentydragon/ducktape/pull/24432)
and [Kubernetes role grant reconciliation](https://github.com/agentydragon/ducktape/pull/26917)
have since been retired.

- The [Pod egress scenario](https://github.com/agentydragon/ducktape/blob/13ca5bfeb3/agentplane/system_tests/scenarios/egress.py#L133)
  checked the Identity-authenticated model hop, Notifications RPC and Identity-filtered proxy decision.
  The [focused Pod and VM run](https://app.buildbuddy.io/invocation/aba13b0d-7daf-4d0d-b515-60e8152770df)
  passed in [#18993](https://github.com/agentydragon/ducktape/pull/18993).
- The [proxy binding test](https://github.com/agentydragon/ducktape/blob/642063435f/agentplane/egress/proxy/gate_test.go#L909)
  covered refusal and admission. The [shared-account test](https://github.com/agentydragon/ducktape/blob/642063435f/agentplane/egress/proxy/gate_test.go#L969)
  removed one Identity's Kubernetes use rule and checked that only that caller lost access.
  See the [Identity cutover CI run](https://github.com/agentydragon/ducktape/actions/runs/43190948740).
- The [account lifecycle test](https://github.com/agentydragon/ducktape/blob/d9f06a7b77/agentplane/policy_controller/internal/controller/kubernetes_intents_integration_test.go#L52)
  expired PostgreSQL account and grant intent during a Kubernetes outage. It checked removal
  of the generated PolicySet and EgressCredential, then of the ServiceAccount and native RBAC
  after recovery. It also checked that reconciliation left a foreign credential untouched.
  [Expiry and retry run](https://app.buildbuddy.io/invocation/bce5026d-6414-4d7c-a23d-1c3e9036c26d).
- The [Session deletion scenario](https://github.com/agentydragon/ducktape/blob/3534009bda/agentplane/system_tests/scenarios/session_deletion.py#L679-L682)
  [waited for the Identity and its PolicyBinding to disappear](https://github.com/agentydragon/ducktape/blob/3534009bda/agentplane/system_tests/scenarios/session_deletion.py#L523-L533)
  and checked that the Session's History remained readable.
  [Both deletion cases passed on RBE](https://app.buildbuddy.io/invocation/a905cb0e-51c3-4589-a549-eba44c2ba12f)
  in [#18848](https://github.com/agentydragon/ducktape/pull/18848).
- PostgreSQL removed Identity-owned PolicyBindings in the Identity deletion transaction.
  The [concurrent grant test](https://github.com/agentydragon/ducktape/blob/972665ee42/agentplane/policy_controller/internal/rpc/policies_integration_test.go#L270)
  checked that a grant could neither survive deletion nor reuse a stale UID.
  The [registration test](https://github.com/agentydragon/ducktape/blob/972665ee42/agentplane/policy_controller/internal/identitystore/workload_registrations_integration_test.go#L112)
  checked that a live registration blocked deletion until revoked and that a same-name
  replacement remained fenced. [Workload storage integration run](https://app.buildbuddy.io/invocation/d3b13c86-fa53-4e54-83c0-dc92ac3347e6).
- The [Firecracker continuity case](https://github.com/agentydragon/ducktape/blob/bc62d3493e/agentplane/system_tests/scenarios/firecracker.py#L171)
  read rules through the launcher relay and checked the Sandbox Identity across checkpoints.
  [Both Firecracker cases passed on KVM](https://app.buildbuddy.io/invocation/aff0b4c7-a3dd-4e98-be46-f570ac04fd5b)
  in [#19045](https://github.com/agentydragon/ducktape/pull/19045).
