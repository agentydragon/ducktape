# Recovering a blocked Session

A blocked Session has unresolved native effects, a required one-shot setup failure, or a live
runtime handle whose cleanup cannot safely be confirmed. Provider sampling and compaction recover
through bounded durable attempts; permanent or exhausted provider failure ends the command and
leaves the Session available for the next input. Ordinary
executor connection and operation uncertainty is settled at the nested tool boundary and does not
by itself block the Session. The sampler never automatically replays a possibly accepted external
operation.

Use the `SamplerAdmin` API for `GetSession`, `GetCommand`, `ReadProviderRequest` and
`RecoverSession`. Its caller must be listed separately in `admin_service_callers`.

## Investigate a PostgreSQL lock wait

The staging PostgreSQL cluster logs waits that reach `deadlock_timeout` (1 second).
A wait record identifies the waiting backend and SQL statement. Its detail identifies
the holding backend or wait queue. Match the wait time and `connection_from` to the
sampler pod's error. Search both database pods to cover a primary change during the incident.

Sampler and History operations using `postgres.NamedTransaction` set a transaction-local
`application_name` and log transactions lasting at least one second. Look for
`slow PostgreSQL transaction` in the service logs. Match the holding backend PID to
`pg_backend_pid` and the wait time to the interval from `started_at` to `ended_at`.
The `operation` identifies the caller. Include the time interval in the match because a backend
PID can serve several transactions. A chain of short transactions can exhaust a waiter's
deadline without any one holder crossing the logging threshold.

