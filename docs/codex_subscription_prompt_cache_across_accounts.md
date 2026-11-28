# Does Codex prompt cache cross ChatGPT accounts?

Yes. A prompt cache written by one ChatGPT subscription account was read by a second account, in
both directions, inside one run, with a same-account control that hit in each direction. The reused
span was the whole shared prefix (`cached_tokens: 8704` of `input_tokens: 8797` and `8858`), and the
hit reported by the reading account equalled the hit reported by the writing account for the same
prefix, so the same entry was served rather than two coincidentally similar prefixes.

Two limits on that claim. Every request in a chain carried the same caller-supplied
`prompt_cache_key`, so what is proven is that the entry was not fenced to the account that wrote it
while that key was held constant. And a fresh key usually lost the hit but not always, which is
reported under "Does the key matter" instead of tidied away.

## How the accounts were addressed

CLIProxyAPI holds both Codex (ChatGPT subscription) OAuth sessions, so probing with a pinned account
is a management-API call rather than a credential copy. The in-cluster `/v0/management/api-call`
endpoint takes an `auth_index` plus a literal `$TOKEN$` placeholder in `header` and `data`,
substitutes that auth file's access token server-side, and returns the upstream status, headers and
body. The token never leaves the pod, and each request's speaking account is explicit, which is what
an account-boundary test needs.

Reaching that endpoint needed `pods_exec` in the `cli-proxy-api` namespace through the
`kubernetes_admin/pods_exec` Action: the `public-coder` ServiceAccount has `pods` and `pods/log` but
not `pods/exec`, the CLIProxyAPI image is distroless (no shell for `pods_exec` anyway), and Sandbox
egress refuses `api.openai.com` and `chatgpt.com`. `services/proxy` is readable but not writable, so
the management `POST` cannot go through `kubectl get --raw`. The driver therefore ran in the
`aiquota-api` container, which already carries the management key and can resolve `cli-proxy-api`.

Two details of the API matter here: `wham/usage` reports `user_id` but leaves `account_id` empty for
these auths, so distinctness rests on `user_id` and e-mail. And upstream calls must use the real
Codex header names: a header arriving as `session_id` is canonicalized to `Session_id`, not the
`Session-Id` the backend reads.

## Backend constraints found the hard way

| Constraint                           | Observed error or behaviour      |
| ------------------------------------ | -------------------------------- |
| `stream: true` required              | 400 `Stream must be set to true` |
| `store: false` required              | 400 `Store must be set to false` |
| `max_output_tokens >= 16`            | 400 for a value of 6             |
| `Session-Id` header carries cache id | see the instrument section       |

Because `store` must be false, the usual "cache with store on, read with store off" variation cannot
be tested against this backend at all.

## The two accounts

CLIProxyAPI had two enabled Codex auth files at probe time, pinned by `auth_index` rather than by
model name, since both serve the same slugs. They are distinct ChatGPT accounts, not two sessions on
one account:

| `auth_index` fp | `email` fp | `user_id` fp | Plan     |
| --------------- | ---------- | ------------ | -------- |
| `21e36385`      | `7425dd34` | `04cf3156`   | `promax` |
| `5f4500ec`      | `127fa039` | `f64788a0`   | `pro`    |

Identifiers are truncated SHA-256 fingerprints rather than raw values, including in the result
tables below. The usage endpoint per auth supplied the `user_id`, `plan_type` and rate windows, and
is also the source of the `safety_identifier` fingerprints used for attribution.

## Making the cache observable

Reads of `usage.input_tokens_details.cached_tokens` were zero for every repeat request, including a
byte-identical repeat on the same account, until the cause was read out of CLIProxyAPI's own Codex
executor (`internal/runtime/executor/codex_executor_request.go`): for Responses-format traffic it
sets `Session-Id` to the resolved cache id, which for a client-supplied `prompt_cache_key` is that
key, and additionally sends `Originator` and `Chatgpt-Account-Id`. Sending `prompt_cache_key` in the
body without `Session-Id` is not enough to get a cached read.

