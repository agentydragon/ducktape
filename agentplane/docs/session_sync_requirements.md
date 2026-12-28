# Session sync requirements

What any implementation that gets a Session's rows and bodies into the browser has to do, with
stable IDs to cite. Each says where it comes from, because a requirement nobody can source is a
preference and should be argued as one. The deployed design, and where it falls short of these, is
[Session view synchronization](session_view_sync.md).

## Constraints — not traded away

| ID  | Constraint                                                                                               | Source                                               |
| --- | -------------------------------------------------------------------------------------------------------- | ---------------------------------------------------- |
| C1  | The Session view is a **fold of History's normalized Events**, and the browser does the folding.         | Owner, 2026-12-23: chose the frontend fold           |
| C2  | Every read is **authorized by the app**, and no browser reaches History directly.                        | The App's `history` caller facade                    |
| C3  | Deployed state is **disposable** — a schema or epoch change resets staging rather than migrating.        | <../AGENTS.md> § Deployed state is disposable        |
| C4  | The runner event log is the source of truth; the fold is derived, and a changed fold rereads the Events. | [Session view synchronization](session_view_sync.md) |

**C2 is about auth, not about who picks the window.** A client asking for rows 50–150 of a Session it
may read asks for nothing it is not entitled to. What C2 forbids is a bound reaching outside the
authorized Session, a request letting one reader pull unbounded volume, and any path that skips the
app.

## Product behaviour

