# Code Mode host loss in staging

**Status:** open. This is an assessment with ranked options. No fix has been made in this change.

**Symptom.** From 2026-12-14 17:00Z to 2026-12-17 18:30Z, staging logged 260
`central sampler settled lost JavaScript host work` events across 24 Sessions. They abandoned 147
cells and 861 process handles. Each event comes from the host-loss settlement in
[SPEC § Code Mode host generation](../../SPEC.md). A new owner whose host generation differs
settles the old owner's live cells, handles and intents as lost.

**The host never crashed.** In those 3 days there were 0 `code-mode host failed` lines and 163
`code-mode host started` lines: one per sampler container start. Every loss came from a
**change of lease owner**. The host is a stdio child of one replica
([`codemode/process.go`](../../internal/codemode/process.go)). No other replica can reach it.

## Why owners change

Each loss was classified by where its `previous_instance` lived. A host instance maps to the pod
that logged it.

| Mechanism                                                     | Losses | Share |
| ------------------------------------------------------------- | -----: | ----: |
| Rollout: previous host in an older ReplicaSet                 |   ~172 |   66% |
| Rollout: drain moved the Session to the other _old_ replica   |     28 |   11% |
| Lease lost by a running replica (driver failure, freeze, OOM) |     31 |   12% |
| Same pod, container restarted                                 |     11 |    4% |
| Unclassified                                                  |     18 |    7% |

### 1. Rollouts: 88 ReplicaSets in 3 days

The Deployment is at revision 609. The last 10 template changes were:

- 7 image bumps. Flux deploys every devel commit that changes the image digest.
- 2 changes to the `central-sampler-settings` ConfigMap. Reloader restarts the pods.
- 1 renewal of the `central-sampler-workload-tls` Secret. The Certificate has `duration: 24h` and
  `renewBefore: 8h`, so it renews every 16 h. Reloader restarts the pods each time.

The strategy is `maxSurge: 0, maxUnavailable: 1`
([`central_sampler_workload.py`](../../../../cluster/cdk8s/agentplane/central_sampler_workload.py)).
A rollout therefore drains old pod A1 first, and its Sessions move to old pod A2. A2 then drains
to the new pod. **A Session can lose its host twice per rollout.** That is the 28 "same-ReplicaSet"
moves, whose losing owner logged `lease released reason=drain|shutdown_deadline`.

Many drains end at the 40 s `shutdown_drain_seconds` deadline with
`drain keeps serving Session with live work` and then `drain deadline expired`. Cells still running
then are abandoned.

### 2. Driver failure on a live replica hands the Session to the sibling

A driver error releases the lease with `reason=failed`. The other replica then claims the Session
with a fresh host. The owner was alive, and its host still held the cells.

Example: 2026-12-17 16:53–17:30. `sampler.prepared_workspace` hit the 30 s
`database_operation_timeout` repeatedly. Each time the result was `execution stopped`, then
`lease released failed`, then a claim by the sibling. Sessions ping-ponged between `p2xxq` and
`bsqts`.

**Root cause: work that loads the whole transcript while holding the conversation row lock.**

- Every sampler transaction starts with `fenceOwner`, which takes
  `SELECT … FROM sampler_conversation WHERE id=$1 FOR UPDATE`.
- `renew_lease` takes the same lock
  ([`postgres/lease`](../../../postgres/lease/lease.go) `Renew` → `Fence`).
- Many transactions then load the full provider context under that lock (`loadConversationItems`).

Postgres runs with `log_lock_waits=on` and `log_min_duration_statement=1s`. Its log shows the
pattern. Transaction 589499234 (`application_name=sampler.prepared_workspace`) ran the recursive
context walk twice (1.9 s and 1.2 s). It held the row for 30 s, and `sampler.renew_lease` waited
29 s behind it. The deployed `PreparedWorkspace` at `4fc88f6` called `lockOwner`, which loads the
transcript.

`daea05c20f` ("Avoid loading Sampler transcripts for Session state updates", merged 2026-12-17
17:26Z, live since the 17:50Z rollout) removes that load from state-only updates. That one change
cannot account for the whole improvement. Comparing logs before and after it:

| Window (UTC)          | `lease released failed` | `execution stopped` | slow `renew_lease` |
| --------------------- | ----------------------: | ------------------: | -----------------: |
| 12:00–17:50 (350 min) |                      48 |                  44 |                408 |
| 17:52–18:31 (39 min)  |                       0 |                   0 |                 55 |
| 18:17–18:31 (quiet)   |                       0 |                   0 |     2 (max 16.1 s) |

The remaining holder is `sampler.next_command`. On `SubmitInput` it loads the transcript under the
lock, so it is slow by design. After the fix it took up to 22.9 s, and blocked `renew_lease` for
up to 16 s. Its phase timing, from the `slow PostgreSQL transaction` log attributes:

```text
next_command 20936ms: conversation_lock 22, context_refs 2179, context_content_fetch 15176, context_restore 3354
next_command 15829ms: conversation_lock 2,  context_refs 1845, context_content_fetch 10465, context_restore 3469
```

`sampler_context_transaction_phase_seconds_sum` over the 40 minutes after deploy:

```text
context_content_fetch 485 s · conversation_lock (waiting) 418 s · context_restore 76 s · context_refs 52 s
```

The linked-list walk (`LoadContext`, `WITH RECURSIVE prefix` over `sampler_context.parent_id`)
is about 8% of context-load time. Fetching and verifying content blobs is about 80%. The turn
checkpoint cache avoids most reloads within a turn (24 h: 75.9k `settlement` reuses). Still, there
were 2,945 `empty` reloads, and each one loads the whole transcript cold.

