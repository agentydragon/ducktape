# One inbox with optional replacement keys

Suppose three entries arrive while an agent edits a file:

| Cursor | Key           | Body                         |
| ------ | ------------- | ---------------------------- |
| 51     | `ci`          | Lint running on abc          |
| 52     | `comment/901` | Please add a regression test |
| 53     | `ci`          | Lint failed on abc           |

A compacted read through 53 returns **52 and 53**, in that order. The
publisher chose which entries describe successive versions of the same
thing. The agent gets one page and acknowledges one handled prefix.

The [XDG notification portal](https://github.com/flatpak/xdg-desktop-portal/blob/383383e02538af1487e14b9e2acda7a3684bc410/data/org.freedesktop.portal.Notification.xml#L49-L59)
lets an app update a notification by reusing its ID. It separately lets
the app ask to show the update as new. Likewise, publishing a new value
needn't wake the agent every time.

## What moves through the system

A publisher sends an **update**. Dispatcher records it as an **entry** at
a cursor in the receiving Session's inbox. One **inbox prompt** can tell
the harness about multiple entries. A prompt can wake an idle agent.

These are proposed names for the existing [Dispatcher RPCs](../../controlplane/session_dispatcher/api/session_dispatcher.proto):

| Caller          | Proposed name      | Current RPC                  |
| --------------- | ------------------ | ---------------------------- |
| Publisher       | `PublishUpdate`    | `DeliverProviderObservation` |
| Receiving agent | `ReadInbox`        | `ReadMailbox`                |
| Receiving agent | `AcknowledgeInbox` | `AcknowledgeMailbox`         |

## Publisher → Dispatcher

`PublishUpdate` carries an update ID (today's `source_event_key`), a body
and optionally a replacement key with a revision. Retry with the same
update ID and payload. A newer value gets a new update ID and revision,
keeping the same replacement key. Dispatcher scopes the key to the
authenticated publisher and subscription instance. It retains the highest
accepted revision across restarts, ignores stale revisions and rejects
conflicting values at the same revision.

For a watch on PR 42, GitHub Observer publishes a complete CI snapshot
under `ci`. Put the head SHA in the value so a push supersedes the old
head's checks. Use a separate key for each comment, or omit the key to
keep every edit. If lint recovers, publish a passing snapshot.

[GitHub Observer](../../subscriptions/docs/api.md#github-webhook-ingestion-and-matching)
already reconciles PR facts. It would assign a revision to the combined
snapshot because observation sequences are local to an event category.
Mark missing checks unknown. Never apply a late success on abc to a new
head def.

## Receiving agent → Dispatcher

1. `CreateSubscription` selects what to follow. A proposed CI snapshot
   option lets the observer publish the current rollup for the PR.
2. `ReadInbox(after_cursor=50, compact=true)` takes a bounded page in
   cursor order, then keeps the last entry for each key **within that page**
   and every unkeyed entry. The default raw read stays contiguous.
3. After handling the page, `AcknowledgeInbox(through_cursor=53)` covers
   the prefix including superseded entries. Stop before any unhandled
   entry. A concurrent update at 54 stays pending.
4. `CancelSubscription(S)` stops future delivery and preserves past entries.

Compaction only hides an entry when a later entry on the same page
supersedes it. The final entry of a nonempty page therefore always survives.
Use its cursor for the next read. For example, if the page ends at 52,
return both 51 and 52 even if 53 already exists. This saves context but
still stores the original log.

## Example: watching PR 42

The diagram uses the proposed names, CI snapshot option and compacted
reads. It omits update IDs for brevity. Observer opens the stream and
Dispatcher sends assignments back on it. Inbox prompts are ordinary harness
inputs. Assume the agent handled the initial subscription decision and
other entries through cursor 50.

```mermaid
sequenceDiagram
    participant O as GitHub Observer
    participant D as Dispatcher
    participant A as Agent
    O->>D: WatchProviderSubscriptions(github)
    A->>D: CreateSubscription(PR 42, CI snapshots and reviews)
    D-->>A: Subscription S pending
    D-->>O: Stream upsert S
    O->>D: DecideProviderSubscription(S, accepted=true)

    O->>D: PublishUpdate(S, ci, v1, abc lint running)
    O->>D: PublishUpdate(S, comment/901, v1, add test)
    O->>D: PublishUpdate(S, ci, v2, abc lint failed)
    D-->>A: Inbox prompt through 53, review and failing lint
    A->>D: ReadInbox(after_cursor=50, compact=true)
    D-->>A: 52 review, 53 lint failed

    Note over O,A: A new push arrives while the agent handles the page
    O->>D: PublishUpdate(S, ci, v3, def checks unknown)
    A->>D: AcknowledgeInbox(through_cursor=53)
    Note over D: Cursor 54 stays pending
    O->>D: PublishUpdate(S, ci, v4, def all passed)
    D-->>A: Inbox prompt through 55, new head def passed
    A->>D: ReadInbox(after_cursor=53, compact=true)
    D-->>A: 55 all passed
    A->>D: AcknowledgeInbox(through_cursor=55)
    A->>D: CancelSubscription(S)
    D-->>O: Stream removed_id=S
```

## When to wake

The observer knows which changes matter. It can flag a new failure or
completion for attention. Dispatcher applies the wake policy, combines
pending changes and preserves prepared prompt text on retry. A worker
should recheck the head before acting. If an announced failure clears,
publish the recovery explicitly.

Compare wakes, stale actions and missed reviews with the
[summary-only experiment](prior_art.md#experiment-vary-content-before-timing).
For “does it need work now?”, the current CI snapshot can suffice. For
“did it ever fail?”, keep the failure as an unkeyed event. Arrival times
alone can't tell us which transitions were safe to replace.