Query [Loki](../../../cluster/docs/troubleshooting.md#loki-log-retrieval--use-this-for-logs-of-pods-that-no-longer-exist)
for the incident's time window if the pods have rolled.

```logql
{namespace="agentplane-staging", pod=~"postgres-[0-9]+", container="postgres"}
| json database="record.database_name", db_message="record.message"
| database="central_sampler"
| db_message=~".*(still waiting for|acquired .* after|canceling statement).*"
```

For recent logs on running pods, use this command.

```bash
kubectl logs -n agentplane-staging -l cnpg.io/cluster=postgres -c postgres --since=15m --tail=-1 |
  jq -c '
    select(.record.database_name == "central_sampler") |
    select(.record.message | test("still waiting for|acquired .* after|canceling statement")) |
    {ts, record: (.record | {process_id, connection_from, message, detail, context, query})}
  '
```

For a wait still in progress, run this read-only query on the primary in `central_sampler`
using an authorized database connection that can view the matching backends. The wait log
identifies the blocker by PID. The live snapshot also shows its current or last statement,
transaction age, and whether it is itself waiting on a lock or I/O.

```sql
SELECT waiter.pid AS waiter_pid,
       waiter.application_name AS waiter_operation,
       waiter.wait_event AS waiter_event,
       waiter.query AS waiter_query,
       blocking.pid AS blocker_pid,
       blocker.application_name AS blocker_operation,
       blocker.state AS blocker_state,
       clock_timestamp() - blocker.xact_start AS blocker_xact_age,
       blocker.wait_event_type AS blocker_wait_type,
       blocker.wait_event AS blocker_event,
       blocker.query AS blocker_query
FROM pg_stat_activity AS waiter
CROSS JOIN LATERAL unnest(pg_blocking_pids(waiter.pid)) AS blocking(pid)
LEFT JOIN pg_stat_activity AS blocker ON blocker.pid = blocking.pid
WHERE waiter.datname = current_database()
  AND waiter.wait_event_type = 'Lock';
```

## Lost host and lost owner settle automatically

A Session whose JavaScript host is gone (Pod replaced, host process restarted) or whose owner
generation left work behind (lease lost, drain deadline) is not blocked and needs no operator. The
next owner settles it before its next model step, in one transaction: every unresolved intent is
abandoned with `remote_outcome: unknown` and `automatic_replay: false`; live cells and nonterminal
process handles become `abandoned`, keeping each handle's last cursor and retained output; the
model tool call of a lost cell gets a failed output naming the nested calls with unknown outcome;
a pending provider request is abandoned with `output_committed: false` and continues within its
original step and remaining attempt budget using fresh reset context (its partial stream is not
an external effect); the JavaScript epoch advances and a model-visible
notice lists what was abandoned. The `CODE_HOST_LOSS` boundary record names the previous and next
host, the abandoned intents, cells and handles, and whether the Session was unblocked. The turn
then continues and the model decides what to do. Work scans also select a Session that an earlier
owner had blocked whose recorded host is gone, so it settles when the next runtime starts.

Reconcile any possibly completed external effect before asking the model to repeat it: the notice
is the model's only signal that a nested `exec_command` or `apply_patch` may have run.

The rest of this document covers the state that still waits for an operator: a Session blocked on
the host that still serves it after an interrupt whose cleanup could not confirm every handle.
It settles the same way once that host is replaced, or an operator recovers it earlier with
`RecoverSession`. The same API also handles retained blocks from earlier sampler images, including blocks with no
remaining unresolved handles or intents after the operator reviews the recorded boundary evidence.

The Code Mode host binding is independent of executor reachability. Attaching JavaScript does not
open an executor stream or prepare the workspace; the sampler acquires execution when a command,
patch, configured setup script, or other executor RPC needs it. Restoring live process handles
retains their exact native session ID; a new binding with no live remote handles may initialize a
fresh session. Live JavaScript cells alone do not require an executor session. A failed initial connection or
reconnect rejects the current nested tool promise, records the initialization attempt separately,
and leaves the Session and JavaScript host available. The failed command was not dispatched. If no
native session ID was retained, a later explicit tool call may open a new empty native session; an
uncertain first open can leave an empty session until Codex's normal 30-second detached-session
expiry. Within one incarnation, a retained ID must be resumed exactly. A structured, authenticated
incarnation-change response for the same Sandbox UID permits automatic rebinding at initialization:
the sampler records the new fence, abandons old process handles while retaining observed output,
and queues a model-visible notice before opening a fresh session. Central JavaScript state survives;
prior mutations are never replayed. A failed or ambiguous resume never silently clears the binding or substitutes a
fresh session.

An executor operation whose remote outcome is unknown rejects its own tool promise and records
`remote_outcome: unknown` and `automatic_replay: false`. The affected process handle is marked
abandoned with its last read cursor and observed output; this does not mean the remote command failed
or exited. The cell may catch the error and continue, or an uncaught rejection produces the normal
`Script failed` result. Later explicit executor calls may reconnect, but the failed operation is not
replayed. An abandoned `write_stdin` handle rejects before sending input. Reconcile any possibly
completed external effect before asking the model to repeat it.

An ordinary connection failure is catchable at the execution call:

```javascript
try {
  text(await tools.exec_command({ cmd: "pwd", yield_time_ms: 1000 }));
} catch (error) {
  text(String(error));
}
text("JavaScript continues even if the executor is unreachable.");
```

When following an existing process with `write_stdin`, a failure can include output already
observed. The pinned Code Mode host rejects with a primitive string, so `error.message` is
unavailable. For a process handle previously returned by `exec_command`:

```javascript
try {
  text(await tools.write_stdin({ session_id: processId, chars: "", yield_time_ms: 1000 }));
} catch (error) {
  const message = String(error);
  let failure;
  try {
    failure = JSON.parse(message);
  } catch {}
  if (failure?.observed_output) text(failure.observed_output.text);
  text(failure?.message ?? message);
}
```

`after_seq` is the last observed read cursor, not proof of process exit. The error view shows at most
8 KiB of retained bytes plus an omission marker and labels both retained and display omissions. To
inspect all retained bytes, call History’s `ReadSessionEvents` for the public Session and find the `tool` result
`BoundaryRecord` whose JSON payload
matches `failure.process_id` and, when present, `failure.intent_id`; its
`buffered_output_base64` contains the bytes. This
does not authorize repeating the failed operation. If the record has multiple fragments, concatenate
their payloads in `fragment_index` order for the same `record_id` before parsing the JSON.

If idle process reconciliation loses the transport while reading a process, it marks the process
abandoned with its last observed cursor and buffered output, then returns control to the scheduler.

Use the API to inspect the durable record:

1. Call `SamplerAdmin.GetSession` and read `blocked_reason` for the unresolved intent or handle.
2. Call `SamplerAdmin.GetCommand` for the active or last command. Its `failure_reason` explains the command
   outcome when a command was active.
3. With separate [History read access](../../history_service/README.md#read-and-follow-one-session),
   run `agentplane history read-session-events SESSION_ID --after 0 --limit 100` for the same
   Session. Start with `--after 0` or the last cursor
   already inspected. For each full page, resume after its final entry. For a short page, check
   `settlements` and `removed` through `last_cursor`. Compare that tail with `attached.last_cursor`
   from step 1. If export lags, wait for it to catch up and read again. Inspect `ExecutionProgress`
   and linked `BoundaryRecord` entries by correlation ID. Require all fragments before decoding.
   If History is unavailable, export is disabled, or evidence is missing, leave the operation
   unresolved until you can establish its outcome independently. Absence does not prove it never ran.
4. Reconcile the named provider request, executor process, or JavaScript cell with the external
   system using its retained evidence. Confirm whether its side effects occurred before deciding
   what work to perform next.

Do not resubmit an uncertain operation or edit the database to clear `blocked` or `pending`. After
reviewing the evidence, an authorized caller may explicitly abandon a blocked cell/runtime failure:

```text
SamplerAdmin.GetSession(session_id) -> attached.last_cursor
SamplerAdmin.RecoverSession(session_id, expected_cursor=attached.last_cursor, operator_note=review_summary)
```

The caller must be authenticated as the same account that opened the Session. Recovery requires an
expired owner lease and the current attached cursor, so a stale review cannot clear a newer failure.
It supports unresolved cell, nested tool, and executor intents, and lost live cells or process
handles. Existing blocked Sessions are not cleared automatically by the executor uncertainty
contract; this explicit review remains available for older blocked executor boundaries and other
supported failures. One unresolved provider-sampling intent is also supported when it exactly matches the
pending pointer and no other unresolved intent, live cell/process, or unanswered model call exists.
The operator must inspect the retained provider request and stream evidence first. The provider
may have completed or charged for the request. Recovery records that outcome as unknown, abandons
the response without replay, and adds a model-visible notice. A streamed prefix is evidence, not
committed model output; no sampler tool call from it was dispatched before the atomic provider
`Finish`. The original command remains `UNKNOWN`, and a new user input continues the same Session
from its last committed context. In that same transaction, `ConversationReconciled` marks the
abandoned sampling intent's observed items `ABSENT`, including completed items within its unfinished
response. History retains their content and can show that it is not retained in context. Earlier
committed responses and already executed tools remain unchanged, including earlier steps in the same
turn. Recovery does not salvage a completed reasoning item from the abandoned response.

Recovery also repairs older rejected cell calls that retained a pending pointer: the
known rejected result is preserved, and the missing model output reports that no runtime operation
was dispatched for that call. Other live handles are still abandoned under the same operator review.
Compaction and required one-shot setup failures remain blocked and require a new Session.

If the Sandbox's Pod was replaced, the operator may also provide
`replacement_incarnation_uid` after verifying the new Pod belongs to the same Sandbox and retains
its workspace. This changes only the stored incarnation fence, never the Sandbox destination.
Recovery abandons the old execution handles, clears the retained native session, and records both
UIDs. Subsequent calls must authenticate the supplied incarnation; a stale or wrong UID is refused.
Omitting the field preserves the existing fence during this recovery. Ordinary execution initialization
can automatically adopt a verified new incarnation of the same Sandbox UID without this operator step.

Recovery preserves every request and boundary record, writes an `abandoned` result with
`remote_outcome: unknown` and `automatic_replay: false`, and completes unanswered model calls with
an aborted output matching each call ID. It retains provider history and adds a model-visible note
that remote effects may have occurred and prior `store()` / `load()` values and live-cell handles are
unavailable to the continuation. It does not kill remote processes or report them exited; their
retained status becomes `abandoned`. The owner generation and JavaScript session epoch advance
together, fencing late writes and ensuring a new logical JavaScript session on any replica. The old
shared host may retain inaccessible session memory until it exits; recovery removes the active
executor binding and creates no binding for that old session. Recreate required state in a new cell.
Reconcile external effects separately before deciding what work to perform next. Recovery never
replays an uncertain provider or executor operation.

A known rejection with `blocked` false has its command outcome recorded as failed, and later input can
continue without replaying the rejected operation.