### 3. Sampler pods freeze on an I/O-saturated node

- `ovh-ns102453` keeps `sda`, `sdb` and several DRBD devices 95–100% busy, with 2.5 iowait cores
  at the median.
- Its load reaches 60–200 several times a day, while container CPU stays under 1 core.
- It hosts DRBD replicas and `seaweedfs-volume-hdd-piraeus-102453`.
- 23 of the 31 non-drain lease losses were on this node, which hosted about 40% of sampler
  pods.

At 2026-12-17 15:33:59Z, pod `p2xxq` on this node began about 20 transactions in the same second.
All of them ended together 22 s later. Its OTLP export timed out and its runtime metrics
flatlined: the whole process stalled while holding row locks. Its leases expired, and `bsqts`
claimed 12 Sessions. The 2026-12-16 02:15Z `fmtkn` incident looks the same.

Two other cases:

- **OOM.** `pd6h9` was OOMKilled after it claimed a burst of Sessions: 1.2 → 3.6 GiB in about a
  minute. Pods peak at 3.1–3.7 GiB against `GOMEMLIMIT=3276MiB` and a 4 Gi limit.
- **Network.** 2026-12-17 03:07Z: `dial tcp …:5432: no route to host`, a one-off.

## Options, ranked

1. **Keep transcript loads outside the lease fence** (largest payoff; sampler change).
   `sampler_context` and `sampler_content` rows are immutable and content-addressed. The owner is
   the only writer of a conversation's head.
   - Keep the materialized context in an owner-lifetime cache keyed by context ID. A transaction
     then takes the fence, checks that `transcript_context_id` and `active_context_id` still match
     the cache, and fetches only the suffix.
   - When it does need a cold load, read in a separate transaction before locking, then lock and
     verify the head.
   - This removes the dominant `context_content_fetch` from row-locked transactions, and reloads
     cold contexts once per claim instead of once per turn.
2. **Make lease renewal independent of the conversation row.**
   - Move `owner`, `generation` and `lease_until` to their own table, written only by claim,
     renew and release. The fence then reads it `FOR SHARE`, and renewal no longer queues behind
     work. (An `UPDATE` of `lease_until` on `sampler_conversation` would still wait for the row
     lock held by `FOR UPDATE`.)
   - Renew all of a replica's leases in one transaction.
   - Retry transient renewal errors until shortly before `lease_until`. `Driver.heartbeat` returns
     on the first error today.
3. **Don't hand off on a transient driver failure.** A database timeout should back off and retry
   while the lease is held. The `releaseFailed` path should be kept for errors that retrying cannot
   fix, because each handoff destroys a healthy host.
4. **Cut rollout churn and double hops** (cdk8s and settings).
   - Reload workload TLS in-process and exclude `central-sampler-workload-tls` from Reloader. This
     removes about 1.5 rollouts a day.
   - `maxSurge: 0` exists for placement capacity, per the comment in the workload. If capacity
     allows `maxSurge: 1, maxUnavailable: 0`, each Session moves once per rollout instead of twice.
     Otherwise, an old-generation replica could decline new claims while a newer replica exists.
5. **Run Code Mode hosts as their own Deployment** (structural; needs a design doc).
   - Replicas would connect over the network, and a new lease owner would reattach to the same
     host session under the lease fence.
   - Hosts would roll only when the host binary changes.
   - Open questions: fencing a stale owner's host writes, host placement and capacity, and the
     reconnection protocol that
     [`plans/sampling_outside_sandboxes.md`](../../../plans/sampling_outside_sandboxes.md) lists as
     undefined.
   - This is the only option that also covers drains that hit their deadline.
6. **A context entity that is cheap to select** (sampler schema).
   - Replace the `parent_id` linked list with immutable segments: a context is an ordered list of
     segment IDs, and each segment is an ordered array of content IDs. This keeps prefix sharing
     and turns `context_refs` into one or two indexed reads.
   - Worth doing, but it addresses about 8% of load time. Do it after option 1, or as part of it.
7. **Operations.**
   - Find out why `ovh-ns102453`'s disks are saturated, and keep the sampler off storage-heavy
     nodes.
   - Give the sampler memory headroom for takeover bursts, or bound the memory a claim can use.

Recommended order: 1 and 3 first (sampler only, independent). Then 2, which needs a schema
change. Ship 4's TLS reload alongside them. Option 5 needs its own design doc. Option 6 can follow
or fold into 1.

## Reproduce

Read-only. Loki is at `svc/loki-read` in the `loki` namespace, Mimir at
`svc/mimir-query-frontend:8080` in `monitoring`.

```text
{namespace="agentplane-staging", pod=~"central-sampler.+"} |= "settled lost JavaScript host work"   # losses; previous_instance/instance
{namespace="agentplane-staging", pod=~"central-sampler.+"} |~ "lease released|execution stopped|lease renewal failed"
{namespace="agentplane-staging", pod=~"central-sampler.+"} |= "slow PostgreSQL transaction"        # phase attributes per operation
{namespace="agentplane-staging", pod=~"postgres-[0-9]+"} |= "central_sampler" |= "still waiting"   # lock waits; record.application_name = operation
```

```text
sum by (phase) (increase(sampler_context_transaction_phase_seconds_sum[1h]))
sum by (source, outcome) (increase(sampler_turn_checkpoint_lookups_total[24h]))
max_over_time(kube_pod_container_status_last_terminated_reason{namespace="agentplane-staging",pod=~"central-sampler.*"}[3d])
rate(node_disk_io_time_seconds_total{instance="<ovh-ns102453 node-exporter>"}[2m])
```
