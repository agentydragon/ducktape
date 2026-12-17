# Provisioning and Runtime routing

The **control plane is the gRPC client** of two services:

| Server                 | Contract                                                       | Responsibility                                                           |
| ---------------------- | -------------------------------------------------------------- | ------------------------------------------------------------------------ |
| Kubernetes provisioner | [ProvisioningService](provisioning.proto)                      | Manage compute and storage, observe Kubernetes objects                   |
| Runtime gateway        | [RuntimeGatewayService](../runtimeproxy/gateway/gateway.proto) | Authenticate Runtime connections and forward calls to exact incarnations |

The control plane owns Environment and Volume records in PostgreSQL. It decides when
to start or retire compute, holds Volume reservations across suspension, and retains
Session identity. The provisioner implements the infrastructure operations. The gateway
contract is proposed. Neither new service is registered in the deployed configuration.

## Where backend knowledge belongs

An Environment identifies a place where an authenticated Runtime can host Sessions.
Management authority is separate. An enrolled laptop can offer execution without
granting permission to create, stop or destroy the host. Disconnecting it changes
reachability; it says nothing about whether the host or its files still exist.

The common control-plane API should express required guarantees: which storage
survives a stop, whether processes must survive, and whether the caller may manage
compute. Placement selects a compatible profile or rejects the request. A cold
restart on retained storage cannot satisfy a request to preserve processes.

A Kubernetes adapter inside the control plane translates the chosen profile and
Volume reservations into this protocol. It retains backend identifiers and evidence
for retries, accounting and diagnosis. The provisioner owns rendering, Kubernetes
API calls and ownership checks. Session scheduling needs verified Runtime identity,
readiness and available capabilities; it should never have to interpret VMI state.
A Docker adapter could use container and volume IDs without implementing PVCs.

## A managed Environment

1. The control plane reserves Volumes. For each new allocation it calls `CreateVolume`
   with a stable provision ID. The Kubernetes provisioner creates a PVC and returns its
   UID. On a lost reply, repeat the same allocation; an existing claim must match the
   provision ID and storage specification. Persist the pin before use. After pinning,
   read the current claim and compare its UID. Never recreate a missing pinned claim.
2. After admission and credential issuance, the adapter sends `CreateEnvironment`
   with the workload kind, exact template JSON, Runtime credential ID, bootstrap
   settings and claim pins. The provisioner checks the template against configured
   SHA-256 digests by template UID, checks live PVCs, derives the issuer's Secret
   name and writes the launch ConfigMap before creating compute. A fresh start
   on resume also needs these inputs. Thawing a retained guest takes only its
   target and launcher UID. Reads and cleanup need no template or database access.
3. The control plane calls `GetEnvironment` or opens `WatchEnvironments`.
   Observations include the workload UID, Pod endpoint and container readings needed
   for attribution. For KubeVirt, verify the VM → VMI → launcher ownership chain.
   `GetVolume` and `WatchVolumes` also cover unattached storage. The watches refresh
   explicitly selected targets; reopen after stream loss. Use observed UIDs, never
   absence from a failed watch, to decide what changed.
4. Supply a verified endpoint and peer to the gateway. A new connection alone
   does not prove that a Session can resume. Restore the exact continuation and
   commit its Session route before delivering queued input.

## Suspension and deletion

The control plane closes admission before requesting a stop. Suspension preserves
the Environment UID and reservations in all three cases.

| Backend     | Suspension                                                             | Resume                                                                            |
| ----------- | ---------------------------------------------------------------------- | --------------------------------------------------------------------------------- |
| Pod         | Quiesce, then delete the exact Pod                                     | Create a fresh Pod on retained storage                                            |
| KubeVirt    | Quiesce and halt the VirtualMachine, retaining its disks               | Wait for the old VMI to disappear, then start the VM with fresh credentials       |
| Firecracker | Prepare suspend admission and checkpoint the guest inside its launcher | Confirm the checkpoint before thawing; release admission only after actual resume |

A missing Firecracker launcher is a recovery failure. Do not recreate it automatically.
`DeleteEnvironment` removes the assigned workload after the separate shutdown barrier.
The control plane must confirm teardown and exclusive storage release before moving a
store. Reclaim storage separately with `DeleteVolume` and the pinned PVC UID.

## Gateway protocol

The control plane configures each replica and watches that replica's Runtime observations.
Require an authenticated control-plane caller, exact backend scope and a monotone generation.
Accept an identical retry; reject another target at that generation. Removing a route
must fence stale updates. A restarting replica must resynchronize before serving. A
gateway may dial a managed Runtime or accept an authenticated connection from an
enrolled machine. Neither the connection direction nor an endpoint grants authority.

Keep [the existing proxy fences](../runtimeproxy/SPEC.md) on HarnessHost, Executor and
EnvironmentRuntime calls. Check Environment UID, workload incarnation and Runtime boot ID;
a reconnect cannot silently redirect an in-flight mutation. Use the existing Quiesce,
PrepareSuspend and ResumeAdmission APIs. An unavailable route is not a shutdown receipt.

## Before live routing

The integration tests use authenticated RPCs and Kubernetes test clients.
The revision echoed by a watch correlates a request; it cannot fence a delayed
create after deletion. Production needs durable generation fencing, serialized
lifecycle and allocation changes, template approval distribution, fresh credential
and binding checks, observer takeover and stream draining. Keep
the existing reconciler as the only live writer until those gates pass.

Retain [resource readings](../SPEC.md#sandbox-resource-readings) through the transition.
Match Mimir working sets against the Pod UID and container start time, and kubelet
filesystem samples against the pinned PVC UID and claim creation time. Requested bytes
are not free space. Keep guest memory and filesystems separate; use only fresh Runtime
samples for the verified boot. A metrics outage must leave unknown readings absent.
