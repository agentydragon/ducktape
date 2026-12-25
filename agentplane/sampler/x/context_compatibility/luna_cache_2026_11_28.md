# GPT-6 Luna prompt cache across two ChatGPT accounts

[November 28, 2026 report](https://github.com/agentydragon/ducktape/pull/20752) · [Other replay probes](README.md) · [Paid API comparison](luna_transfer_2026_12_08.md)

Across five runs, **all ten synthetic prefixes with a positive writer control eventually
showed the same cached count on the other account**. Eight started on `promax`, two on `pro`.
The counts alone cannot distinguish reuse of the writer's entry from a reader warming
its own cache on a previous attempt. No raw driver logs retained in the repo.

## Account attribution

CLIProxyAPI pinned `auth_index` independently of the cache key through its management
`api-call` endpoint. Server-side substitution kept credentials in the gateway. The driver
ran from the former `aiquota-api` container via an authorized Action. The dashboard now owns
this integration. The Sandbox lacked direct egress and exec access.

Each metered response echoed `safety_identifier` matching the serving `user_id` from
`wham/usage`. User IDs and emails differed. `account_id` was empty. Truncated SHA-256 fingerprints:

| `auth_index` fp | `email` fp | `user_id` fp | Plan     |
| --------------- | ---------- | ------------ | -------- |
| `21e36385`      | `7425dd34` | `04cf3156`   | `promax` |
| `5f4500ec`      | `127fa039` | `f64788a0`   | `pro`    |

## Instrument control

- `gpt-6-luna`, `stream: true`, `store: false`, `max_output_tokens: 16`, low effort, encrypted
  reasoning requested, one unused tool. Nonstreaming, storage and a six-token cap each got
  HTTP 400. A stored-response control was unavailable.
- Use `usage.input_tokens_details.cached_tokens` on completion. Missing usage is unknown.
  Fresh time and salt per chain, including restarts. Keep the passage byte-identical.
  Vary only the trailing question unless testing the key or content.
- CLIProxyAPI's `internal/runtime/executor/codex_executor_request.go` supplied `Session-Id`
  matching `prompt_cache_key`, `Originator` and `Chatgpt-Account-Id`. With only the body key
  or a `session_id` header, repeats missed even on one account. Exclude runs with changed
  passages or no positive same-account control.

LiteLLM `chatgpt-sub/oai-responses/gpt-6-luna`, one key, all six served by `04cf3156`:

| Request | Input tokens | Cached tokens | Wall ms |
| ------- | ------------ | ------------- | ------- |
| 1       | 7689         | 0             | 1744    |
| 2       | 7689         | 7552          | 1035    |
| 3       | 7689         | 7552          | 1821    |
| 4       | 7689         | 7552          | 1347    |
| 5       | 7689         | 7552          | 1496    |
| 6       | 7689         | 7552          | 1397    |

A longer prefix gave 9,088/9,251 on every repeat. Switching keys changed both locality
and serving account (`f64788a0`, zero cached). Returning to the original key restored
`04cf3156` and 7,552 cached. CLIProxyAPI uses the key in `CanonicalSessionID`
(`sdk/cliproxy/auth/selector.go`, priority 8). The pinned runs below separate these variables.

## Cross-account arms

### Two chains in one run

`B1a00b` · 8,797 input tokens per request. Elapsed times share a clock with `A31b0a`.

| Elapsed s | Serving account | Cached tokens | Wall s | Reading                         |
| --------- | --------------- | ------------- | ------ | ------------------------------- |
| 6.7       | `f64788a0`      | 0             | 4.8    | cold write                      |
| 15.5      | `f64788a0`      | 8704          | 4.9    | same-account control, hit       |
| 24.7      | `04cf3156`      | 0             | 1.2    | other account, 18 s after write |
| 50.7      | `04cf3156`      | 8704          | 0.9    | other account, 44 s, hit        |
| 54.9      | `04cf3156`      | 0             | 1.2    | other account, fresh key        |
| 60.7      | `f64788a0`      | 8704          | 4.9    | same-account control again, hit |

`A31b0a` · Reverse direction, 8,858 input tokens per request.

| Elapsed s | Serving account | Cached tokens | Wall s | Reading                         |
| --------- | --------------- | ------------- | ------ | ------------------------------- |
| 62.9      | `04cf3156`      | 0             | 1.2    | cold write                      |
| 68.1      | `04cf3156`      | 8704          | 1.2    | same-account control, hit       |
| 92.6      | `f64788a0`      | 0             | 6.5    | other account, 30 s after write |
| 118.6     | `f64788a0`      | 8704          | 6.0    | other account, 56 s, hit        |
| 127.1     | `f64788a0`      | 8704          | 5.5    | other account, fresh key, hit   |
| 130.8     | `04cf3156`      | 0             | 1.8    | writing account, fresh key      |
| 139.8     | `f64788a0`      | 0             | 7.0    | different passage, chain key    |

Earlier chain `Xf498eb`, 8,779 input tokens. Writer `04cf3156` hit 8,576 at 4 s.
Reader `f64788a0` missed at 13 s and hit 8,576 at 31 s. Excluded another chain with
no hits, including the writer control at ~25 s.

### Replication with key ablations

Each hit counted 5,888 tokens. Input tokens by row — 6,045, 6,047 and 6,028.
Seconds since each write. Fresh keys had never been used by the writer.

| Chain     | Writer     | Control       | Other account, first read | Other account, second read | Other account, fresh key | Writer, fresh key | Late read    |
| --------- | ---------- | ------------- | ------------------------- | -------------------------- | ------------------------ | ----------------- | ------------ |
| `C0cc14a` | `04cf3156` | hit at 6.6 s  | 15.6 s, miss              | 35.1 s, hit                | 41.7 s, miss             | miss              | 112.6 s, hit |
| `C186bd0` | `f64788a0` | hit at 11.3 s | 18.9 s, miss              | 35.2 s, hit                | 39.4 s, miss             | miss              | 111.3 s, hit |
| `C2f4017` | `04cf3156` | hit at 6.4 s  | 18.3 s, no usage returned | 37.3 s, hit                | 43.9 s, hit              | miss              | not reached  |

The first `C2f4017` read returned HTTP 200 without usage. A different passage under that
key gave 0/6,126 on the reader.

### A ladder of delayed reads

Writer `04cf3156` made four cold writes within 4 s. Input tokens in order — 6,062,
6,029, 6,077 and 6,055. Reader `f64788a0` and writer controls share a clock.

| Prefix   | s after write | Reading                       | Cached            | Control |
| -------- | ------------- | ----------------------------- | ----------------- | ------- |
| `L1d90e` | 55.9          | other account                 | no usage returned | 5888    |
| `L254d0` | 145.7         | other account                 | 0                 | 5888    |
| `L327f4` | 246.0         | other account                 | 0                 | 5888    |
| `L4ab6f` | 335.0         | other account                 | 0                 | 5888    |
| `L1d90e` | 395.4         | other account, second attempt | 5888              | 5888    |
| `L1d90e` | 400.9         | other account, reversed text  | 0                 | not run |

Writer controls hit 5/5 from 56.9 to 396.8 s. The first `L1d90e` read returned HTTP 200
without usage. Reversing its passage changed the input from 6,062 to 10,050 tokens and
gave zero cached. Reader latency 5.0–6.0 s, control 1.1–1.5 s.

### Repeated reads at 13–16 minutes

Rebuilt all four passages from the first run's salt and verified their fingerprints before
sending. Seconds since original write:

| Prefix   | Other account, 767 to 783 s | Writing account, 788 to 790 s | Other account, 919 to 937 s | Writing account, 942 s |
| -------- | --------------------------- | ----------------------------- | --------------------------- | ---------------------- |
| `L1d90e` | 5888                        | 5888                          | 5888                        | 5888                   |
| `L254d0` | 5888                        | 5888                          | 5888                        | 0                      |
| `L327f4` | 5888                        | 5888                          | 0                           | 5888                   |
| `L4ab6f` | 5888                        | 5888                          | 5888                        | 0                      |

Reader latency 5.4–8.7 s, control 1.1–2.5 s. Another `L4ab6f` read at 948 s returned
HTTP 200 without usage. Its reversed passage at 951 s gave 0/10,069.

## Limits

- **Timing.** Of six short chains the first reader attempt missed five times (13–30 s)
  and lacked usage once. All six next attempts hit (31–56 s). The delayed run's three
  misses at 146–335 s all hit on retry at 767–783 s. Even at 919–937 s the reader hit 3/4,
  the writer 2/4 around 942 s. Repeated reads confound lifetime. The echoed
  `prompt_cache_retention: "24h"` was never tested over 24 h.
- **Key.** Fresh keys also changed `Session-Id`. Reader hits 2/5, writer hits 0/4. Both
  reader hits followed a hit on the original key by 6.6–8.5 s. Too few observations to
  estimate the effect. Do not rely on a key change to force a miss.
- **Attribution.** Cached counts were multiples of 128. Latency tracked the account
  (`pro` 3.0–8.7 s, `promax` 0.9–2.5 s) even on misses. One account per plan leaves
  account and plan effects confounded.
- **Open.** To separate first-read behavior from retries, compare untouched prefixes
  with repeated reads at matched delays and writer controls. Vary only the key in a
  separate comparison. Other models, instruction changes and tool changes remain untested.
