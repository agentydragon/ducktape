# Native service contracts

Docker-backed tests composing the production Go Gateway/Dispatcher and History binaries,
Runtime in its PID1 container, PostgreSQL, and the existing envtest Kubernetes API:

```sh
bbr test //agentplane/x/native_contracts:test_recovery --nocache_test_results
bbr test //agentplane/x/native_contracts:test_admission_reply_loss --nocache_test_results
bbr test //agentplane/x/native_contracts:test_quiesce_cutoff --nocache_test_results
bbr test //agentplane/x/native_contracts:test_runtime_volume_upgrade --nocache_test_results
```

The four `test_recovery` cases exercise:

- Completed-turn Runtime outage: Gateway reports `UNAVAILABLE`, History remains readable,
  the same journal restores the Session, Dispatcher returns the original receipt, and new input completes.
- Direct Runtime admission: the ordinary client is denied; the Gateway service identity submits
  directly through the proxy, bypassing Dispatcher receipt replay. Identical requests before and
  after restart return the original admission; changed payloads and operations are rejected.
  A subsequent Dispatcher input completes with exactly two recorded admissions and completions.
- Active Runtime crash: hold an actual model response, SIGKILL PID1 and observe its harness fence,
  retain the History prefix, reconcile the interrupted turn, and complete a distinct next input
  through Dispatcher without duplicate admission or confirmation.
- History outage: suspend the actual serving process while Runtime completes a turn, observe
  reader unavailability, then resume and verify journal catch-up and a contiguous cursor-resumed
  stream containing exactly the retained prefix and new entries.
- Quiesce cutoff: hold a routed, authenticated Runtime command before its handler, seal and acknowledge
  History through the real Controller Quiesce path, then release the command and verify it is refused
  without changing the sealed journal. A new Pod incarnation adopts the retained Session and completes
  the next input.

The Runtime volume upgrade case starts the current runner with the old three-claim Pod
layout and `runtime_dir`. It seals a Claude Session, suspends the Sandbox, updates the template
and resumes through the Environment API. A directory per envtest PVC UID backs each rendered
mount in Docker. The successor must continue the conversation and workspace without access to
the retired volume. The [VM controller test](../../controlplane/environments/internal/controller/vm_test.go)
separately exercises a persisted legacy binding and a halted VM. Neither case boots an old
binary or a KubeVirt guest.

These complement owner tests, including Runtime journal/admission, the native adapter restart
matrix, Gateway incarnation fencing, History ingress ordering and service authorization. Direct
Runtime retry is distinct from the separate admission-reply-loss contract: one Dispatcher
submission causes two authenticated Runtime handler calls, equal real admission responses and
one History admission, followed by a successful next input. It uses the same Runtime and CLI
startup code in a test-only binary whose interceptor returns `UNAVAILABLE` after the first real
handler commits. The four recovery cases retain the production executable. The fault models a
discarded admission response, not a socket reset. A later Dispatcher receipt replay must cause
no third Runtime call. Rejecting a valid journal replay as a conflict makes this contract fail.

Suspending History tests unavailability; it does not establish a History process restart,
database failover or packaged Deployment rollout.

The provider and model configuration are scripted. API requests, TokenReview, workload
certificates, service transports, databases and the pinned native harness are real. The fixture runs the Sandbox controller and supplies
certificate issuance and kubelet observations. No kubelet, scheduler, Cilium, browser or app runs. PostgreSQL, Runtime's Debian base and Ryuk remain OCI
inputs; the service OCI graph and K3s are absent. Fresh case-owned databases, API namespaces,
credentials, homes and journals isolate tests; only intentional in-case restarts reuse a journal.

The package lives outside `system_tests/` to avoid its inherited app fixture dependency. These tests
add native recovery coverage to ordinary Bazel CI selection without removing or replacing existing
deployed tests. They do not prove existing deployment tests redundant.

An opt-in control discards only the completed-turn case's Runtime state before restart. It must
fail at retained Session inventory, rather than setup:

```sh
bbr test //agentplane/x/native_contracts:test_recovery --nocache_test_results \
  --test_arg=-k=test_runtime_transport_outage \
  --test_env=NATIVE_CONTRACT_DISCARD_RUNTIME_JOURNAL=1
```

Measured native action time is composition feasibility evidence. Complete-CI savings and low
flake rates require the pinned graph comparisons and exposure tracked in
[#16099](https://github.com/agentydragon/ducktape/issues/16099).