| ID  | Requirement                                                                                                                                                                                | Source                                               |
| --- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------- |
| P1  | Opening a Session shows its **tail** quickly — not its history.                                                                                                                            | Product decision, 2026-09-22                         |
| P2  | New items and revisions appear **live**, with no user action.                                                                                                                              | Product behaviour                                    |
| P3  | An existing item can change **anywhere in history**, not only at the tail.                                                                                                                 | [Session view synchronization](session_view_sync.md) |
| P4  | A reader can scroll back **arbitrarily far**, incrementally, with bounded work per step.                                                                                                   | Product behaviour                                    |
| P5  | The reader's **place survives every sync event**: no DOM teardown, no scroll jump, nothing already shown withdrawn.                                                                        | Owner, 2026-09-22                                    |
| P6  | A **transient disconnect** keeps what is on screen and resumes without refetching it.                                                                                                      | Owner, 2026-09-22                                    |
| P8  | **The client chooses its content selection** — text, reasoning, tool arguments, output — and that choice composes with streaming. Selecting nothing still returns metadata and references. | [§ Reads](session_view_sync.md#reads)                |
| P9  | Pending and optimistic commands reconcile after a lost reply.                                                                                                                              | Product behaviour                                    |

**P8 is not an optimisation to bake into the protocol.** "Reasoning is lazy, text is eager" is the
client's choice to make, per reader.

**P10 — bounded browser state is deferred.** The current product accepts that the Session store
retains loaded rows and bodies until the tab closes. Long content remains load-on-demand. This
preserves P10 as a stable reference for the **D6** desire below, but it is not an acceptance gate
for the current sync implementation.

## Sync semantics

| ID  | Requirement                                                                                                                                | Source                                                                                      |
| --- | ------------------------------------------------------------------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------- |
| S1  | A body never renders content its **own reference does not name** — no showing a later revision's bytes under an older revision's metadata. | `sessions/history_sync/window.test.ts`: a cut body's rest is read at its own Event's cursor |
| S2  | Rows render in **Session order** whatever order they arrive in.                                                                            | P2, P4                                                                                      |
| S3  | A reader can distinguish **"caught up"** from "still arriving", per whatever unit it subscribes in.                                        | `FollowSession`'s `caught_up` frame                                                         |
| S4  | A revision to a row the reader **currently holds** always reaches it. No silent staleness.                                                 | P2, P3                                                                                      |

**S4 forbids the tail-only assumption.** Session views usually change near their tail. That is an
observation about traffic and must not become an assumption in the protocol: an edit in the middle
of a reader's window is delivered on the same terms as an edit to the last row. The trap is that
`entity_index` and `revision_cursor` are independent axes — a row written long ago and edited just
now has a low index and a high revision. A delta filters on both, the window by index and freshness
by revision; one that conflates them into "everything after cursor X" implements the tail-only
assumption. So do scanning only the last _K_ rows for changes, a changes feed that keeps only recent
entries, and ordering a window query by revision and truncating it.

A reader may stay subscribed to the tail while it looks elsewhere, so it can tell the Session is
moving and keep `view_state` current. That is a permission, not a requirement.

## Efficiency

| ID  | Requirement                                                                                                                           | Source                                                                                                                |
| --- | ------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------- |
| E1  | Requests on open are **O(1)** in Session size.                                                                                        | Measured on `agentplane-testing`, 2026-09-22: about 0.4 s a request, cold shape or warm, about sixty on the open path |
| E2  | Bytes on open are bounded by **what is rendered**, not by Session length.                                                             | P1                                                                                                                    |
| E3  | Streaming adds **≈0 requests** per arriving item.                                                                                     | E1's round-trip cost                                                                                                  |
| E4  | Scrolling back loads **only the new page** — not the window a reader already holds.                                                   | Owner, 2026-09-22                                                                                                     |
| E5  | Nothing already held is **re-transferred**; revalidation over retransfer.                                                             | E2, E4                                                                                                                |
| E6  | **No timer polling.** Updates arrive over a held connection — WebSocket, SSE or long poll — never a request re-issued on an interval. | Owner, 2026-09-23                                                                                                     |

**E6 allows a long poll.** A request the server holds until something changes, and the client
re-issues when it returns, waits on a change rather than on a clock. What E6 rules out is a request
sent every _n_ seconds whether or not anything changed: an idle reader makes no requests.

## Operability

| ID  | Requirement                                                                                               | Source                                             |
| --- | --------------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| O1  | Per-reader server state is **bounded**, and preferably **shared** between readers of one Session.         | [Server memory](session_view_sync.md#requirements) |
| O2  | The sync tier scales **horizontally**; staging runs two app replicas.                                     | <../app/README.md>                                 |
| O3  | **Debuggable**: what a client is subscribed to, and why it received a given row, is answerable from logs. | Owner, 2026-09-22                                  |
| O4  | **Few moving parts.** A design that needs a new engine owes an argument that the problem needs one.       | Owner, 2026-09-22                                  |

## Desires

Weighed, not required. A design that fails a desire owes an argument that what it wins elsewhere is
worth more.

- **D1 — moving the window never re-sends what the client holds.** Closing the previous watch and
  opening `O(1)` new ones is fine; the new watch must not send data the client already has. A client
  holds rows 100–200 at revision 9932 and the reader scrolls up to 50–150: it fetches 50–99, learns
  of any change to 100–150 since revision 9932, and drops 151–200. It must not receive 100–150 again.
  Subscription count is free; re-transfer is the cost. A viewport that is one changing predicate
  re-sends its overlap; non-overlapping partitions and a client that states what it holds do not. A reader that drops a page and scrolls
  back to it re-downloads it — that is the cost of bounding held pages (D6), not a D1 violation.
- **D2 — no seam between windowed and on-demand content.** Whether a body streams or is fetched is
  one mechanism with a parameter, not two code paths that behave differently.
- **D3 — incrementally reachable.** A design reachable in steps, each shippable and better than the
  last, beats one that has to land whole.
- **D4 — streaming costs the delta.** Tokens appended to a body cost the client traffic in
  proportion to what was appended, not a re-send of the prefix it holds. Owner, 2026-09-23.
- **D5 — a completed body is eventually stored once.** Once a message has finished streaming, it is
  at some point compacted to its final version: a constant number of rows per completed body, not
  one chunk per appending batch and one manifest per revision. Compaction does not change the
  content, so it is not a new version: a reader holding the body refetches nothing. Owner,
  2026-09-23.
- **D6 — bounded browser state.** A long-open tab may evict loaded rows and bodies outside the tail
  and reading window. The current implementation retains loaded rows and bodies until the Session
  closes; the owner accepts this cache growth for now because long content is loaded on demand.
  Revisit if observed resource pressure justifies the added eviction and revisit complexity. Owner,
  2026-09-28.

**D4 is given by the Events.** A delta entry carries only the text it appends, and a reader that
holds a body reads on from its offset. What fails D4 is re-sending a body whole on each change.

**D5 is safe because the fold is derived (C4):** an intermediate revision's body can always be
rebuilt from the event log, so compaction deletes nothing unrecoverable.
