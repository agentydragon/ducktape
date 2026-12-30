# One pending status per PR

Suppose ten checks start and nine finish while the agent edits a file.
On its next read the agent wants “PR 42 at abc123: lint failed, eight
passed, one running.” If a reviewer also requested a change, the agent
needs that comment even if every check has since passed.

Try an opt-in subscription: `watchPR(42, ci=latest, reviews=events)`.
Keep the existing ordered inbox for events. Add a separate set of current
items for `latest`. A notice can name both. Acknowledging an event prefix
must never dismiss a status the agent hasn't read.

## Replacement and withdrawal

Like a desktop notification, an item has a stable key. The provider owns
the key within a subscription: for CI use repository ID, PR number and
facet (CI). Include the subscription instance in the key's scope so a
cancelled watch can't update its replacement. The head SHA belongs in the
value. A new head replaces the previous head's checks.

| Proposed operation                 | Effect                                                                                                                  |
| ---------------------------------- | ----------------------------------------------------------------------------------------------------------------------- |
| `Replace(key, revision, snapshot)` | Publish a complete new value. Retain just the newest revision for this key.                                             |
| `ReadPending()`                    | Return each changed item once per listing with its revision, observation time and freshness. Reading leaves it pending. |
| `Ack(key, revision)`               | Advance this key's handled revision through the version read. A newer value remains pending.                            |
| `Withdraw(key, revision)`          | Remove the item and cancel unsent wakes for it. Retain the revision so older retries can't restore it.                  |

Persist the revision across restarts. Ignore older writes and identical
retries; reject conflicting values at the same revision. Reject a future
ack. Acknowledging a status leaves its current value available for lookup.

For example, the agent reads revision 17 with failing lint. A push produces
revision 18 with a new head and checks still unknown. An ack of 17 must
leave 18 visible. A late lint success on the old head must never turn 18
green. If the watch ends at 19, a retry of 18 can't reopen it. A notice
already delivered can still mention 17, so recheck the head before acting.

## Who computes the status?

[GitHub Observer](../../subscriptions/docs/api.md#github-webhook-ingestion-and-matching)
already shares refreshes across followers and reconciles current facts.
Have it compute a coherent snapshot for the selected checks and assign a
revision when the visible state changes. Individual observation sequences
are local to an event category. They can't order a whole PR. A partial
refresh must show missing information as unknown. Recheck
[source access](../../subscriptions/docs/api.md#source-authorization) when
serving a snapshot, including after cancellation or loss of access.

Dispatcher can apply replacements without knowing GitHub semantics. For
this mode only, publish the snapshot to the Session instead of appending
each CI transition. Keep the provider's existing evidence for diagnostics.
Never edit an immutable mailbox entry or reuse an event cursor.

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
