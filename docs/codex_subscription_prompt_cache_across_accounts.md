# Does Codex prompt cache cross ChatGPT accounts?

Yes, six times. A prompt cache written under one ChatGPT subscription account was read back by a
second account in six chains across three runs on `gpt-6-luna`, four of them written by the `promax`
account and two by the `pro` account. Each chain also contained a same-account control that hit, and
the reading account reported exactly the cached count the writing account had reported for that
prefix: 8576 of 8779 input tokens, 8704 of 8797 and 8858, and 5888 of about 6.0k. So the whole
shared prefix came back, not an incidental fragment.

Three things are not claimed. That reuse is instant: the other account missed on its first attempt
in every chain and hit on its second, 30 to 56 s after the write. That it lasts: the longest reuse
observed is 112 s. And that a fresh `prompt_cache_key` blocks it: four writer-side reads under a
fresh key missed, but two reader-side reads under a fresh key hit. Each of those is carried below
with its numbers.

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

- `prompt_cache_key` is also a session-identity signal in the auth selector
  (`sdk/cliproxy/auth/selector.go`, priority 8 of `CanonicalSessionID`), so a stable key keeps
  landing on the same auth. Stable keys split across accounts, which is why an account-boundary test
  cannot be run through model traffic alone: changing the key to move accounts also changes the
  cache locality hint.
- The backend echoes `safety_identifier`, which for these auths equals the serving account's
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

All runs used `gpt-6-luna`, `stream: true`, `store: false`, one `prompt_cache_key` per chain with
`Session-Id` equal to that key, and a freshly generated passage per chain so that no chain could
read a cache an earlier run had left. The account columns are the `safety_identifier` the backend
echoed for that request, which equals the serving account `user_id` for both auths, so attribution
is the backend answer and not the `auth_index` that was asked for.

### Two chains in one run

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

Chain `A31b0a`: the same shape with the accounts swapped, and two extra rows. `input_tokens` was
8858 on every row.

| Elapsed s | Serving account | Cached tokens | Wall s | Reading                         |
| --------- | --------------- | ------------- | ------ | ------------------------------- |
| 62.9      | `04cf3156`      | 0             | 1.2    | cold write                      |
| 68.1      | `04cf3156`      | 8704          | 1.2    | same-account control, hit       |
| 92.6      | `f64788a0`      | 0             | 6.5    | other account, 30 s after write |
| 118.6     | `f64788a0`      | 8704          | 6.0    | other account, 56 s, hit        |
| 127.1     | `f64788a0`      | 8704          | 5.5    | other account, fresh key, hit   |
| 130.8     | `04cf3156`      | 0             | 1.8    | writing account, fresh key      |
| 139.8     | `f64788a0`      | 0             | 7.0    | different passage, chain key    |

The last row of the second table is a guard: the reading account, the key of the account that wrote
the prefix, and a different passage. It reported 0 cached tokens.

An earlier run of the same instrument produced the same shape. Chain `Xf498eb` wrote 8779 tokens
under `04cf3156`, that account hit at 8576 four seconds later, and `f64788a0` missed after 13 s and
hit at 8576 after 31 s. That run also contained one chain where nothing hit anywhere, including the
writing account's own control about 25 s after its write, which is why a boundary row here is never
read without its control row.

### Replication with key ablations

Six thousand token passages, the writer and reader swapped per chain, and two probes added per
chain: the other account reading under a key the writer had never used, and the writing account
reading under such a key. Seconds run from each chain's own write. Every hit reported 5888 cached
tokens, and `input_tokens` was constant inside each chain at 6045, 6047 and 6028.

| Chain     | Writer     | Control       | Other account, first read | Other account, second read | Other account, fresh key | Writer, fresh key | Late read    |
| --------- | ---------- | ------------- | ------------------------- | -------------------------- | ------------------------ | ----------------- | ------------ |
| `C0cc14a` | `04cf3156` | hit at 6.6 s  | 15.6 s, miss              | 35.1 s, hit                | 41.7 s, miss             | miss              | 112.6 s, hit |
| `C186bd0` | `f64788a0` | hit at 11.3 s | 18.9 s, miss              | 35.2 s, hit                | 39.4 s, miss             | miss              | 111.3 s, hit |
| `C2f4017` | `04cf3156` | hit at 6.4 s  | 18.3 s, no usage returned | 37.3 s, hit                | 43.9 s, hit              | miss              | not reached  |

