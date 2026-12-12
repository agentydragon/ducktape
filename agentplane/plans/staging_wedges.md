# Staging Session and Sandbox wedges

[Lifecycle review](service_and_storage_boundaries.md#stuck-sessions-and-sandboxes) ·
[Session states](session_lifecycle.md#reachable-states) · [Quiescence design](task_dag.md#sandbox_quiescence_design--redesign-sandbox-stopping-and-session-settlement)

A stuck turn, an unreachable executor and a deletion waiting for History can look alike in the
app. Identify the operation that stopped advancing and the owner that can finish it. Match
Sessions and workloads by UID. Names recur across unrelated incidents. Times below are UTC.

## December 12, 2026 · initial staging observations

The report arrived on December 11 Pacific time. At 05:41 UTC four managed Sandbox Pods
were running. The two Environments replicas recorded the following messages. Excerpts omit
addresses and repeated RPC wrappers. The counts cover the available replica logs starting
at 23:17 UTC on December 11. They count retries, not independent outages.

```text
2026-12-11T23:17:47Z public-coder-ducktape-1 Runtime state watch lost … connect: connection refused
2026-12-11T23:17:47Z public-coder-ducktape-2 Runtime state watch lost … connect: connection refused
2026-12-12T03:31:33Z suspending an idle Sandbox … docs-smoke-23165-898d
2026-12-12T04:40:42Z suspending an idle Sandbox … docs-paths-23507-898d
```

- The unsuffixed `public-coder-ducktape-1` and `public-coder-ducktape-2` had 9,614 and
  11,563 connection-refused watch failures respectively. The last were at 04:28:59 and
  02:52:37. Neither had a Pod or a state or workspace PVC in the inventory. The logs
  establish Runtime unavailability. They do not identify the cause or who removed the workloads.
- The two idle docs Sandboxes had no Pod and retained both PVCs. This is consistent with
  normal suspension. Eight terminal Pods with Action box labels were a separate inventory.
- `public-coder-ducktape-ssd-4` (Sandbox `fcb6853e-a781-4858-96ea-a01c3e36ed37`,
  Pod `b1b7437f-7058-4255-a70b-06812a8b5015`) had three executor restarts. Kubernetes
  reported `codex-executor` last terminated `OOMKilled` at 02:37:14 and restarted at 02:37:15.
  `environment-runtime` had zero restarts. An executor restart alone cannot establish
  that a Session remains blocked.

## Earlier staging incidents

### October 27, 2026 · VM compute survived its state mount

KubeVirt launcher UID `82f4571f-6a68-4839-9f27-088cdbf26af9` for `public-coder-ducktape-1`
lost its `virtiofs-state` container at 07:26:02. Kubernetes recorded `OOMKilled`, exit 137,
restart count 0. The Pod's `Never` policy left compute running without the persistent state
transport. Session `2192278f-92e9-45ad-9e5e-9abc9f377cc3` had no recorded completion for
`exec-060978d8-017f-4962-957b-c0736425ffa8`. The tool reported `Invalid cross-device link`.
The cause of the memory charge remains unknown.
[Pod evidence](../debug/virtiofs_state_oom.md#deployed-evidence) · [#12203](https://github.com/agentydragon/ducktape/issues/12203)

### November 10 · sampler handed off an unresolved command

Session `d05a1f28-453b-44e0-b3d2-e5b16ca9ffef` lost its owner during rollout with a
generation-2 nested `exec_command` already dispatched. Generation 3 found no live cell or
process but still had the unresolved tool intent. The [original logs](https://github.com/agentydragon/ducktape/pull/15449)
and [stored block reason](https://github.com/agentydragon/ducktape/pull/15455) were respectively

```text
central sampler drain started
central sampler execution stopped
previous JavaScript host was lost with an unresolved effect; explicit recovery is required
```

[#15451](https://github.com/agentydragon/ducktape/pull/15451) kept the owner serving live work
during drain. #15455 let a successor abandon the uncertain effect without replay. Its rollout
plan predicted recovery of this Session but did not record the result.

### November 21–30 · VM deletion waited for a launcher that never scheduled

The controller published launcher `…-w8z5h` for `systemd-vm-placement-c30fa03431` before it
had a node. Deletion at 09:13 on November 21 needed a seal for that incarnation. Replacement
`…-2btpr` also never scheduled. The controller reported
`publishing the replacement incarnation before quiescing`. Both PVCs disappeared November 30
at 22:34. How the hold cleared is unknown. [#18530](https://github.com/agentydragon/ducktape/pull/18530)
delays launcher publication until scheduling. A previously running host that cannot return
to seal remains a separate case. [Timeline](https://github.com/agentydragon/ducktape/pull/22198)

### November 27 · sampler refused host startup during drain

Drain began between the driver's check and opening the JavaScript host. The driver treated
the refusal as an uncertain effect. With no outstanding work, the blocked Session escaped
the successor's work scan. The [regression fixture](https://github.com/agentydragon/ducktape/pull/20580/files)
uses `code-mode host is shutting down`. [#20581](https://github.com/agentydragon/ducktape/pull/20581)
hands the command to the next owner. [Recovery of old blocks](https://github.com/agentydragon/ducktape/pull/20584)
was separate. Matching display text alone cannot establish the outcome of a command.

### December 5–10 · two independent obstacles to startup

For `public-coder-ducktape-1`, the registration store cutover left the controller retrying a
missing registration. It logged `workload credential changed` repeatedly from December 5 at
11:15. [#22277](https://github.com/agentydragon/ducktape/pull/22277) changed how the controller
replaces a Pod or halts a VM when registration is lost.

Separately, missing state and workspace devices `/dev/drbd1199` and `/dev/drbd1200` left the
Pod at `Init:0/1`. LINSTOR report `6B13C815-8F5C0-000000` traced this to an HDD thin-pool
error aborting the batch containing the SSD resources. The operator reactivated the devices
December 10 at 01:54. The [storage incident](https://github.com/agentydragon/ducktape/issues/23196)
establishes a startup failure. No deletion was attempted.

### December 8 · a projected settings change broke a retained Pod

The old Runtime image in `public-coder-ducktape-2` restarted against a newer shared ConfigMap
and reported `json: unknown field "shell"`. Changing the template left the existing Pod on
the old reader. See the [settings review](task_dag.md#service_settings_rethink--how-agentplane-services-are-configured).
The later connection refusals alone cannot prove the same error persisted.

### December 7 · recovery query exceeded the transaction deadline

The sampler checked for older drained provider attempts before each model step. A scan of
`sampler_intent` held the conversation lock and exceeded the 30-second transaction deadline.
Even the diagnostic `EXPLAIN ANALYZE` exceeded eight seconds. The [partial index](https://github.com/agentydragon/ducktape/pull/22790)
addressed the query. [Recovery of the blocked Session](https://github.com/agentydragon/ducktape/pull/22797)
still required an authorized caller and the correct owner.

### December 4 and 10 · a completed effect could not be saved

PostgreSQL rejected a NUL in tool output with `22P05` at `sampler.finish_nested`. The
successor abandoned the unresolved work without rerunning the command. The
[storage rollout](../sampler/docs/effect_json_rollout.md) verified retirement of the old
effect columns in staging on December 11.
