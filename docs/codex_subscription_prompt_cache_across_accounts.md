# Does Codex prompt cache cross ChatGPT accounts?

Yes, once observed: a prompt cache written by one ChatGPT subscription account was read by a second
account, and it was read with the whole shared prefix (`cached_tokens: 8576` of `input_tokens: 8779`).
The reading request carried the same `prompt_cache_key` as the writing request, so what this proves is
that the cache entry was not fenced to the account that wrote it, given that caller-side key. Whether
the key is what makes the entry reachable, and how long entries stay reachable, are unresolved; both
are stated as open questions below rather than settled.

## How the accounts were addressed

CLIProxyAPI holds both Codex (ChatGPT subscription) OAuth sessions, so probing with a pinned
account is a management-API call rather than a credential copy. The in-cluster
`/v0/management/api-call` endpoint takes an `auth_index` plus a literal `$TOKEN$` placeholder in
`header` and `data`, substitutes that auth file's access token server-side, and returns the upstream
status, headers and body. The token never leaves the pod, and each request's speaking account is
explicit, which is what an account-boundary test needs.

Reaching that endpoint needed `pods_exec` in the `cli-proxy-api` namespace through the
`kubernetes_admin/pods_exec` Action: the `public-coder` ServiceAccount has `pods` and `pods/log` but
not `pods/exec`, the CLIProxyAPI image is distroless (no shell for `pods_exec` anyway), and Sandbox
egress refuses `api.openai.com` and `chatgpt.com`. `services/proxy` is readable but not writable, so
the management `POST` cannot go through `kubectl get --raw`. The driver therefore ran in the
`aiquota-api` container, which already carries the management key and can resolve `cli-proxy-api`.

Two details of the API matter here: `wham/usage` reports `user_id` but leaves `account_id` empty for
these auths, so distinctness rests on `user_id` and e-mail. And upstream calls must use the real Codex
header names: a header arriving as `session_id` is canonicalized to `Session_id`, not the `Session-Id`
the backend reads.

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

Identifiers are truncated SHA-256 fingerprints rather than raw values, including in the result tables
below. The usage endpoint per auth supplied the `user_id`, `plan_type` and rate windows, and is also
the source of the `safety_identifier` fingerprints used for attribution.

## Making the cache observable

Reads of `usage.input_tokens_details.cached_tokens` were zero for every repeat request, including a
byte-identical repeat on the same account, until the cause was read out of CLIProxyAPI's own Codex
executor (`internal/runtime/executor/codex_executor_request.go`): for Responses-format traffic it sets
`Session-Id` to the resolved cache id, which for a client-supplied `prompt_cache_key` is that key, and
additionally sends `Originator` and `Chatgpt-Account-Id`. Sending `prompt_cache_key` in the body
without `Session-Id` is not enough to get a cached read.

Two related behaviours matter when reasoning about a two-account gateway:

- `prompt_cache_key` is also a session-identity signal in the auth selector
  (`sdk/cliproxy/auth/selector.go`, priority 8 of `CanonicalSessionID`), so a stable key keeps landing
  on the same auth. Stable keys split across accounts, which is why an account-boundary test cannot be
  run through model traffic alone: changing the key to move accounts also changes the cache locality
  hint.
- The backend echoes `safety_identifier`, which for these auths equals the serving account's
  `user_id`. That gives backend-side attribution: fingerprinting it per request confirms which ChatGPT
  account the backend charged each call to, independent of the `auth_index` asked for.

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
first), and the response echoed `prompt_cache_retention: "24h"`. All six requests above carry the same
`safety_identifier` fingerprint (`04cf3156`), so one account served that whole chain and the table is
a same-account control rather than evidence about sharing.

Key stability is not cosmetic. The same prefix re-sent under a second `prompt_cache_key` reported 0
cached tokens, and that request carried the other account's `safety_identifier` (`f64788a0`);
re-sending the first key reported 7552 cached tokens and returned to `04cf3156`. That is the selector
behaviour above made visible: the key moved the request to the other account, so a hit there could not
separate "cache follows the key" from "cache follows the account". Separating those needs the account
pinned independently of the key, which is what the `auth_index` path provides.

