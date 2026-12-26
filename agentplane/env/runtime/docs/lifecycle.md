# Environment lifecycle ownership

`Runtime` owns one environment lifetime: admission, bootstrap, Session management, harness
controllers, retained records, journals, History delivery, Execution and final owner release. These
are ordinary components in one COSI engine and the `environment-runtime` namespace. The
[controller map](cosi.md) shows their independent observations and writers.

```mermaid
flowchart LR
  G["Environments proxy"] -->|"authenticated gRPC"| R
  subgraph RuntimeProcess["Environment Runtime process"]
    R["Runtime admission and lifecycle"]
    S["Session manager, retained store and journals"]
    C["Session and harness controllers"]
    B["Bootstrap"]
    E["Execution lifecycle and typed proxy"]
    H["History delivery worker"]
    R -->|"construct and own"| S & C & B & E & H
    C -->|"direct bootstrap wait"| B
    C -->|"live owner readiness"| E
    S -->|"inventory and journal sources"| H
  end
  C -->|"supervise"| Native["Claude, shared Codex app-server, setup and workspace helpers"]
  E -.->|"VM supervised launch / Pod companion ownership"| X["Native execution service"]
  H -->|"gRPC journal push"| History["History ingress"]
  History -->|"exact cursor ACK"| H
```

The Pod execution companion retains its external Unix ownership/fence protocol and separate PID
namespace. Typed gRPC and Codex protocol probes establish Execution readiness; a published status cannot
substitute for the live owner check. VM transient units retain their systemd invocation and cgroup
fences. See [supervision](../supervision/docs/supervision.md).

## State and identity

| State                                        | Owner and storage                                                                            |
| -------------------------------------------- | -------------------------------------------------------------------------------------------- |
| Environment ownership                        | Runtime; exclusive locks on `<runtime_dir>/runtime-resources.db` and `session-resources.db`  |
| Incarnation seal                             | Runtime; `EnvironmentSeals` in `session-resources.db`                                        |
| Bootstrap selection and events               | Runtime; `BootstrapSelections` and `BootstrapEvents` in `<runtime_dir>/runtime-resources.db` |
| Session records and History acknowledgements | Runtime retained store; `SessionRecords` and `IngressAcks` in `session-resources.db`         |
| Session journals and native continuations    | Runtime Session components; `<state_dir>/sessions/`                                          |
| Shared Codex native home                     | Shared app-server component; `<state_dir>/codex/`                                            |

`session-resources.db` is in `<state_dir>`, or in `<state_dir>/environments/<sandbox-uid>/` when the
launch scopes it.

`EnvironmentRuntimeDesiredStates` is the sole environment lifecycle desire. Its mode, incarnation,
seal UID and generation are distinct from observations. Runtime boot ID fences an external process
lifetime; Sandbox/incarnation identity and Runtime boot ID authorize external calls.
Session/app-server `EnvironmentGeneration` records the desired revision their controller observed.
Session demand, app-server demand, Execution attempt generation, one-off operation ID and native
process attempt ID retain their separate meanings.

Only explicitly registered COSI resources are durable. Desired state, component progress,
admission accounting and operation slots are live coordination state. A watch wakes observation;
it does not replace the SQLite journal or authorize replay of uncertain native effects.

## Admission and startup

Before accepting a new lifecycle revision, Runtime closes its admission gate under `Runtime.mu`.
Failed or uncertain desired-state writes leave that gate closed. A controller must compare the
exact expected revision through Runtime admission before registering native work. Accepted work
is counted until its component operation slot is visible, and the mutex is released while that
registration executes. Publication failure fails Runtime; controller restart cannot repeat an
uncertain registration.

On entry to Running, transition-owned preparation resets old demand, reopens eligible journals and
resumes recoverable work before reopening admission. `EnvironmentAdmissionCounts` publishes both
the accepted generation and the outstanding count, waking Session/app-server controllers when the
Running revision becomes eligible. The count is not another lifecycle desire.

Runtime locks its environment owner before Session construction. Startup reconstructs Session
records and journals and joins the initial native cleanup barrier before public control listens.
History starts after successful Session recovery. A recovery failure closes admission and prevents
History startup. Failure or Close wakes startup waiters even while recovery is unfinished.

`CreateSession` acknowledges a durable reservation. Model lookup runs outside admission; the retained
write rechecks the accepted revision and caller epoch. Native startup and setup complete separately.
Accepted setup may settle after the gate closes, and its operation/process barriers remain visible
until it does. Canceling a bootstrap waiter does not cancel the accepted bootstrap operation.

## Drain, fence, seal and acknowledgement

