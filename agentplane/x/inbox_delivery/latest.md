# One inbox with optional notification keys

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

## Publisher → Dispatcher

Extend `DeliverProviderObservation` with an optional notification key and
revision. Keep the existing `source_event_key` unique per publication and
stable on retries. Scope a notification key to the authenticated provider
and subscription instance. An entry without a notification key always
stands alone. Other publishers and overlapping watches can't replace it.

For subscription S to PR 42, GitHub Observer might use these local helpers:

- `PublishStatus(S, ci, revision, snapshot)` supplies the first complete
  value or a newer one. Put the head SHA in the value so a push supersedes
  the old head's checks. Use a separate key for each comment, or omit the
  key to keep every edit.
- `WithdrawStatus(S, ci, revision)` publishes a withdrawal under the same
  key. It supersedes the previous value and cancels pending attention for
  that key. It can't erase text already sent to a model.

Both use the same delivery RPC. Dispatcher retains the highest accepted
revision per key across restarts and withdrawals. Ignore stale revisions
and identical retries; reject conflicting values at the same revision.
Otherwise a delayed publication could revive a withdrawn notification.

[GitHub Observer](../../subscriptions/docs/api.md#github-webhook-ingestion-and-matching)
already reconciles PR facts. It would assign a revision to the combined
snapshot because observation sequences are local to an event category.
Mark missing checks unknown. Never apply a late success on abc to a new
head def.

## Receiving agent → Dispatcher

1. `CreateSubscription` selects what to follow. A proposed CI snapshot
   option lets the observer publish the current rollup for the PR.
2. `ReadMailbox(after_cursor=50, compact=true)` returns the visible entries
   in a bounded prefix and the last cursor examined, `scanned_through`.
   This opt-in view keeps the newest value per key **within that prefix**.
   It leaves unkeyed entries intact and suppresses withdrawn values.
3. After handling the page, `AcknowledgeMailbox(through_cursor=53)` covers
   the scanned prefix, including superseded entries. Stop before any
   unhandled entry. A concurrent update at 54 stays pending.
4. `CancelSubscription(S)` stops the watch.

Keep raw reads contiguous. A compacted page can have gaps or even be empty
after a withdrawal. Report the scanned boundary explicitly so the agent
can advance safely in either case. Never use an unseen later page to
suppress an entry on this page. Different pages can therefore expose
successive versions. This first experiment saves context but still stores
the original log.

## Example: watching PR 42

These are abbreviated [Dispatcher RPCs](../../controlplane/session_dispatcher/api/session_dispatcher.proto).
Keys, revisions, the CI snapshot option and compacted reads are proposals.
Observer opens the stream and Dispatcher sends assignments back on it.
Notices are ordinary harness inputs. Assume the agent handled the initial
subscription decision and other entries through cursor 50.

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

    O->>D: DeliverProviderObservation(S, ci, v1, abc lint running)
    O->>D: DeliverProviderObservation(S, comment/901, v1, add test)
    O->>D: DeliverProviderObservation(S, ci, v2, abc lint failed)
    D-->>A: Notice through 53, review and failing lint
    A->>D: ReadMailbox(after_cursor=50, compact=true)
    D-->>A: 52 review, 53 lint failed, scanned through 53

    Note over O,A: A new push arrives while the agent handles the page
    O->>D: DeliverProviderObservation(S, ci, v3, def checks unknown)
    A->>D: AcknowledgeMailbox(through_cursor=53)
    Note over D: Cursor 54 stays pending
    O->>D: DeliverProviderObservation(S, ci, v4, def all passed)
    D-->>A: Notice through 55, new head def passed
    A->>D: ReadMailbox(after_cursor=53, compact=true)
    D-->>A: 55 all passed, scanned through 55
    A->>D: AcknowledgeMailbox(through_cursor=55)
    A->>D: CancelSubscription(S)
    D-->>O: Stream removed_id=S
```

## When to wake

The observer knows which changes matter. It can flag a new failure or
completion for attention. Dispatcher applies the wake policy, combines
pending changes and preserves prepared notice text on retry. A worker
should recheck the head before acting. If an announced failure clears,
publish the recovery explicitly.

Compare wakes, stale actions and missed reviews with the
[summary-only experiment](prior_art.md#experiment-vary-content-before-timing).
For “does it need work now?”, the current CI snapshot can suffice. For
“did it ever fail?”, keep the failure as an unkeyed event. Arrival times
alone can't tell us which transitions were safe to replace.