## Cross-account arms

A single run, one `prompt_cache_key` per chain, `stream: true`, `store: false`, `Session-Id` equal to
the key, ~8.8k token passages. `si` is the `safety_identifier` fingerprint the backend echoed, so
account attribution comes from the backend rather than only from the `auth_index` that was requested.

Chain `Xf498eb`: cache written under account `04cf3156`, then read under the same account and under
`f64788a0`.

| Elapsed s | Serving account | Input tokens | Cached tokens | si         | Reading                     |
| --------- | --------------- | ------------ | ------------- | ---------- | --------------------------- |
| 10.5      | `04cf3156`      | 8779         | 0             | `04cf3156` | cold write                  |
| 14.9      | `04cf3156`      | 8779         | 8576          | `04cf3156` | same-account control, hit   |
| 24.2      | `f64788a0`      | 8779         | 0             | `f64788a0` | other account, 13 s, no hit |
| 41.4      | `f64788a0`      | 8779         | 8576          | `f64788a0` | other account, 31 s, hit    |

The cached count on the cross-account row equals the same-account control row exactly (8576 of 8779),
so the whole shared prefix was reused, not an incidental fragment. Latency did not track the hit: the
second account took about 5 s whether or not the entry was there, while the first account took about
1.4 s either way, so timing was an account property here and not a cache signal.

Chain `X4ce2eb`: cache written under `f64788a0`, read back under `f64788a0` and then `04cf3156`, same
prefix, same `prompt_cache_key`, same `Session-Id`:

| Elapsed s | Serving account | Input tokens | Cached tokens | si         | Reading                      |
| --------- | --------------- | ------------ | ------------- | ---------- | ---------------------------- |
| 46.6      | `f64788a0`      | 8786         | 0             | `f64788a0` | cold write                   |
| 54.3      | `f64788a0`      | 8786         | 0             | `f64788a0` | same-account control, no hit |
| 71.2      | `f64788a0`      | 8786         | 0             | `f64788a0` | control retried at 25 s      |
| 75.2      | `04cf3156`      | 8786         | 0             | `04cf3156` | other account, no hit        |
| 88.3      | `04cf3156`      | 8786         | 0             | `04cf3156` | cross repeated at 12 s       |

Because the same-account control in this chain never hit, these rows cannot support a claim about the
boundary. They say that writes made under `f64788a0` were not readable about 40 s later, including by
the writing account itself, while writes made under `04cf3156` were readable by their own account in
about 4 s and by the other account in about 31 s.

## Open questions

- Is the shared `prompt_cache_key` what makes a cross-account read possible, or is the entry simply
  not account-scoped with the key only controlling locality? Repeating the cross-account read with a
  fresh key answers this: a hit means the entry is reachable without a shared key, a miss leaves the
  key as part of the requirement.
- Why were writes made under `f64788a0` unreadable 25 s later even by their own account, while writes
  under `04cf3156` were readable by their own account in 4 s? Read-back latency versus a routing
  difference between the `promax` and `pro` accounts is not yet separated; longer wait windows on both
  sides would separate them.
- How long entries survive. The response echoed `prompt_cache_retention: "24h"`, and nothing here
  tested a window longer than about a minute.

## Method notes

- Each chain used a fresh passage, generated from the run start time plus a per-chain salt, so no run
  could read a cache written by an earlier run. Within a chain the passage is byte-identical across
  the warm, control and cross-account requests; only the trailing question line differs, so the
  cacheable prefix stays identical while the requests stay distinct.
- Because the backend remembers cache content across attempts, a run that fails partway must not be
  replayed with the same prefix: prefixes are derived per run, so every attempt is independent.
- Runs that reported zero cached tokens everywhere are not evidence about accounts. Two had prefixes
  that differed between repeats, one used `session_id` (underscore) where the backend wants
  `Session-Id` (hyphen), and one sent `store: true`, which this backend rejects.
