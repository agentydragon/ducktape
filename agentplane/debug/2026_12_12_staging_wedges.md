# Staging Session and Sandbox wedges

[Lifecycle review](../plans/service_and_storage_boundaries.md#stuck-sessions-and-environments) ·
[Session states](../controlplane/session_dispatcher/dispatcher/SPEC.md#reachable-states) · [Quiescence design](../plans/task_dag.md#environment_quiescence_design--redesign-environment-stopping-and-session-settlement)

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

### One-off cleanup

The staging inventory at 05:48 showed seven Sandbox records. Four reported a connected
Runtime. The two docs Sandboxes and `public-coder-ducktape-ssd-1` reported `Suspended` and
`Stopped`. None had a deletion timestamp. The Dispatcher recorded deletion of
`public-coder-ducktape-2` (UID `f53c2671-2804-402f-a6cf-f14c8b3fba6e`) at 02:52:53 and
`public-coder-ducktape-1` (UID `8d409cdc-da10-4e07-b12e-5b9e47b720fb`) at 04:29:58.
No Sandbox needed forced deletion.

Two Sessions on an older Sandbox, `public-coder-1` (UID `f45f1563-2846-4fcf-a7a7-7a095697f2b7`),
failed to materialize on November 20. The Dispatcher recorded deletion on December 1 at
02:36:25. Both Sessions still had null close and archive timestamps on December 12.
The stored reasons were

```text
d1c5be37-d469-495e-9386-7bfd0fb3a90b  runner InvalidArgument: invalid sampler request
b5c02c8a-1a27-4cb2-98e1-c80ce51bff92  runner FailedPrecondition: executor incarnation is not available
```

[EndEnvironment](../controlplane/session_dispatcher/internal/store/terminal.go) fences delivery to that UID
and preserves existing failures. It leaves admission and archive timestamps alone. The app
can therefore list an open Session whose executor can never return. Neither Session had a
queued or in-flight dispatch. The second had one unknown outcome with
`runner NotFound: session or command not found`.

At 05:51:45 on December 12, approved Action `482a8de6-1d4d-4d96-bd6a-9a132a8c8c4e`
closed and archived just those two Sessions in one Dispatcher database transaction. It
took the Session locks, checked the exact IDs, deleted UID, failed state, open admission
and empty delivery queues, then notified delivery and mailbox workers. Post-commit reads
confirmed both timestamps at versions 223492 and 223491 respectively and zero open Sessions
on deleted Environments. No commands were replayed or History records removed.

### Other retained records

Three Sessions were already closed but unarchived. Deletion settled dispatches as
`UNKNOWN` with reason `sandbox_deleted`. Those counts describe uncertain outcomes,
not pending work. We left the records intact.

| Sandbox                   | Session                                | Unknown dispatches |
| ------------------------- | -------------------------------------- | -----------------: |
| `public-coder-ducktape-1` | `6c8d5361-2938-4638-938c-71d65e93afe0` |                  1 |
| `public-coder-ducktape-2` | `b49c3b9d-6b47-4d23-ba91-05ead3578388` |                595 |
| `public-coder-ducktape-2` | `ac431605-8d22-4bf8-a48b-618864b7056f` |                139 |

All three blocked sampler records were already closed and archived in the Dispatcher.
None held a live lease, active turn or pending intent. Their stored reasons distinguish
three different stopping points.

- `03837159-b433-4755-9460-bc38ec3b471e` — `execution environment is STATE_SUSPENDED`.
  The executor refused initialization before dispatch.
- `8b965921-f1e9-4ad5-9cc6-7b27ded7960a` — `setup exited with status 128`. Setup runs once.
- `e6a01e12-f1d4-4154-adcc-872c5802af89` — `execution ended before its external effects could be confirmed`.
  Archiving does not settle those effects. We left the block in place.

**December 17 follow-up.** The three attached Environments have since been deleted. The blocked
Sampler records remain archived with their uncertain effects unresolved; Environment deletion did
not remove their History or settle those effects.

## Earlier staging incidents

### October 26 · retained volumes constrained resume

Both claims pinned `public-coder-ducktape-2` to `ovh-ns102453`. Memory requests blocked
resume until a stateless GitLab replica moved. [Pod placement options](../plans/vm_block_storage.md#pod-placement)

### October 27, 2026 · VM compute survived its state mount

KubeVirt launcher UID `82f4571f-6a68-4839-9f27-088cdbf26af9` for `public-coder-ducktape-1`
lost its `virtiofs-state` container at 07:26:02. Kubernetes recorded `OOMKilled`, exit 137,
restart count 0. The Pod's `Never` policy left compute running without the persistent state
transport. Session `2192278f-92e9-45ad-9e5e-9abc9f377cc3` had no recorded completion for
`exec-060978d8-017f-4962-957b-c0736425ffa8`. The tool reported `Invalid cross-device link`.
The cause of the memory charge remains unknown.
[Pod evidence](../debug/virtiofs_state_oom.md#deployed-evidence) · [#12203](https://github.com/agentydragon/ducktape/issues/12203)

### October 29 · executor loss report

Repeated executor-container OOMs interrupted Qwen CI collection in Thread
`68f0e6ea-d4cf-4dab-8d39-0aa479843c9a`. Files survived. The agent saw transport errors and
missing processes. [Loss notice](../plans/task_dag.md#agent_executor_loss_notice--tell-agents-when-executor-restarts-or-kills-lose-their-processes)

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

### November 23 · archived Sessions blocked Identity cleanup

On [`public-coder-ducktape-3`](https://agentplane-staging.allegedly.works/#/sandboxes/public-coder-ducktape-3)
the operator saw three archived Sessions listed as blockers, `4a52cdbf-2436-4878-8a51-b162574da0a5`,
`7d17ea9a-43f1-4b77-a6a9-84429aea2283` and `d76abba7-10d1-4f77-9d40-3a828c2f75c7`.
[Archive decision](../plans/session_lifecycle.md#which-bindings-should-archive-release)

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

On December 7, missing state and workspace devices `/dev/drbd1199` and `/dev/drbd1200` left the
Pod on `wyrm2` at `Init:0/1`. LINSTOR report `6B13C815-8F5C0-000000` traced this to an HDD thin-pool
error aborting the batch containing the SSD resources. The operator reactivated the devices
December 10 at 01:54. The [storage incident](https://github.com/agentydragon/ducktape/issues/23196)
establishes a startup failure. No deletion was attempted.

### December 10 · Pod never scheduled

`public-coder-ducktape-ssd-6` stayed Pending. The SSD claims selected a node that conflicted
with the bound volumes' affinity. This Pod never ran the Runtime. No deletion failure was
observed. [Unused Sandbox deletion](../plans/session_lifecycle.md#when-can-deletion-skip-the-runtime)

### December 8 · a projected settings change broke a retained Pod

The old Runtime image in `public-coder-ducktape-2` restarted against a newer shared ConfigMap
and reported `json: unknown field "shell"`. Changing the template left the existing Pod on
the old reader. See the [current settings contract](../AGENTS.md#settings).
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
