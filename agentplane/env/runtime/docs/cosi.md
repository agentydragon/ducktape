# Environment Runtime COSI map

Runtime constructs and owns one COSI engine in the `environment-runtime` namespace. The namespace
is separate from native cgroups, PID namespaces and Kubernetes namespaces. Components have distinct
resources because their observations and cleanup barriers progress independently.

The following names omit `.agentplane`. Boxes are resources; rounded boxes are controllers. Dashed
edges are direct calls or effects. Resource events schedule reconciliation; native handles, journal
connections, operation objects and cancellation functions remain in their owning components.

```mermaid
flowchart LR
  API{{"Runtime admission"}}
  Op(["Go operation coordinator"])
  ED["EnvironmentRuntimeDesiredStates"]
  Count["EnvironmentAdmissionCounts"]
  Guard(["environment-runtime-lifecycle-guard"])
  Close(["Runtime Close worker"])
  Agg(["environment-session-lifecycle"])
  Aggregate["EnvironmentSessionStatuses"]
  SC(["session-lifecycle"])
  SOwner(["session-owner"])
  SR["SessionRecords"]
  Retry["SessionOwnerRetries"]
  OwnerStatus["SessionOwnerStatuses"]
  SI["SessionReconcileSnapshots"]
  SS["SessionLifecycleStatuses"]
  AC(["codex-app-server-lifecycle"])
  AI["CodexAppServerLifecycleSignals"]
  AS["CodexAppServerStatuses"]
  EC(["execution-lifecycle"])
  EI["ExecutionLifecycleSignals"]
  ES["ExecutionStatuses"]
  BC(["bootstrap-lifecycle"])
  BI["BootstrapRequests / BootstrapOperationSignals"]
  BS["BootstrapStatuses"]
  PC(["process-lifecycle"])
  PD["ProcessDesiredStates / ProcessObservations"]
  PS["ProcessStatuses"]
  SD["SystemdScopeDesiredStates"]
  SDC(["systemd-scope"])
  SStatus["SystemdScopeStatuses"]
  Ack["IngressAcks"]

  API --> ED & Count
  Op --> ED
  ED --> Guard
  BI & BS & Aggregate --> Close
  API -.->|"typed transition request and completion"| Op
  API -.->|"shared Close result"| Close
  Guard -.->|"lifecycle cancellation"| Op
  ED & Count & OwnerStatus & SS & AS & PS & EI --> Agg
  Agg --> Aggregate
  SR --> SOwner --> OwnerStatus
  API --> Retry --> SOwner
  SOwner --> SI
  SI & OwnerStatus & ED & Count & Aggregate & AS & Ack --> SC
  SC --> SS
  AI & ED & Count & Aggregate & ES --> AC
  AC --> AS
  EI & ES --> EC
  EC --> ES
  BI & BS --> BC
  BC --> BS
  SD --> SDC --> SStatus --> PC
  PD --> PC
  PC --> PS
  SC & AC & BC & EC -.->|"one-off work and native supervision"| PD
```

## Writers and subscriptions

| Controller                            | Watched inputs                                                                                                                                      | Exclusive output and effect boundary                                                                                                                         |
| ------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `environment-runtime-lifecycle-guard` | Environment desired state and controller lifetime                                                                                                   | Cancels Runtime's operation owner when COSI stops or the desired-state read fails                                                                            |
| `session-owner`                       | Session record (primary); explicit fresh-reservation retry (mapped)                                                                                 | Session owner status; construct and recover one live Session and its journal                                                                                 |
| `environment-session-lifecycle`       | Environment desired state, admission accounting, Session lifecycle and owner statuses, app-server status, process desired/status, Execution signals | Aggregate Session status; global native cleanup, exact fence, and per-Session seal and delivery barriers                                                     |
| `session-lifecycle`                   | Session snapshot (primary); owner status, ingress ACKs, desired state, admissions, aggregate status and app-server status (mapped)                  | Session lifecycle status with generation-qualified pre-fence settlement, admission cutoff, seal UID/cursor and retained ACKs; guarded per-Session operations |
| `codex-app-server-lifecycle`          | App-server signal including operation revisions (primary); desired state, accepted admissions, aggregate status and Execution status (mapped)       | App-server status; guarded initialization, cleanup and a separate live Execution-owner readiness check                                                       |
| `execution-lifecycle`                 | Execution signal (primary), Execution status (mapped)                                                                                               | Execution status; exact-attempt start/loss/fence observations, retaining an unfenced owner on failure                                                        |
| `bootstrap-lifecycle`                 | Bootstrap request (primary), status and operation state (mapped)                                                                                    | Bootstrap status; selected bytes and durable event sequence govern one accepted attempt                                                                      |
| `process-lifecycle`                   | Process desired state (primary), observation and systemd scope status (mapped)                                                                      | Process status; one attempt finalizer remains until its native domain is fenced                                                                              |

The `systemd-scope` controller watches volatile `SystemdScopeDesiredStates` and exclusively writes
`SystemdScopeStatuses`. Scope intent snapshots owner identity and containment configuration. Its
ready status gates process starts after stale-unit fencing; an in-process latch prevents a restarted
controller from treating current units as stale. A new Runtime owner starts with fresh scope state.

