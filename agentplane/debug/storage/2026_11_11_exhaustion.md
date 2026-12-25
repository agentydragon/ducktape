# Staging PostgreSQL exhaustion and retained evidence

## Incident, 2026-11-11

Both 16 GiB volumes full, primary at zero available bytes. Inactive logical slot retained only ~9 MiB WAL.

- 09:53 UTC — History event pushes failed and Thread folds stalled on `No space left on device` extending relations.
- 09:58 — PostgreSQL couldn't write `pg_logical/snapshots`. Electric exited, lost its ready endpoint and the former app proxy returned `thread sync is unavailable`.
- 10:02 — CNPG `Not enough disk space`, `Ready=False`. Primary restarted with `no free disk space for WALs`.

| Database          |     Total |
| ----------------- | --------: |
| `sandbox_service` | 6,899 MiB |
| `notifications`   | 4,225 MiB |
| `central_sampler` | 3,055 MiB |

Alert on filesystem headroom even while CNPG is ready. Restore headroom on both instances, preserve user data and evidence, then verify database health, History export and Thread catch-up. No recovery or deletion performed in this probe.

## Storage measurements

Primary before shutdown. [Relation totals](README.md#repeating-the-census) include payloads, indexes and TOAST.

| Relation                         |     Total | Notable components                               |
| -------------------------------- | --------: | ------------------------------------------------ |
| `sandbox_service.session_event`  | 4,937 MiB | 1,836 MiB heap, 780 MiB indexes, 2,321 MiB TOAST |
| `notifications.github_delivery`  | 3,646 MiB | 3,335 MiB TOAST, 140 MiB indexes                 |
| `central_sampler.sampler_event`  | 1,859 MiB | 1,366 MiB TOAST, 200 MiB indexes                 |
| `central_sampler.sampler_intent` | 1,175 MiB | 1,165 MiB TOAST                                  |

- `session_event` payloads — native (kind 20) 1,531 MiB, boundaries (31) 1,463 MiB. Largest Session 745 MiB in Sampler, 743 MiB exported to History across all event types. Native growth unresolved. [Settlement](../../docs/adr_delta_settlement.md) covers only eligible deltas.
- GitHub deliveries — November 4–11, ~0.3–0.5 GiB compressed payload/full day. See [subsequent retention changes](2026_11_25_census.md#webhooks).

## Repeated model request snapshots

Before the [native-content cutover](../../history_service/debug/2026_11_12_retained_request_amplification.md), 1,392 sampling intents held 1,072 MiB of requests. The largest conversation accounted for 581 MiB in 471 requests. Replica sample after primary shutdown, grouped by message count.

| Messages in request | Requests | Mean stored request |
| ------------------: | -------: | ------------------: |
|                2–49 |       19 |              70 KiB |
|             450–498 |       19 |           1,128 KiB |
|             950–998 |       22 |           2,337 KiB |
|         1,000–1,049 |       24 |           2,462 KiB |

Roughly linear growth per snapshot implies quadratic cumulative bytes while context grows uniformly. Compaction, message sizes and calls per turn alter that estimate. The legacy intent held parsed `body` and exact `wire_request`, plus journal evidence exported to History. TOAST compresses the whole datum. Summing extracted fields cannot predict physical savings.

[Recipe cutover and recovery dependencies](2026_12_18_sampler.md#readers-and-lifetimes) · [Current continuation design](../../sampler/docs/continuation_storage.md). An export ACK alone cannot establish that a Sampler copy is disposable.
