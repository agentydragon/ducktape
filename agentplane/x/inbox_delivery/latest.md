# One pending status per PR

Suppose ten checks start and nine finish while the agent edits a file.
On its next read the agent wants “PR 42 at abc123: lint failed, eight
passed, one running.” If a reviewer also requested a change, the agent
needs that comment even if every check has since passed.

This proposal gives Dispatcher two interfaces. GitHub Observer publishes
the current status. The agent reads and acknowledges its own copy.

## Receiving agent → Dispatcher

1. `CreateSubscription(PR 42, ci=latest, reviews=events)` opts into one current CI
   status. Reviews still arrive as individual ordered mailbox events.
2. `ReadPending()` lists changed statuses in this Session. Each result
   includes an opaque `item_id`, revision, snapshot, observation time and
   freshness. Reading leaves the item pending.
3. `Ack(item_id, revision)` marks that version and earlier ones handled.
   A newer version stays pending. Acknowledging an event prefix separately
   has no effect on statuses.
4. `CancelSubscription(S)` stops the watch and retires its current items.

## Publisher (GitHub Observer) → Dispatcher

Subscription S watches one PR, so the publisher can use `ci` as a stable
key within S. The head SHA belongs in the snapshot so a push replaces the
old head's checks.

- `PublishStatus(S, key, revision, snapshot)` creates the item on the first
  report. Each newer revision supplies the complete current value.
- `WithdrawStatus(S, key, revision)` retires that value and cancels unsent wakes
  for it while keeping the rest of the watch active.

[GitHub Observer](../../subscriptions/docs/api.md#github-webhook-ingestion-and-matching)
already shares refreshes across followers and reconciles current facts.
Have it compute a coherent snapshot for the selected checks and assign a
revision when the visible state changes. Individual observation sequences
are local to an event category. They can't order a whole PR. A partial
refresh must show missing information as unknown.

## Dispatcher → receiving agent

Dispatcher maps the subscription instance and publisher key to a stable
inbox item ID. It can send a notice naming that item and revision alongside
an event cursor. The agent uses the returned ID to acknowledge the status
without constructing the publisher's key. Dispatcher rechecks
[source access](../../subscriptions/docs/api.md#source-authorization) when
serving a snapshot, including after cancellation or loss of access.

Dispatcher persists the latest revision even after withdrawal so an old
retry can't restore the item. It ignores stale writes and identical retries,
rejects conflicting values at the same revision and rejects future acks.
Replacements never edit an immutable mailbox entry or reuse an event cursor.

## Example: watching PR 42

These are abbreviated [Dispatcher RPCs](../../controlplane/session_dispatcher/api/session_dispatcher.proto).
The delivery modes, `PublishStatus`, `WithdrawStatus`, `ReadPending` and `Ack`
are proposed.
Observer opens the stream and Dispatcher sends assignments back on it.
Notices reach the agent as ordinary harness inputs. The example skips the
initial subscription decision in the mailbox. Assume the agent has handled
events through cursor 50.

```mermaid
sequenceDiagram
    participant O as GitHub Observer
    participant D as Dispatcher
    participant A as Agent
    O->>D: WatchProviderSubscriptions(github)
    A->>D: CreateSubscription(PR 42, ci=latest, reviews=events)
    D-->>A: Subscription S pending
    D-->>O: Stream upsert S
    O->>D: DecideProviderSubscription(S, accepted=true)

    O->>D: PublishStatus(S, ci, 1, abc, 10 running)
    O->>D: PublishStatus(S, ci, 2, abc, 8 passed, 2 running)
    O->>D: PublishStatus(S, ci, 3, abc, 8 passed, lint failed, 1 running)
    D-->>A: Notice for X, lint failed on abc
    A->>D: ReadPending()
    D-->>A: X, revision 3, snapshot for abc

    Note over O,A: A push lands while the agent investigates
    O->>D: PublishStatus(S, ci, 4, def, checks unknown)
    A->>D: Ack(X, 3)
    Note over D: X at revision 4 stays pending
    O->>D: DeliverProviderObservation(S, review comment)
    D-->>O: Delivered at cursor 51
    D-->>A: Notice for X and event 51
    A->>D: ReadPending()
    D-->>A: X, revision 4, snapshot for def
    A->>D: ReadMailbox(after_cursor=50)
    D-->>A: Review comment at 51
    Note over A: Handle review against def
    A->>D: Ack(X, 4)
    A->>D: AcknowledgeMailbox(through_cursor=51)

    O->>D: PublishStatus(S, ci, 5, def, all passed)
    D-->>A: Notice for X, all passed on def
    A->>D: ReadPending()
    D-->>A: X, revision 5, snapshot for def
    A->>D: Ack(X, 5)
    A->>D: CancelSubscription(S)
    D-->>O: Stream removed_id=S
```

Observer must keep a late lint success on abc out of def's snapshot.
The agent should recheck the head before acting on revision 3.

## When to wake

Compare the current value with the last announced state. Keep running
counts fresh on read. Try waking for a new failure, a change of head that
invalidates an announced result, and completion of the watched checks.
Coalesce before preparing the notice; retry a prepared command unchanged.
Once a failure may have reached the worker, show recovery explicitly.
Withdrawal can't erase text already in a conversation.

Replay a failing check that succeeds before the next read. For “does it
need work now?”, the latest value can suffice. For “did it ever fail?”,
keep the failure event. Compare wakes, stale actions and missed reviews
with the [summary-only experiment](prior_art.md#experiment-vary-content-before-timing)
on the same inputs. Arrival times alone can't tell us which transitions
were safe to replace.