```mermaid
sequenceDiagram
  participant R as Runtime
  participant C as Component controllers
  participant E as Execution
  participant H as History worker
  participant I as History ingress
  R->>R: close admission; publish desired revision
  C->>C: settle admissions, setup, native processes and inspections
  C->>R: EnvironmentSessionStatuses.NativeStopped (exact generation)
  R->>E: drain calls and fence native owner
  E->>R: exact lifecycle and Execution-attempt fence completion
  C->>C: close final Session admission and seal journals at their final cursors
  H->>I: final entries and seals
  I->>H: exact sealed cursor acknowledgement
  H->>H: persist IngressAcks
  C->>C: publish per-Session seal and acknowledgement facts
  C->>R: exact aggregate completion
```

Native cleanup includes Session halt, shared app-server cleanup, harness-domain process finalizers
and inspection writes. Each Session reports `PreFenceSettled` for the observed shutdown generation
only after its process stop proof joins native exit callbacks and its inspection queue and operation
settle. The aggregate requires that condition for every retained Session before `NativeStopped`;
it cannot depend on journal sealing because sealing waits for the global Execution fence.
Runtime-domain attempts keep their own bootstrap/Execution barriers. An old
component status cannot satisfy a successor revision. Execution fencing associates its own attempt
generation with the lifecycle generation; a successor cannot start before its predecessor is fenced.
Close observes the accepted bootstrap request and terminal status directly through COSI. A pending
request holds the Close worker until a status change wakes it. A terminal
failure or interruption is settled because the bootstrap owner has completed cleanup.

Close observes the exact-generation aggregate Session status for `NativeStopped` directly through
COSI. The fence deadline wakes the Close worker to make a final observation. Native-stop
errors are saved while Close attempts the Execution fence and reported at the History barrier if
that fence succeeds.

A seal request waits for native cleanup and the exact Execution fence before journals seal. The
Session lifecycle controller closes the final admission gate, settles accepted commands, commits
the seal and reads the durable acknowledgement. The environment aggregate derives delivery from
the seal and acknowledgement in each Session's generation-qualified status. Retained COSI Session
records define the drain membership. A missing owner or lifecycle status blocks completion.
Delivery requires a durable sealed acknowledgement at the exact seal cursor.
Quiesce acceptance and Close completion are separate boundaries. Repeated Quiesce preserves a
healthy desired generation; only an error for that current generation may request a retry.

While the shared History connection is down, each Session's Push waits up to 30 seconds for
transport readiness. Recovery releases pending calls together. A longer outage or failed RPC
returns to the Session retry loop. After the stream opens, the first acknowledgement has its own
30-second budget. Runtime cancellation interrupts either wait.

Ordinary unsealed Close drains work without creating a seal. Close preserving a seal waits for exact
durable History acknowledgements. Runtime cancels and joins History before closing journals, stops
and joins the engine before joining component workers, and releases its environment owner last.
Canceling a Close caller ends only that caller's wait. Close first settles an accepted transition
and joins any Execution fence already requested for it. The fence worker records failures before
signaling completion, so they are in Runtime state before Close advances the generation. Adoption and
Quiesce use direct requests to a Go-owned operation coordinator; per-operation completion replaces
private request/status resources. Each accepted operation has one worker that calls adoption or
Quiesce barriers sequentially, checking caller and engine cancellation before the next effect.
Execution start and fence failures retain their settlement barriers before another operation can
be accepted. Runtime starts that coordinator with its COSI engine. A lifecycle guard observes
desired-state read failures and propagates engine cancellation before COSI joins its controllers,
independently of the serving loop. The coordinator signals stopped before joining an accepted worker,
so transition callers release the mutex even when an effect is still settling. Runtime joins the
coordinator on every engine exit. The Close worker publishes the Closing generation under the
transition mutex and waits on component proofs before joining the engine. Accepted work and
uncertain starts remain owned until joined or fenced.

Session recovery or History delivery failure closes admission and starts local cleanup without
inventing a seal. Failed native cleanup, engine failure or failed sealed delivery remains a failure.
For abnormal Pod Runtime loss, replacement still requires the outer container fence; lock acquisition
or leader exit alone does not establish that all descendants are gone.

## Native containment

Pod Runtime is PID 1 and owns the shared child reaper. In a VM, harness attempts use the `harness`
scope in the workload slice, while Execution uses `execution-service` in the executor slice. Both
are bound to `agentplane-environment-runtime.service` and its invocation marker. Sharing one COSI
process controller does not merge those native containment domains or their worker joins.

Each attempt receives its stop grace at launch. A process exit observation is separate from an empty
native process-domain fence. Systemd start uncertainty, changed invocation, manager disconnect or a
failed recursive cgroup-empty proof blocks a successor. Runtime holds state/workspace mounts until
accepted bootstrap and native cleanup settle.
