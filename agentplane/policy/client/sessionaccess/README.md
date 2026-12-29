# Session access by Identity

A PolicyBinding pins the requesting Identity by UID. Each `session_access` rule in its
PolicySets pins one execution Identity by UID, or names the binding's subject with `self: true`. For example, to grant the parent read and
control of every current and future Session of one worker:

```yaml
type: session_access
targetIdentity:
  uid: 10000000-0000-4000-8000-000000000001
operations: [control]
```

- **read** covers Dispatcher records and receipts, and retained History including streams.
- **control** includes read, input, cancellation, interruption, model and effort changes and
  closure. A controller can direct a worker to exercise its privileges. The controller remains
  the recorded caller; it cannot present the worker's credentials or inherit its grants.
- **create** permits opening a Session as the target, independently of read and control.
  Placement and setup authorization still apply. A creation receipt grants no subsequent access.
  With `targetIdentity: {self: true}`, one set bound to all Identities lets each create Sessions
  as itself and as no other. Self takes only create.
- **send_inbox_message** permits appending messages to the target's Session inboxes, independently of the others.
  A message is content for the recipient to weigh, not a command it must run.

An authenticated Identity has read, control and send_inbox_message over its own Sessions. Explicit operations union
across active bindings. No grant follows a target name through Identity replacement. History uses
the recorded execution Identity even after closure or Environment removal. The number of attached
Environments does not affect the decision. A command can still fail because execution is unavailable.

Deploy policy readers before issuing grants. Enforce read scope before filtering or paging, and
recheck access on streams and before delivering queued commands. New launchers should bind the
parent to the worker Identity, with lifetime and cleanup tied to that worker. Do not translate old
Environment grants into broader Identity rights automatically. No backfill is required for stopped or
archived workers. Review still-active workflows before retiring their broker path.
