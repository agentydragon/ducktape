# Firecracker Sandboxes

`SandboxTemplate.spec.firecracker` selects a Firecracker guest supervised inside a Sandbox-owned
Pod. It is an alternative to `spec.pod` and `spec.vm`; exactly one arm is required. The launcher
is a trusted, privileged host process. The guest runs the same Environment Runtime, systemd
supervision, harnesses and Execution Service as the NixOS KubeVirt image.

The staging configuration includes the **Firecracker** launch preset, which selects the
`environment-firecracker` template, standard policies and a Codex thread. Staging launch is held
pending a cluster integration and admission decision. A server-side dry run rejected the
privileged launcher under staging's baseline policy ([#18421](https://github.com/agentydragon/ducktape/pull/18421)).
The launcher image targets x86-64. The Pod requests `devices.kubevirt.io/kvm` and requires
`/dev/net/tun`, native sidecars, Kubernetes image volumes and permission to run a privileged
container. The launcher runs in the Pod network namespace.

## Template and images

The Firecracker arm contains `pod` (launcher and relay Pod template), `bootImage`, `runnerImage`,
`vcpuCount` and `memoryMiB`. Image references should be immutable digests. The controller adds the
Sandbox identity, launch file, TLS Secret, retained disks, image volumes and downward-API intent;
these are not supplied by users of the template.

Three artifacts have separate release boundaries:

- `agentplane-environment-firecracker`: Nix-built OCI image containing an ELF `vmlinux`, writable
  ext4 seed `rootfs.ext4`, and `init` text file naming the NixOS init program. The guest kernel has
  built-in virtio, ext4, EROFS, ISO9660 and vsock support.
- `agentplane-runner-disk`: existing independently built runner image, including the root-only
  Firecracker thaw agent. `/disk/runner.img` is the read-only EROFS device used by the guest.
- `agentplane-firecracker-launcher`: `//agentplane/firecracker:image`, with the pinned Firecracker
  VMM, disk tooling and Go supervisor. It never exposes the Firecracker API socket over TCP. Its
  contract: [`agentplane/firecracker/SPEC.md`](../../../firecracker/SPEC.md).