Controller settings are authoritative for primary/mapped subscriptions. Synchronous reads can also
inspect resources without subscribing to them. Registration is in [`runtime.go`](../internal/coordinator/runtime.go) and
[`session_components.go`](../internal/coordinator/session_components.go); lifecycle resources are in
[`lifecycle/contracts.go`](../internal/lifecycle/contracts.go) and `session_lifecycle_*.go`.

Runtime exclusively publishes environment desired state and admission accounting. The admission
resource contains outstanding accepted work and `AcceptedGeneration`, the last Running revision
accepted by the synchronous gate. It wakes controllers after transition-owned recovery finishes;
it neither copies lifecycle configuration nor authorizes a stale effect. Native registration still
checks Runtime's live gate under its mutex.

The `session-owner` controller reconciles each retained Session record. Startup waits for the
initial inventory's owner statuses before History starts, and shutdown waits for every retained
Session owner before evaluating its other barriers. A fresh reservation is marked under the owner
lock before the controller can load it, so it is not mistaken for an interrupted retained Session.
Owner status is live-only; journal recovery and the durable record remain authoritative on restart.
An explicitly retried fresh reservation wakes the owner through a live-only `SessionOwnerRetries`
resource after a pre-publication failure; it does not replay a native effect or interrupted setup.

Session snapshots carry demand, setup, pending commands, process liveness and inspection facts.
Their `OperationRevision` advances on operation start and completion, including when those facts
are unchanged. It schedules reconciliation without requesting execution; normal snapshot writes and
demand resets preserve it. The operation slot mutex serializes completion publication and local
completion with consumption.
Session and app-server statuses record `EnvironmentGeneration`; demand and `ObservedDemand` are
component request sequences, not native attempt counts. One-off operation slots survive controller
restarts within the process and publish completion facts before their owning controller consumes them.
Runtime transition requests, cancellation and completion remain inside its Go-owned operation
coordinator. Each caller waits for its accepted operation to settle, even after caller cancellation;
Close cancels active transition work before waiting for the successor generation. Runtime starts the
coordinator with the engine and joins it on engine exit. Each accepted operation runs in one worker;
adoption and Quiesce call their barriers sequentially and check caller and engine cancellation
between effects. Interrupted Execution starts and fences settle before the caller can admit a
successor. The coordinator wakes callers before joining its worker on
exit and never replays accepted transition preparation after a COSI controller restart. The
lifecycle guard propagates cancellation as COSI starts joining its controllers. One Close worker
owns the shared result and reads the component statuses directly after publishing Closing.

The process registry supplies one controller and globally unique attempt IDs. Runtime and harness
scoped views share that registry but retain distinct domains, native supervisors and worker joins.
The Session aggregate waits only for harness-domain attempts; bootstrap and Execution retain their
Runtime-domain cleanup barriers. Observed exit or stopped systemd state does not replace a native
process-domain fence.

## Durable backing

| Resource              | Authority                                                      |
| --------------------- | -------------------------------------------------------------- |
| `BootstrapSelections` | Selected bootstrap bytes, committed before launch              |
| `BootstrapEvents`     | Dense ordered output and terminal result/interruption sequence |
| `SessionRecords`      | Durable Session reservation, setup source and native identity  |
| `IngressAcks`         | Latest durably acknowledged cursor and seal bit                |
| `EnvironmentSeals`    | Sealed incarnation UID                                         |

These registered protobuf resources persist their metadata and spec. The bootstrap resources are in
`runtime-resources.db` on the Runtime volume; the others are in `session-resources.db` on the state
volume ([durable state](../SPEC.md#durable-state-and-recovery)).
The SQLite Session journals remain authoritative for admitted commands, frames, events,
configuration checkpoints and final sealed cursors. Native continuation evidence remains in the
harnesses' durable files. See [retained state](retained_state.md).

Desired state, bootstrap requests, aggregate/component statuses, admission counts and operation
states are live-only. Process restart therefore has different evidence from controller restart.
Recovery reconstructs durable facts and does not replay uncertain native starts, dispatched
commands or interrupted setup.

## Lifecycle observations

```mermaid
flowchart LR
  Running --> Draining --> Halting --> Stopping
  Stopping -->|"no seal; inactive"| NativeStopped
  Stopping -->|"seal requested"| Fencing -->|"exact Execution fence"| Sealing
  Sealing --> Flushing -->|"exact durable sealed ACKs"| Quiesced
  Stopping -->|"unsealed Close"| Closed
  Flushing -->|"sealed Close; exact durable ACKs"| Closed
```

These are aggregate stages and a first-unmet-predicate blocker, not another environment desire.
Session halt and process stop are separate observations. A blocked per-Session seal or delivery, pending inspection,
remaining process finalizer or under-cursor ACK prevents the corresponding barrier from completing.
A successor generation cannot reuse an old status or Execution fence association.

```mermaid
flowchart LR
  NativeStopping --> ExecutionFencing --> SealedHistoryAck --> SessionJoining --> BootstrapSettling --> EngineJoin
```

Close waits for History acknowledgement when preserving a seal. After the component barriers,
Runtime joins the engine and component workers, closes journals, fences the Pod namespace when
applicable and releases the owner. Caller cancellation ends only that caller's wait.
See [lifecycle ownership](lifecycle.md) for admission and shutdown ordering.