Two related behaviours matter when reasoning about a two-account gateway:

- - `prompt_cache_key` is also a session-identity signal in the auth selector
    (`sdk/cliproxy/auth/selector.go`, priority 8 of `CanonicalSessionID`), so a stable key keeps
    landing on the same auth. Stable keys split across accounts, which is why an account-boundary test
    cannot be run through model traffic alone: changing the key to move accounts also changes the cache
    locality hint.
- - The backend echoes `safety_identifier`, which for these auths equals the serving account's
    `user_id`. That gives backend-side attribution: fingerprinting it per request confirms which
    ChatGPT account the backend charged each call to, independent of the `auth_index` asked for.

## Instrument control

Repeats through LiteLLM's `chatgpt-sub/oai-responses/gpt-6-luna` route (one deployment whose
`api_base` is CLIProxyAPI) show the meter is honest once the key is stable. Six requests, identical
prefix, one `prompt_cache_key`:

| Request | Input tokens | Cached tokens | Wall ms |
| ------- | ------------ | ------------- | ------- |
| 1       | 7689         | 0             | 1744    |
| 2       | 7689         | 7552          | 1035    |
| 3       | 7689         | 7552          | 1821    |
| 4       | 7689         | 7552          | 1347    |
| 5       | 7689         | 7552          | 1496    |
| 6       | 7689         | 7552          | 1397    |

The same shape held on a longer prefix (9251 input tokens, 9088 cached on every repeat after the
first), and the response echoed `prompt_cache_retention: "24h"`. All six requests above carry the
same `safety_identifier` fingerprint (`04cf3156`), so one account served that whole chain and the
table is a same-account control rather than evidence about sharing.

The key also moves which account serves the request, which is what made this awkward to measure
through model traffic alone: re-sending the same prefix under a second key reported 0 cached tokens
and carried the other account `safety_identifier` (`f64788a0`), while re-sending the first key
reported 7552 cached tokens and returned to `04cf3156`. A key change therefore shifts the account
and the cache locality hint at the same time, so it cannot separate cache following the key from
cache following the account. The direct arms below hold the account fixed independently of the key,
which is what makes the two separable.

## Cross-account arms

One run, `gpt-6-luna`, one `prompt_cache_key` per chain, `stream: true`, `store: false`, `Session-
Id` equal to the key, freshly generated ~8.8k-token passages. The serving account column is the
`safety_identifier` fingerprint the backend echoed for that request, so attribution comes from the
backend rather than from the `auth_index` that was requested. Elapsed seconds are measured from run
start.

Chain `B1a00b`: written under `f64788a0` (`auth` `5f4500ec`), read back under itself and then under
`04cf3156` (`auth` `21e36385`). `input_tokens` was 8797 on every row.

| Elapsed s | Serving account | Cached tokens | Wall s | Reading                         |
| --------- | --------------- | ------------- | ------ | ------------------------------- |
| 6.7       | `f64788a0`      | 0             | 4.8    | cold write                      |
| 15.5      | `f64788a0`      | 8704          | 4.9    | same-account control, hit       |
| 24.7      | `04cf3156`      | 0             | 1.2    | other account, 18 s after write |
| 50.7      | `04cf3156`      | 8704          | 0.9    | other account, 44 s, hit        |
| 54.9      | `04cf3156`      | 0             | 1.2    | other account, fresh key        |
| 60.7      | `f64788a0`      | 8704          | 4.9    | same-account control again, hit |

Chain `A31b0a`: same shape with the accounts swapped. `input_tokens` was 8858 on every row.

| Elapsed s | Serving account | Cached tokens | Wall s | Reading                         |
| --------- | --------------- | ------------- | ------ | ------------------------------- |
| 62.9      | `04cf3156`      | 0             | 1.2    | cold write                      |
| 68.1      | `04cf3156`      | 8704          | 1.2    | same-account control, hit       |
| 92.6      | `f64788a0`      | 0             | 6.5    | other account, 30 s after write |
| 118.6     | `f64788a0`      | 8704          | 6.0    | other account, 56 s, hit        |
| 127.1     | `f64788a0`      | 8704          | 5.5    | other account, fresh key, hit   |
| 130.8     | `04cf3156`      | 0             | 1.8    | writing account, fresh key      |
| 139.8     | `f64788a0`      | 0             | 7.0    | different passage, chain key    |