The first read of `C2f4017` returned HTTP 200 with a stream that carried no usage payload, so it is
counted as no information rather than as a miss, and the retry loop issued the intended second read.
After the three chains, a guard read used the reading account and the `C2f4017` key against a
different passage: 6126 input tokens, 0 cached.

### What the six chains show

- The other account missed on its first attempt in every chain, 13 to 19 s after the write, and hit
  on its second attempt, 30 to 56 s after it. Same-account controls hit within 4 to 11 s, so the
  wait belongs to the first reader to touch a prefix rather than to cache writes in general.
- Reuse outlived the chain. Two chains re-read with the chain key about 112 s after the write and
  still reported 5888 cached tokens; no longer window was tested.
- Two guard reads paired a key that had just produced a hit with a different passage, one on each
  account, and both reported 0 cached tokens. Matching account and key is not enough without the
  prompt content.
- Each hit in every table here reports a cached count that is a multiple of 128: 5888, 7552, 8576,
  8704, 9088. Recall works in 128-token blocks, and the uncached tail is the ragged end of the
  shared prefix.
- Attribution held. In the replication run, each request's `safety_identifier` equalled the
  `user_id` that the same account reported through `wham/usage`, on both accounts.
- Latency identified the account rather than the cache. The `pro` account answered in 3.0 to 7.0 s
  and the `promax` account in 0.9 to 1.8 s, hit or miss, in every run, so gateway timings cannot be
  read as a hit signal on a mixed pool.

## Does the key matter

Five reader-side reads used a key the writing request had never used, with `Session-Id` changed
along with it because the client derives `Session-Id` from the key: 2 hit, 3 missed. Four writer-
side reads under such a key all missed. The two fresh-key hits came 7 to 8 s after that same account
had already hit with the chain key, which fits a key that steers which shard serves a request rather
than one that names the entry. The counts are small, so read 2 in 5 as weak evidence rather than as
a rate.

The direction that is well supported is the negative one. Entries crossed accounts, and at least
twice they crossed without a shared key, so neither the ChatGPT account nor `prompt_cache_key`
fences a cached prefix against another account. A gateway that needs cache isolation between tenants
cannot get it from either field, and a fresh key only makes reuse less likely.

## What this does not settle

- How long entries last. The backend echoed `prompt_cache_retention: "24h"`, and the longest reuse
  observed is 112 s after the write. A ladder of delayed reads on one prefix, one chain per run so
  each lifetime test starts from a cold write, would bound it.
- Whether the first miss by the other account is propagation or a shard that is cold for that
  reader. Reading at 5 s steps beside a permanent same-account control row separates "not there yet"
  from "wrong shard for this reader", and tells whether the 30 to 56 s figure is stable or an
  artifact of retry timing.
- Whether the key shifts odds or only correlates. The decisive design holds the prefix and both
  accounts fixed and varies the key alone, repeated enough to attach error bars to writer-side 0 in
  4 against reader-side 2 in 5.
- Whether account-specific latency and the plan difference are the same fact: one account is
  `promax`, the other `pro`, and the same account answered more slowly in every run.
- Whether this holds for other models, or after the instructions and tool definitions that sit
  inside the cached prefix change.

## Method notes

- Each chain generated its passage from the run start time plus a per-chain salt, so no chain could
  read a cache an earlier run had left. Inside a chain the passage is byte-identical across the
  write, the control and the boundary requests, and only the trailing question line changes, so the
  cacheable prefix stays shared while the requests stay distinct.
- The backend remembers cache content between attempts, so a run that dies partway must not be
  replayed with the same prefix. Prefixes derive from the run start time, which makes every attempt
  cold.
- Requests went through the CLIProxyAPI management `api-call` endpoint from the `aiquota-api` container,
  with the `auth_index` pinned per request, alongside `stream: true`, `store: false`, `max_output_tokens` of 16, `reasoning.effort: low`, one tool that is never called, and encrypted reasoning requested.
  Cached tokens come from `usage.input_tokens_details.cached_tokens` in the completion event.
- Runs where nothing hit are not evidence about accounts. Two such runs had passages that differed
  between repeats, one sent a `session_id` header where the backend wants `Session-Id`, and one sent
  `store` as true, which this backend rejects.
- The driver and its raw JSON-lines logs stayed outside this repo. What is worth keeping is the
  observation, the instrument constraints and the control layout, which are all above.
