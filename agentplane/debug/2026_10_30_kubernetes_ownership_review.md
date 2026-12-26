# Kubernetes ownership review

Open questions from the [October source review](https://github.com/agentydragon/ducktape/blob/649105dbbdf/agentplane/debug/2026_10_30_kubernetes_ownership_review.md).
No live incident or exploit was established.

## Launcher grant revocation

[Launcher grants](../policy/internal/rpc/launcher.go) carry an Identity UID
label and a non-controller Sandbox owner. [Identity revocation](../policy/internal/rpc/identities.go)
requires an ownerless binding. [Legacy Sandbox revocation](../policy/internal/rpc/sandbox_bindings.go)
checks the binding and Sandbox UIDs, the owner and the live subject. It
rejects Flux-managed bindings.

Should the legacy path distinguish launcher grants from operator grants when
the launcher and target share an Identity? Test both paths with actual launcher
metadata. Include foreign owners and a replacement binding with the same name.

## Action box deletion

[Inventory](../action_service/sandbox/inventory.go) checks caller labels and
uses a Pod UID precondition. That protects a replacement Pod. Check whether
the same Pod can change caller labels between authorization and deletion.
Cover relabeling separately from replacement and credential revocation.

## VMI discovery during teardown

[Workload discovery](../controlplane/environments/internal/kubeobserve/workload.go)
checks the VM's Sandbox UID label but accepts a VMI by controller kind and
name. A stopping VMI can outlive its VM. Running compute publication separately
checks the VM → VMI → launcher UID chain. [Credential issuance](../controlplane/environments/internal/runtimecredentials/decision.go)
checks credential identity and any accepted VMI UID.

Define when a surviving VMI should block [teardown](../controlplane/environments/internal/controller/teardown.go).
Keep orphan detection separate from adoption. [Test](../controlplane/environments/internal/kubeobserve/workload_test.go)
a stale VM UID, wrong owner API, foreign same-name VM and deletion of the VM
before its VMI disappears.

## Superseded checks

[Binding conditions](../policy/internal/rpc/conditions.go) check UID and
generation in a transaction. The old Kubernetes Lease checks no longer apply.
[Runtime observations](../runtime_gateway/SPEC.md#controller-lifecycle)
distinguish durable binding from fresh evidence after reconnect.
[Dispatcher delivery leases](../controlplane/session_dispatcher/dispatcher/SPEC.md#session-delivery-lease)
use the database.
