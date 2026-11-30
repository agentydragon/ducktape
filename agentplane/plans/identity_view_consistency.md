# Identity view: versioned reads, read-your-writes, one fixture

Design for `policy/identitycache` and its test fixtures. Part of
[Identity ownership § Readers behind PolicyService](identity_ownership.md#readers-behind-policyservice).
No production code is in this PR. No wire change is needed: one server behaviour change (slice 2) and
a proto comment.

## Problems (verified on `738d688d9b`)

- **Lost wakeups by construction.** `Changed()` (`identitycache/cache.go:55-62`) is a channel swapped on
  every change (`:82-86`) and "may close with no visible change". A caller must take it before reading.
  Three consumers: `identityChangeSource` (`environments/internal/controller/controller.go:1065-1075`,
  now correct), `followView` (`policy/reader/identities.go:49-72`, correct), `WaitCurrent` (`cache.go:66-80`).
  Misuse is silent; the reconciler had it.
- **No sync point after a write.** `CreateIdentity`/`DeleteIdentity` return after the API server accepts
  the write (`policy_controller/internal/rpc/identities.go:136,47`); `WatchIdentities` reaches views
  after the PolicyService informer, a coalesced wake and a re-diff (`rpc/watches.go:141-165,271-337`).
  Tests write CRs directly and race that: about 40 `Create`/`Delete` calls on Identity objects in ~20 test
  files (e.g. `environments/internal/service/service_test.go:407`, `action_service/internal/rpc/gate_test.go:306`).
- **Replacement window.** A same-name UID change is emitted as `removed(old)` then `upsert(new)`
  (`watches.go:313-334`); the client applies them as two views (`cache.go:204-207`), so a reader between
  them sees the name absent.
- **Duplicate abstractions**, inventory below.

## API

Package `identitycache`; the view type stays `*Cache` (one per process, 8 production `Start` sites).

```go
type Snapshot struct{ Version uint64 /* + immutable state */ }
func (c *Cache) Snapshot() Snapshot
func (s Snapshot) Lookup(name string) (auth.Identity, bool, error) // ErrStale unless current
func (s Snapshot) List() ([]auth.Identity, error)
func (c *Cache) WaitAfter(ctx context.Context, version uint64) (Snapshot, error) // first Snapshot with Version > version
func (c *Cache) WaitFor(ctx context.Context, o Observation) error  // until the view satisfies o
func Created(*policypb.Identity) Observation  // live with this name and UID
func Gone(name, uid string) Observation       // that incarnation is absent, deleting or replaced
// unchanged: Cache.Lookup, List, GetIdentityUID (one-shot reads), WaitCurrent (on WaitAfter), Run
```

- **Version** is process-local and starts at 1. It increases exactly when the pair (current?,
  identities) changes: snapshot complete with different content, any applied frame that changes the
  map, the grace timer turning the view stale (`cache.go:177-181`), and the first snapshot making it
  current. Reconnect with the same content does not bump it. Never on the wire, never compared across
  processes.
- **State is immutable** (copy-on-write on apply; tens of Identities), so `Snapshot()` is O(1) and a
  snapshot can serve several reads consistently.
- **Stale fails closed in the type.** `Snapshot.Lookup/List` return `ErrStale`; there is no way to read
  "absent" from a stale snapshot. Slice 2 of the [Sandbox Controller plan](sandbox_controller_identity_read.md)
  (stale gates only starts) distinguishes unknown from missing from the error alone.
- **Consumer loop** (level-triggered, cannot lose a change, coalesces bursts):

  ```go
  for version := uint64(0); ; {
      snap, err := view.WaitAfter(ctx, version)
      if err != nil { return err }
      version = snap.Version
      act(snap)
  }
  ```

  `act` must be idempotent: Version may also move for a change the consumer does not care about.

- `Changed()` is deleted once its consumers move (slice 5).

### Alternatives

| Option                                                       | Verdict                                                                                                                                                                                                                                                                      |
| ------------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Keep `Changed()`, fix docs and misuse                        | Rejected: "take before read" is unenforceable and the failure is silent; the reconciler already hit it.                                                                                                                                                                      |
| Event subscription (`Subscribe()` of upserts/removals/stale) | Rejected: a slow consumer either blocks the stream applier or drops events, and a dropped event is the lost-wakeup bug. Versions coalesce by design.                                                                                                                         |
| Per-name subscriptions                                       | Deferred, not rejected: `List` consumers (`followView`) and the stale transition need whole-view wakeups anyway, and requeue-all is a cached list plus one enqueue per Sandbox (dozens in staging). Add `Subscribe(name)` on top of `Snapshot` diffs if Sandbox count grows. |

## Read-your-writes

Two different needs; only the first is solved by a view method.

1. **Same process: a caller that writes, then reads its own view** (tests; launchers that write then read).
   `WaitFor(ctx, Created(resp.Identity))` after `CreateIdentity`; `WaitFor(ctx, Gone(name, uid))` after
   `DeleteIdentity`. The observable is name plus UID of the incarnation: the write already carries it
   (`CreateIdentityResponse.identity`, `DeleteIdentityRequest.uid`).
2. **Another process: create here, use there** (a launcher's `CreateIdentity`, then `CreateEnvironment` served
   by Environments with its own view). No client-side wait reaches that view. The existing read-through
   on a miss (`cache.go:107-123`, `GetIdentity`: `identities.go:28`, uncached) is the mechanism and
   stays. Deletes have no read-through: a held Identity resolves until its removal arrives, the accepted
   watch-propagation revocation bound.

### Why no revision now

Kubernetes `resourceVersion` is opaque in the API contract (equality only, no ordering), and a view
holding a later version of the same object would not match an earlier one, so `WaitFor(revision)`
cannot be built on it. A presence/absence predicate on name+UID needs nothing from the store, and today
the view carries nothing but name, UID and liveness, so presence is the only change a sync point must
await. No proto change.

### After the database move

A monotonic sequence becomes available. Then, additively: the write responses and watch frames carry
`revision`, `Observation` gains a revision field the helpers fill from the response, and the view
tracks the highest applied revision. Callers keep calling `WaitFor(Created(resp))`; the predicate stays
valid. A revision earns its cost only for a consumer that must await a non-presence change (description
or content updates the view does not carry today).

**Correction owed to [Identity ownership](identity_ownership.md#2-where-the-identity-record-lives) and
the `TODO` at `cache.go:104-106`:** "`CreateIdentity` returns once readers' views reflect it" cannot
hold across processes: the writer cannot know every reader's view. In the database world the read-through
(`GetIdentity` reading the database) still serves need 2, or downstream requests carry a
`min_revision`. Decision below; until it is made the read-through is not scheduled for deletion.

## Replacement window

Today, server `follow` emits `removed(old)` and `upsert(new)` for a name whose UID changed within one
diff pass. Change: emit only `upsert(new)`. Client `put` replaces by name (`cache.go:226-233`);
`remove` stays UID-guarded (`:235-240`) for plain deletions.

| Window                                                                                                                                               | After                                                                                                                                                                                          |
| ---------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Name absent between `removed(old)` and `upsert(new)` of one diff pass                                                                                | Closed. Readers see old UID, then new.                                                                                                                                                         |
| Delete and create land in different informer events, hence different passes (API server: two events, a finalizer can hold the old object `deleting`) | Open on Kubernetes: the name really was absent in the store. Closing it needs the record in a transaction.                                                                                     |
| Old UID still held after the new incarnation exists (reader lag)                                                                                     | Open: a new-UID caller is refused until the upsert arrives. Read-through on UID mismatch would close it but costs an RPC per mismatched request, an amplifier for revoked workloads. Rejected. |

What tests may assert across a replacement: after `ReplaceIdentityAndWait` (below) the new incarnation
resolves and the old UID is refused; during the replacement either denial code, or wait on `Gone(old)`
first. Whether both codes are the same class for each gate is not yet verified.

Compatibility: no proto field changes; `serveWatch`/`follow` serve all three kinds
(`WatchIdentities`, `WatchPolicyBindings`, `WatchPolicySets`). No Go caller consumes the other two
(readers use informers; Python test fakes only), so the change is applied in the shared `follow`. Old client plus new server:
`put` overwrites by name, works. New client plus old server: still receives `removed` then
`upsert`, works. No expand/contract needed. The `WatchIdentities` proto comment states the frame
contract.

## One fixture

Extend `policy_controller/testing/policyservice` (which already serves the real `policyrpc.Service`,
`policyservice.go:29-87`) into the only way tests get an Identity view. Replaces:

| Today                                                                                                                        | Count                                   |
| ---------------------------------------------------------------------------------------------------------------------------- | --------------------------------------- |
| `policyservice.Serve` / `ServeObjects` / `ServeClient` / `IdentityView`                                                      | 14 / 1 / 0 (dead) / 6 call lines        |
| `notification_service/testing/policyservice.Serve` (second fixture)                                                          | 1 package                               |
| `authtesting.IdentityUIDs` / `IdentityUIDsFromConfig` (`identity/auth/testing/svid.go:214-232`)                              | 30 lines in 12 packages / 11 lines in 7 |
| local `policyIdentities` wrappers (`environments/internal/service/{lifecycle,service}_test.go`, `management/access_test.go`) | 3 definitions, 34 lines                 |
| `controllableView` fake (`environments/internal/controller/identity_view_test.go`)                                           | 1                                       |

Shape (names indicative):

```go
f := policyservice.New(t, objects, namespace)        // or NewFromConfig(t, restConfig, namespace)
view := f.View(clientURI)                             // current on return; fixture tracks every view it hands out
created := f.CreateIdentityAndWait(t, "agent")        // via PolicyService; returns the Identity with its UID
f.DeleteIdentityAndWait(t, created)                   // via PolicyService
f.DeleteOutOfBandAndWait(t, created)                  // API-server delete, as Flux prune or kubectl would
f.ReplaceIdentityAndWait(t, created)                  // out-of-band delete, create, wait for the successor
```

- **Waits cover every view the fixture created**, standing in for "every service's view" in tests with
  several services. A service started from `f.Peer()` (cmd tests; `action_service/cmd/policy_service_test.go`,
  `environments/testing/servicetest`) builds its own cache the fixture cannot see: those pass the
  fixture's view in, or `f.Register(view)`.
- **Why `DeleteOutOfBandAndWait` exists.** `DeleteIdentity` refuses a Flux-managed Identity, one
  named by an unowned PolicyBinding, and one a WorkloadCredential acts as
  (`policy_service.proto:49-53`). The SVID tests delete exactly such Identities (e.g.
  `history_service/cmd/svid_test.go:306`), and out-of-band deletion is a real path.
- **Fake client UIDs.** The fake client assigns no UID and `put` drops an Identity without one
  (`cache.go:228`), so the fixture's client wrapper assigns a fresh UID on Identity create. Tests read
  the UID from the returned Identity instead of constants like `testAgent`'s `"agent-identity-uid"`.
- **Rule: tests never write Identity CRs themselves.** Seed before the view starts
  (`f.Seed(identities...)`); mutate afterwards only through the helpers. The fixture's client wrapper
  fails the test on a direct Identity `Create`/`Update`/`Delete` after start, with a message naming the
  helpers. Exempt: `policy_controller/internal/rpc` tests, which test the server and do not use views.
  Document in [testing/README.md](../testing/README.md) and the Go test-helper index.
- **One view type for consumers.** `*identitycache.Cache` replaces `controller.IdentityView`
  (`controller.go:36-39`) and `reader.CachedIdentities{View}`; `auth.IdentityUIDReader` stays as the
  one narrow interface for UID resolution (consumers in `identity/auth`, egress, llm_ingress, mcp_edge,
  dispatcher, sandboxreader). Its twin `resolver.IdentityUIDReader` exists because `auth` imports that
  package (`resolver.go:53-57`); it stays unless the cycle is broken.

## Inventory

| What                                                      | Where                                                                                                                                                                                                                                 |
| --------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `identitycache.Start` in production                       | mcp_edge, notification_service, history_service, egress, action_service, session_dispatcher, environments, llm_ingress (8)                                                                                                            |
| `Changed()` consumers of the cache                        | `controller.go:1065-1075`, `policy/reader/identities.go:55` (plus `WaitCurrent` inside the cache)                                                                                                                                     |
| `identitySources` structs holding one cache twice or more | `action_service/cmd/main.go:328` (`uids`, `policy`), `notification_service/cmd/identities.go:12` (`uids`, `rules`), `session_dispatcher/internal/app/server.go:85` (`callers`, `sandboxes`, `delegation`, `rules`, `current`, `stop`) |
| Identity source variants                                  | `reader.KubernetesIdentities` / `CachedIdentities` (`policy/reader/identities.go:21-27`): the first retires with the per-service contracts                                                                                            |

## Composition with other work

- **`sbx-identity-wakeups-stale`** (reconciler wakeups and stale gating): lands first on `Changed()` and
  `Lookup`. Slice 4 replaces its `identityChangeSource` loop body with the `WaitAfter` loop, keeping its
  tests, and its stale-vs-missing distinction becomes `ErrStale` from `Snapshot.Lookup`.
- **`sbx-identity-require-policy`** (delete the CR fallback, move reconciler fixtures to
  `policyservice.IdentityView`): lands first; slice 3 makes `IdentityView` a thin accessor of the new
  fixture and slice 4 converts its test sites. Its `Reconciler.Identities` field then takes `*identitycache.Cache`.
- **`identity-view-test-races`** (the two racy tests): lands first with `Eventually`; slice 3 replaces
  those waits with `DeleteIdentityAndWait`.
- **Per-service contracts and `identity-reader-cleanup`** retire `KubernetesIdentities`; slice 6 waits for
  the last one and then collapses `IdentitySource`.

## Slices

Each depends only on earlier slices being merged; 1 and 2 are independent, and slice 4's
packages are independent of each other.

1. **Versioned view** (additive). `Snapshot`, `WaitAfter`, `WaitFor`, `Created`, `Gone`, version rules;
   `Changed()` kept, `WaitCurrent` reimplemented. Tests: no lost change under a concurrent writer
   (race detector), grace expiry bumps the version, same-content reconnect does not, stale snapshot errors.
   Staging risk: every consumer runs the rewritten `apply`/`follow`; a bug is a revocation or availability
   bug in all eight services. Rollback: revert. The PR says no system test covers a PolicyService
   restart and names the manual check: restart the Policy Controller, services recover and refuse
   during the grace expiry as before.
2. **Server emits only `upsert` for a same-name UID change.** `rpc/watches.go` `follow` plus a server
   test (replace Identity, one frame, no `removed`) and the proto comment. Risk: none cross-version
   (above); one Policy Controller rollout. Rollback: revert.
3. **Shared fixture** (needs 1). The `policyservice` fixture and README rule, plus converting what already
   uses it: `IdentityView` callers in `environments/**`, the three `policyIdentities` wrappers, and
   the two racy tests. Deletes `ServeClient`. Test-only.
4. **Convert fixture users** (needs 3), one PR per service group: `identity/auth` + `identity/credentials`,
   history, action_service (+ sandbox), notification_service (deletes its second fixture), egress +
   llm_ingress, session_dispatcher, mcp_edge/sandboxreader. Each removes that package's direct
   Identity writes and then deletes `authtesting.IdentityUIDs*` once unused. Test-only.
5. **Consumers on `WaitAfter`** (needs 1; reconciler also needs the two Sandbox Controller PRs merged).
   (a) `identityChangeSource`, `controller.IdentityView`, `controllableView`; (b) `followView`.
   (b) feeds every service's send-policy index, so it is an auth-path change under
   [changes that can break staging](../AGENTS.md#changes-that-can-break-staging): staging is the
   first cluster; rollback is revert; after Flux applies, restart the Policy Controller and check each
   reader's health recovers and an Identity delete still revokes within seconds.
6. **Delete the old surface** (needs 5 and the per-service Kubernetes retirements). `Changed()`;
   `IdentitySource`/`CachedIdentities`; the duplicate `identitySources` fields (one `*identitycache.Cache`
   per service). Update Identity ownership § Readers behind PolicyService and delete this plan.

## Acceptance

- No `Changed()` on the cache; `rg 'Changed\(\)' agentplane/policy agentplane/environments` finds no view use.
- A test that writes through `f.CreateIdentityAndWait` / `DeleteIdentityAndWait` never needs `Eventually`
  on the view; `rg 'Objects\.(Create|Delete)\(.*[Ii]dentity'` in test files outside `policy_controller/internal/rpc` finds only seeding.
- Replacing an Identity in one diff pass produces one `upsert` frame; a view never reports the name absent for it.
- A view stale past the grace wakes `WaitAfter` waiters with a stale snapshot.

## Open decisions

1. **Read-through after the database move.** Lean: keep it (store-agnostic, no new wire field). Alternative:
   `min_revision` on downstream requests (Environments `CreateEnvironment`, etc.), a larger change.
2. **Direct-write guard** in the fixture's client wrapper (lean) versus the README rule alone.
3. **Version bumps only on visible change** (lean, as designed) versus every frame (simpler, spurious
   requeue-all on each reconnect).
4. **Apply upsert-only to `WatchPolicyBindings`/`WatchPolicySets` too** (lean yes: shared `follow`, no Go consumer).
5. **Replacement denial code**: confirm each gate (egress, Action Service, Dispatcher, MCP edge) gives the
   same class for "absent" and "UID mismatch", so tests may accept either.
6. **Resolver duplicate interface**: leave (cycle-dictated) or move `IdentityUIDReader` to a leaf package.