Follow the [guest disk order](https://github.com/agentydragon/ducktape/blob/fe778fd2f97cf9067bdb0e48b360b0f43dfd44e3/agentplane/env/images/README.md#vm-guest-mount-contracts).
Firecracker derives serials from backing inodes, so the guest identifies disks by device.
The read-only runner image on `/dev/vdb` and the writable Runtime disk on `/dev/vdh`
serve different purposes. The workspace stays on `/dev/vdd`.

State and Runtime each use an ext4 `RawDiskImage` on a Filesystem PVC. Workspace accepts
that layout or an ext4 `BlockFilesystem` on a Block PVC. The launcher preserves existing
ext4, rejects unknown signatures and formats a new block workspace only after a full zero
scan. Layout changes require explicit conversion. See the [current storage guide](../../../../../../../controlplane/environments/docs/environment_storage.md#formatting-and-conversion).

[Staging](../../../../cluster/cdk8s/agentplane/staging.py) sizes new state, Runtime and workspace
images at 2, 1 and 8 GiB respectively. The [chart](../../../../cluster/cdk8s/agentplane/template_storage.py)
requests 5 GiB for state and 100 GiB for Runtime. Size the Runtime claim for the guest Runtime
disk, private rootfs, config, launch and trust ISOs, and two full generations of RAM, VM state
and writable disks during checkpoint replacement. The kernel, optional initramfs and runner
remain on the OCI mounts. Protect both generations like retained state. They
contain private keys and workload memory.

The launcher requests guest RAM plus 512 MiB for the VMM and supervisor. Its container
limit adds another guest-sized allowance because a full checkpoint writes a new buffered
file while the old snapshot still backs the restored guest. For staging's 8 GiB guest,
the launcher requests 8.5 GiB and has a 16.5 GiB limit. The Pod is Burstable. Concurrent
checkpoints compete for node memory above their requests, so node pressure can still
evict a Sandbox. A launcher OOM or eviction loses same-Pod continuation and can leave
normal Sandbox deletion waiting.

## Control and RAM suspension

```mermaid
sequenceDiagram
    participant C as Sandbox controller
    participant P as Launcher Pod
    participant V as Firecracker
    participant R as Guest Runtime
    C->>P: annotation firecracker-running=false
    P->>P: Fence guest networking
    P->>V: Pause; capture full RAM and device state
    P->>P: Verify immutable inputs, copy writable disks, fsync and publish manifest
    P->>V: Terminate VMM; release guest RAM
    C->>P: Read /state through Kubernetes pods/proxy
    P-->>C: suspended, exact Pod UID
    C->>P: annotation firecracker-running=true
    P->>P: Verify ownership, compatible inputs, complete file set and sizes
    P->>V: Restore matching disks, RAM and device state
    P->>R: vsock: set wall clock; refresh Workload API subscription
    P->>P: Open guest networking
    C->>R: Observe fresh Runtime state for the retained Pod
```

Suspend bypasses Runtime `Quiesce`: quiescing seals the Runtime and destroys the processes this
backend preserves. Both explicit and idle suspension retain the launcher Pod, its bound workload
credential and Runtime boot identity. The VMM process exits; the small supervisor and
relay remain resident. Kubernetes retains the Pod resource requests while suspended; this backend
does not return its scheduling reservation to the cluster. The controller declares stopped only after the supervisor acknowledges the
checkpoint. Final deletion first resumes the Runtime. The controller discards the pre-suspend
snapshot and waits for fresh Runtime state from the retained Pod before calling Quiesce.
[The controller test](../internal/controller/firecracker_test.go) checks that the
launcher remains present while the controller waits and until it records the seal.

The supervisor holds an exclusive `flock` on the Runtime claim throughout its lifetime.
The [launcher contract](../../../firecracker/SPEC.md) defines the continuation fence, atomic
manifest publication and full restore. A missing, incomplete or incompatible generation
cannot authorize replay. The launcher verifies immutable input digests before restoring writable
disks. Size checks on generation files cannot detect same-sized content corruption.

**RAM recovery is limited to the same launcher Pod.** Pod deletion, node loss, launcher failure
while running, CPU changes, image/config changes or storage exhaustion are failures requiring
operator investigation, not automatic migration or cold boot. The retained checkpoint is not an
exportable clone. Established external connections may expire while suspended; applications must
reconnect. The guest thaw agent repairs wall time before traffic resumes; monotonic time and
process state retain Firecracker's snapshot semantics.

Native execution sessions still follow the existing transport lifecycle: losing the proxy connection
closes its `Executor.OpenSession` stream and its native WebSocket. Codex's detached
session has a 30-second reattachment grace while the guest is running. The sampler currently
reattaches on its next operation, so RAM preservation alone does not guarantee that native child
processes remain alive indefinitely after resume. Immediate reattachment can preserve the native
session and its processes; a successful immediate-resume proof does not establish an execution
lease across a prolonged control-plane outage. Supporting that requires explicit session parking
and durable terminal release, rather than weakening Runtime fencing or retaining orphaned sessions.

## Credentials and network boundaries

The relay presents the Runtime SVID to the central proxy and first-party service listeners.
Runtime presents the same SVID to History over the relay's CONNECT tunnel. Kubernetes API access
uses a separately granted ServiceAccount credential through proxy impersonation; no ServiceAccount
token is copied into a guest disk or RAM snapshot. Workload programs receive the public CA bundle
and no private SVID material.

```mermaid
flowchart LR
    issuer[cert-manager] --> secret[Projected TLS Secret]
    subgraph host[Launcher process]
        api[Workload API server]
        management[Guest-management client]
    end
    subgraph guest[Guest]
        subgraph agent[Root guest agent]
            subscriber[Workload API client]
            local[Workload API server]
            control[Guest-management server]
        end
        runtime[Runtime credential source]
    end
    secret --> api
    subscriber -->|gRPC over vsock 53| api
    subscriber --> local
    runtime -->|gRPC over restricted Unix socket| local
    management -->|gRPC over vsock 52| control
```

The host holds the Runtime TLS Secret, issued and renewed by cert-manager. The launcher serves
its current certificate, key and trust bundle through the standard SPIFFE Workload API X.509
stream. The root guest agent subscribes over vsock port 53 and mirrors updates to a mode-0600
Unix socket in Runtime's private directory. Runtime watches the stream with go-spiffe and keeps pinned credential snapshots in memory for
control and History TLS handshakes without restarting or replacing certificate files. JWT issuance is disabled.

The supervisor verifies the kernel boot ID through guest management on port 52 before starting
credential delivery. On each start/restore, `Synchronize` repairs wall time, replaces the guest's
old subscription, and waits for a fresh credential update before acknowledging the boot ID.
The launcher then enables networking; Runtime consumes the update asynchronously. Both guest
listeners accept only host CID 2 and bind privileged ports. The host initiates both byte streams;
on the credential stream, it serves gRPC and the guest is the client. Unprivileged guest programs
cannot impersonate these listeners or dial a host credential endpoint. The existing launcher and
guest agent own these services; no bridge executable is added.

The host stops credential delivery before pausing the VM. Thaw always resubscribes, even if RAM
contains old credentials and stream state. Complete snapshots and reconnect behavior follow the
[Workload API specification](https://github.com/spiffe/spiffe/blob/main/standards/SPIFFE_Workload_API.md).
The transport adapters live under [`agentplane/firecracker/vsock`](../../../firecracker/vsock/README.md).
Invalid updates are rejected while the last valid credential remains usable until expiry; renewal
does not reauthenticate established TLS connections. The public egress CA disk remains separate.

The guest reaches the relay at `192.0.2.1:3128` or `[fd00:fc::1]:3128` and explicitly declared
platform-route ports. TAP and guest MTUs are 1280. Pod-local IPv4/IPv6 filtering rejects direct
forwarded egress, other host ports and UDP; IPv6 neighbor discovery remains available. The outer
Cilium policy restricts relay egress. Runtime control traffic on Pod port 9090 is forwarded to the guest's
mTLS Runtime listener. Port 9092 exposes only read-only status/readiness, fenced from the guest
and admitted for API-server/host proxy access. The controller additionally verifies the returned
Pod UID; annotations express intent and the supervisor reports observation.

## Validation boundaries

The [retired primitive spike](https://github.com/agentydragon/ducktape/blob/63e827e35c3324fe7c36f3c1d9d8a1a6bb7b833b/agentplane/debug/2026_11_02_firecracker_spike.md) used a synthetic guest workload on the existing
KVM Kubernetes node to demonstrate RAM and disk continuation and proxy-only networking. Its
sequential restores exposed guest clock rollback, and its in-guest lock could only exclude a
second opener within the same continuation. Agentplane's end-to-end acceptance is evaluated
separately below.

Controller/admission, generated-template, guest thaw, checkpoint consistency and supervisor ordering
have automated coverage. The CI [`test_firecracker`](../../../system_tests/firecracker/README.md) suite
uses a small Bazel-built Debian guest with the production launcher and runner disk on a dedicated
KVM worker. It creates Sandboxes through Environments and checks a scripted Codex tool turn
through Dispatcher and History, followed by two RAM-preserving suspend/resume cycles. It asserts
unchanged Pod, guest and Runtime boot identities, native process identity, and a progressing child
with a random memory-resident marker. The suite reissues credentials while running and while
suspended, then verifies the Runtime serves the new leaf through a fresh authenticated TLS
handshake. Both cases passed with the App absent in
[#19045](https://github.com/agentydragon/ducktape/pull/19045).

The staging canary must exercise the selected admission policy and Cilium isolation, then boot the
published NixOS image, connect Environments to the guest Runtime, complete two suspends of a live
Session, verify credential rotation while suspended, and confirm process and journal continuity
without replay. Verify final deletion after reconnect and cleanup of the disposable Sandbox.
Never run the fixture's host-cgroup cleanup in a privileged live-cluster Pod.