Reading the rows in order:

- - Each direction needed one retry. The first cross-account attempt, 18 s and 30 s after the write,
    reported 0 cached tokens; the second, at 44 s and 56 s, hit. Each same-account control hit within
    4 to 5 s, so the delay belongs to the first reader to touch a prefix rather than to cache write
    latency.
- - The last row is the negative control: reading account, the chain key, a different passage, 0
    cached
    tokens. What crosses the account boundary is prompt content under that key, not identity.
- - Latency tracked the account rather than the hit: `f64788a0` took 4.8 to 7.0 s per request and
    `04cf3156` took 0.9 to 1.8 s, hit or miss. Wall time is therefore not a cache signal on a mixed
    account pool, which matters for anyone reading hit rates off gateway timings.
- - Every hit in this file reports a cached count that is a multiple of 128 (7552, 8576, 8704,
    9088), so
    recall works in 128-token blocks and the uncached tail is the ragged end of the shared prefix.

An earlier run produced the same shape going the other way first: chain `Xf498eb` cold wrote 8779
tokens under `04cf3156`, that account hit at 8576 four seconds later, and `f64788a0` missed at 13 s
and hit at 8576 at 31 s. The same run also contained a chain where nothing hit anywhere, including a
control made by the writing account itself about 25 s after its write, which is why a boundary row
here is always read together with its control row rather than on its own.

## Does the key matter

Two cross-account reads carried a key that the writing request had never used, with `Session-Id`
changed along with it because this client derives the session id from the key. One missed (chain
`B1a00b`) and one hit at 8704 (chain `A31b0a`, 8 s after that same account hit on the shared key).
The single probe that changed the key on the writing side missed. Two reader-side samples cannot
characterise the key, but the hit is enough to say that a cross-account read can land without a
shared key, so the key is not an isolation boundary between accounts.

What the key probably does is choose the shard that serves the request: a fresh key usually lost an
entry that the shared key had just read, yet not always. The consequence a gateway should act on is
the same in either reading, namely that neither `prompt_cache_key` nor account identity fences
another account out of a cached prefix.

## What this does not settle

- - How long an entry stays reachable. The response echoed `prompt_cache_retention: "24h"`, and the
    longest
    write-to-hit gap observed here is about 56 s.
- - Whether the first cross-account miss is propagation or a cold shard for that reader. Reading at
    5 s
    steps inside one chain, with a permanent same-account control row beside it, separates "not
    written yet" from "this reader reaches a different shard".
- - Whether `prompt_cache_key` is load bearing for cross-account reuse. The fresh-key rows above are
    1 hit
    in 3; the decisive test is one fixed prefix where only the key differs between writer and reader,
    repeated enough times to tell 1-in-3 from always-miss.
- - Whether the read delay differs by plan. One account is `promax` and one is `pro`, and the same
    account
    was slower on wall time in both directions, so plan and latency are entangled in this data.
- - Whether this holds for models other than `gpt-6-luna`, or with different tool definitions, since
    both
    are part of the cached prefix.

## Method notes

- - Each chain used a fresh passage, generated from the run start time plus a per-chain salt, so no
    run
    could read a cache written by an earlier run. Within a chain the passage is byte-identical across
    the warm, control and cross-account requests; only the trailing question line differs, so the
    cacheable prefix stays identical while the requests stay distinct.
- - Because the backend remembers cache content across attempts, a run that fails partway must not
    be
    replayed with the same prefix: prefixes are derived per run, so every attempt is independent.
- - Runs that reported zero cached tokens everywhere are not evidence about accounts. Two had
    prefixes
    that differed between repeats, one used `session_id` (underscore) where the backend wants
    `Session-Id` (hyphen), and one sent `store: true`, which this backend rejects.
