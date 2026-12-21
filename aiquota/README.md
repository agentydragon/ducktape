# aiquota API

`aiquota` can run as a small in-cluster API and an Authentik-gated browser
dashboard in addition to the CLI and GNOME extension. Its Kubernetes manifests
and Deployment are separate from CLIProxyAPI. The API's Claude and Codex adapters
use the CLIProxyAPI integration; they do not mount or access CLIProxyAPI's OAuth PVC.

## Endpoints

```text
GET /healthz
GET /readyz
GET /metrics
GET /v1/quotas
GET /v1/events
GET /v1/providers/{provider}/raw
GET /v1/providers/claude/prepaid-balance/raw
```

`/healthz`, `/readyz`, and `/metrics` are public for Kubernetes and Alloy.
Quota endpoints accept either a signed browser OAuth session or:

```http
Authorization: Bearer <AIQUOTA_API_BEARER_TOKEN>
```

`/v1/quotas` returns the shared view model (`aiquota/render/view_model.py`): each
provider's selected display snapshot, its provenance and the latest fetch status, plus the derived policy bits every surface renders —
`currently_over_plan`, `extra_status`, `monthly_extra_spend`, the peak-burn schedule, and per-window presentation (pace, forecast, tint and meter position). Serving those rather
than letting each client re-derive them is what keeps the CLI, GNOME popup, browser
dashboard from drifting (see AGENTS.md). `/raw` returns the response body
from the provider's usage endpoint, with fetch status and content type. It also
carries the bounded exact response bytes as base64, their full-body SHA-256 and
original byte length. The exact-byte field is truncated only when the response
exceeds the 1 MiB capture cap. It never returns request or response headers,
OAuth refresh responses, cookies, or credentials.
The Claude prepaid endpoint has a separate raw route and capture slot so it does
not replace the normal Claude usage response.

`/v1/events` uses the same browser-session or bearer authentication and sends
Server-Sent Events. It first emits `event: view` with the complete `/v1/quotas`
view JSON, then emits the latest view after each newly published quota snapshot.
Updates coalesce to the newest snapshot for slow clients; reconnecting starts with
the current view instead of replaying history. While connected, each stream also sends
a refreshed presentation every second, without polling providers. This keeps pace and
tint current as time passes. The stream disables proxy buffering and also emits when a
time-derived peak-burn status changes between provider polls.

## Browser dashboard and OAuth API

`https://aiquota.allegedly.works/` is a React dashboard rendering the same state as the
CLI and the GNOME popup. Browser and GNOME meters pair usage fill with a tick for elapsed
window time; CLI rows show usage and the same reset countdown and forecast, plus banked
resets, extra spend, and peak-burn hours. Its wire types are generated from this API's
OpenAPI schema (`//aiquota/frontend:schema`). aiquota owns an
Authentik OAuth authorization-code flow: `/auth/login` redirects to the
`aiquota` OIDC provider, `/auth/callback` verifies the returned token, and a
signed, HTTP-only app session gates both the frontend entry point and the
existing `/v1/*` API. That API also continues to accept its existing bearer
credential for unattended clients. Authentik's application policy and
aiquota's expected `preferred_username` both restrict browser access to
`agentydragon`.

Do not put the bearer token in browser code or an OAuth session.

## Local clients

The CLI and desktop daemon use the same API through
`~/.config/aiquota/config.toml`. Home Manager materializes that file with the
bearer token and configures it for `https://aiquota.allegedly.works`; the token
is not kept in the source tree. GNOME receives the daemon's live view over the
session D-Bus. The daemon starts only when `ducktape.aiquota.remoteApi.enable`
is set. Local clients require this configuration file; without it they fail
instead of enabling the local provider defaults.

Remote results use the normal local `~/.cache/aiquota/quotas.json` cache. The
CLI can use the last cached snapshot while offline, and the desktop daemon
publishes its cached snapshot to GNOME while reporting that the live stream is
disconnected. The browser and GNOME popup display stream connection status instead
of routine server snapshot-age counters. Provider errors and stale-data warnings remain
visible even when the stream is live.

The desktop D-Bus interface exposes `Status`, `Error`, `LastAttemptAt`, and
`NextRetryAt`. The two timestamps are Unix epoch seconds; `0` means unset.
`LastAttemptAt` is recorded before each desktop stream connection attempt, and
`NextRetryAt` is set only while the daemon waits through retry backoff. The GNOME
status row shows their live age/countdown separately from server provider-fetch
timestamps. A NetworkManager online transition interrupts backoff or a stalled
stream so the daemon can reconnect immediately; regular backoff remains active
when network monitoring is unavailable.

## Provider polling

The API server reads its polling policy from `/etc/aiquota/config.toml`
(or the path in `AIQUOTA_CONFIG`) at startup. For example, this sets a
10-minute quota interval with provider calls limited to the scheduled collectors.

```toml
[polling]
poll_interval_seconds = 600
history_interval_seconds = 3600
refresh_on_read = false
```

The quota collector starts immediately and waits `poll_interval_seconds` after
each collection (default 300 seconds). It runs with or without ClickHouse and
whether or not clients are connected. With ClickHouse configured, the collector
persists its snapshots and readiness waits for the first successful write.

By default, `refresh_on_read` is true. Authenticated quota and raw GETs or a new
event stream can refresh an in-memory snapshot once it reaches
`cache_ttl_seconds` (default 120 seconds). With `refresh_on_read = false`, these
endpoints serve the latest collector snapshot and return HTTP 503 until the first
one is available. The response header is `Cache-Control: no-store` in both modes.
Each new snapshot is published to all active event streams.

Explicit TOML intervals override `AIQUOTA_POLL_INTERVAL_SECONDS`,
`AIQUOTA_HISTORY_INTERVAL_SECONDS`, and `AIQUOTA_CACHE_TTL_SECONDS` respectively.
Restart the API server to apply changes.

## Presentation

The CLI, GNOME popup and browser group subscription quotas separately from API balances.
Provider headings stay short; labelled balance and grant rows preserve each pool's units,
organization and product restrictions. Grant rows show remaining value and expiry; expanded
details add the original amount when it differs from remaining, and exact remaining value
when rounding hides a fraction. The optional `original_repeats_remaining` presentation hint
suppresses repeated originals; older payloads without the hint still show the existing
`original` string.
Monetary balances use the shared `Balance` label within their provider and organization;
Claude's separate subscription prepaid pool is identified in details. Banked resets are separate
from monetary and paid-credit balances.
Known zero banked resets remain available in details. The default shows zero only when
included quota is exhausted and no displayed window awaits updated usage after its reset.
Positive counts stay visible; an unknown count is never shown as zero. Stale readings retain
their stale warning.

GNOME places a single ungrouped subscription balance in the provider heading and API balances
in separate rows. Its popup wraps to a bounded width. Broad API promo scopes are shown in
details; product or model restrictions remain visible in the default output on all surfaces.

`aiquota --details` expands numeric pace, exact expiry times, all known reset-credit expiries,
peak schedules and original error messages. An expanded peak schedule includes the active interval
and the following windows: its start remains useful context while the compact summary reports when
the current multiplier ends. The default keeps usage, reset countdowns,
forecasts and concise error summaries. `--verbose` remains provider-response debugging.
The tmux segment shows one compact subscription summary per provider and omits API balances.
GNOME's panel also reserves API balances for its popup.
The GNOME preferences can show an exhaustion forecast as `📉 ~2d 17h` and omit
`in` from reset countdowns. The Nix home configuration selects both compact forms
and hides the panel's `pp` suffix.

All surfaces use local 24-hour time with minute precision. Expiries within 14 days before or after now include
the time without a zone label; more distant expiries show a date, with the year when different.
Details show the full local timestamp and zone. USD summaries show cents for amounts below
10 major units when needed, a signed less-than-one-cent threshold for smaller nonzero amounts,
and whole units above 10. Other currencies retain their provider-reported minor-unit precision
below 10. Exact details appear when rounding hides a difference at the currency's precision;
provider precision remains in the underlying response. Forecasts extrapolate average usage
since the window started.
The meter fill shows quota used and its tick shows elapsed window time.

Provider observations become stale after ten minutes or two configured quota poll
intervals, whichever is longer. A failed provider refresh or server connection is shown
separately and does not by itself make a recent observation stale. Claude prepaid
balance observations have their own timestamps and use the same age threshold.
Transport connection state is separate from provider freshness. CLI server failures retain the selected cached reading,
show an offline warning with the exception type and message,
and refresh countdowns without fetching providers or choosing a
different snapshot. Stale forecasts are suppressed. Current paid/extra signals, including
compact `⚡` markers, also stop when the reading is stale or any displayed window is awaiting
updated usage. Positive reported extra spend this month remains visible from the selected
snapshot when extra usage is disabled or refresh fails, with the same stale/error indicators
as that snapshot. It records monthly history rather than current spending activity. A new
spend-only observation replaces the previous snapshot; omitted quota windows remain unknown
rather than inheriting an older reading with the new timestamp. After a
reset deadline passes, usage remains the last reported value and the surface says it is
awaiting updated usage.

Full views show exhaustion in each window and paid-credit availability in its balance row, so
they do not repeat those facts in a status sentence. When a fresh exhausted window makes extra
usage enabled, the monthly-spend row carries that state; a status fallback remains when no
monthly-spend row is present. Monthly spend alone never establishes that the setting is enabled.
The compact GNOME panel and tmux segment keep their `⚡` signal when current paid or extra usage
applies.

## Historical collection

The in-cluster Deployment refreshes every enabled provider every five minutes even
when no API client is active. Each provider snapshot is appended to the shared
analytics ClickHouse cluster:

- `aiquota.raw_http_observations` stores bounded exact upstream bytes,
  integrity metadata, errors, normalized provider JSON, and the quota-window
  values used by the typed projection.
- `aiquota.aiquota_windows` stores typed quota-window and extra-spend fields
  for direct Grafana queries. A ClickHouse materialized view projects these
  rows from the raw insert, avoiding a partial two-table write.

### History endpoints

Codex also serves endpoints describing usage and resets over time:

```text
GET https://chatgpt.com/backend-api/wham/profiles/me
GET https://chatgpt.com/backend-api/wham/rate-limit-reset-credits
GET https://chatgpt.com/backend-api/wham/analytics/daily-workspace-usage-counts
GET https://chatgpt.com/backend-api/wham/usage/daily-token-usage-breakdown
```

`profiles/me` returns `stats.daily_usage_buckets` — one account-wide token total
per day for the last twelve months. `rate-limit-reset-credits` returns each
granted reset credit with its type, status and grant time. Both restate their
whole series on every call, so the first successful poll backfills the period
before aiquota existed, and a slower `history_interval_seconds`
(default hourly) collects them without rewriting an unchanged year every five
minutes.

The workspace usage endpoint supplies the last 30 UTC dates grouped by day.
It reports text token counts for daily totals and individual clients, and
separate model rows with reported credits and activity counts. Model rows may
omit token counts: these stay unknown, not zero. The `balance_unit` belongs to
the provider's credit figures; do not interpret them as dollars or as a quota
window's token limit. This is daily activity rather than an exact five-hour or
seven-day quota-window ledger. The endpoint can lag or omit recent activity.

The exact response is stored in `aiquota.raw_http_observations` and its rows
project to `aiquota.usage_breakdown_daily`. Each observation restates daily
values: select the latest observation for each account and report, then group
its rows by date and all applicable dimensions instead of summing observations.
Missing fields remain `NULL`.
These are separate from the profile token totals and must not be added to them.
An unavailable supplemental endpoint does not discard the other history.
The second daily endpoint reports attribution by model, surface, and source.
Despite its name, its `units` may be `percent`; the response's `models[].credits`
then contains relative values, not absolute credits or token counts. AIQuota
stores these in `value` with `unit` and `report = 'usage_attribution'`, separate
from `report = 'usage_breakdown'` absolute counts and credits. Preserve the
additional speed, surface, thread source and turn trigger when grouping rows.

They land in `aiquota.raw_http_observations` under the provider's own `source`,
with `quota_windows` empty and the `token_activity` / `reset_credits` columns
populated; materialized views project those into `aiquota.token_activity_daily`
and `aiquota.reset_credits`. Rows are kept per observation rather than collapsed,
so the repeated readings of the current day show usage accruing within it and a
credit's status change is dated. For the settled total of a past day, take
`argMax(tokens, observed_at)` grouped by `start_date`.

Raw capture is keyed per endpoint (`codex_token_activity`, `codex_reset_credits`)
so a provider reading several endpoints in one cycle keeps every body.

The current Codex usage response also carries
`rate_limit_reset_credits.available_count`. AIQuota displays this authoritative
live count as banked resets in the CLI, GNOME popup and browser; it never
redeems a credit. When the companion detail endpoint names an expiry for a
currently available credit, those surfaces display the next expiry, labeling it
as _known_ when the lookup is incomplete. The
historical credit rows above remain available for analytics, but their detail
list may be capped or omitted and is not used as the live count or assumed to
be a complete expiry list. If fetching or parsing that supplemental detail fails,
`reset_credit_expiry_lookup_failed` marks the partial result while preserving the
count and quota windows; a successful lookup with no expiry dates leaves the flag
false.

The same usage response can include a separate `credits` balance for paid
usage beyond the included quota. AIQuota shows that balance in provider credits
(not dollars) on the browser board, CLI, and GNOME popup. An exhausted Codex
window with a positive balance is marked as having paid credits available; the balance is
the provider's latest reading, not a per-request charge ledger. Earned resets
remain separate from this balance.

Claude's usage scrape requests `cedar_ember=1` with the Claude Code OAuth
user-agent format, which exposes its reset grants in the same captured response.
The CLI, GNOME popup and browser show their remaining count, scope and expiry;
Fable resets are distinct from full resets. Paused and scheduled grants stay
labelled; a held count does not imply every grant is redeemable right now. An
absent, ineligible or malformed inventory means unknown, not
zero. If Anthropic rejects the optional query, the scrape retries ordinary usage.
Raw responses, including the inventory, remain in `/v1/providers/claude/raw`
and `aiquota.raw_http_observations`. AIQuota never redeems resets.

Claude's OAuth provider also reports a prepaid monetary balance through its
organization's `/api/oauth/organizations/{uuid}/prepaid/credits` endpoint. AIQuota
first reads `/api/oauth/profile` to obtain the organization UUID, then parses the
exact `balance.credits.amount_minor`, `balance.credits.exponent`, and response
`currency` fields. It does not derive the amount from rounded `balance_credits`
or tranche totals. This balance is displayed as money, separately from Codex paid
credits. Profile and balance lookups are supplemental: if either fails while the
usage request succeeds, quota data stays successful and the Claude prepaid row
shows `unavailable`. The prepaid response is retained under its own raw-capture
key and is available at `/v1/providers/claude/prepaid-balance/raw`.

OpenAI Platform credit grants are a separate API billing pool from Codex paid
credits. The CLI, browser board, and GNOME popup show the available API credit
balance alongside the OpenAI API heading and summarize grants by remaining
amount and expiry.

For multiple Platform sessions, configure `[openai_platform.accounts.<instance>]`
with a proxy `url` and optional `label` for each account. The instance name is
the stable AIQuota account ID; it identifies the configured session, not a
verified OpenAI organization. Keep each session bound to the same organization:
replacing it with another account would attribute the previous reading to the
new session. The single `openai_platform.url` setting remains supported.

Anthropic Platform credits use the private platform-session proxy and the
separate `/api/organizations` and per-organization
`/api/organizations/{uuid}/prepaid/credits` endpoints. AIQuota lists only
organizations with the `api` capability and reports each organization's
Anthropic API credit balance and active grant tranches separately in the CLI,
browser board, and GNOME popup. Tranche scope is retained so product- or
model-restricted promotional credits are not presented as generally available
funds. This Platform balance is distinct from Claude's OAuth subscription/prepaid
balance.

Raw response rows retain one year; typed quota observations retain five years.
ClickHouse inserts use `JSONEachRow` over its internal HTTP endpoint with
asynchronous inserts enabled, so small periodic batches are combined before
creating MergeTree parts. Quota provider failures are recorded in snapshots and
provider-success metrics; HTTP and OS IO failures that escape adapters are
logged and retried by the collectors. `/readyz` becomes successful after the
first persisted snapshot while configured collectors are running; an unexpected
collector failure stops the lifespan task group and makes `/readyz` fail.
Prometheus metrics report provider and ClickHouse outcomes.

### Gauge resolution

**Deviation:** the parsers type the percentages as `float`, but both providers report
whole percentage points. From 2026-08-28 to 2026-09-30, no stored reading of Claude's
`five_hour`/`seven_day` `utilization` or Codex's `used_percent` was fractional, and the
last 30 days of stored upstream bodies contain no fractional percent, so the difference
between two readings is known to within one point. Whether upstream floors or rounds is
not established. Recheck with:

```sql
SELECT provider, window_name, window_seconds, count() AS n,
       countIf(used_percent != round(used_percent)) AS fractional
FROM aiquota.aiquota_windows
GROUP BY provider, window_name, window_seconds
```

The same history shows which windows exist: Claude reports a 5-hour and a weekly window,
and no `seven_day_opus`/`seven_day_sonnet` object appeared in the last 30 days of bodies;
Codex reports a single weekly window, plus `GPT-5.3-Codex-Spark` windows that read 0 and
stopped appearing on 2026-09-17.

### Schema

`schema.sql` defines every table, materialized view, and column aiquota owns
inside the (admin-bootstrapped) `aiquota` database. The API server applies it
over ClickHouse's HTTP interface, one statement per request, before it starts
collecting (`ClickHouseSnapshotSink.apply_schema`); a failure ends the process,
so the Pod restarts until the schema applies. A schema change therefore ships
in the same PR as the code that needs it, with no Job or version number to
bump. `CREATE` and column additions use `IF NOT EXISTS`; materialized view
queries are replaced with the same definition on each start.

## Credential ownership

### Managed Claude Code credential file (local default)

With its default `claude.credentials_path` of
`~/.claude/.credentials.json`, aiquota reads Claude Code's OAuth credential
file. If the access token is expired, aiquota uses the file's refresh token and
**writes the rotated credentials back to that same file**. It therefore becomes
an additional writer alongside Claude Code itself. Use this mode only when that
shared-file ownership and its concurrency risk are acceptable; it is not
appropriate where another process is the declared sole refresh owner.

### CLIProxyAPI integration

The deployed API discovers Claude and Codex credentials through CLIProxyAPI's
management endpoint and requests each account's usage separately. Both deployments
receive the management key from the SOPS-managed `cli-proxy-api-management`
Secret. CLIProxyAPI owns the setup token, credential PVC, `$TOKEN$` substitution,
and OAuth refresh.

`auth_index` selects a credential for a single request. AIQuota identifies
Codex accounts by the provider account ID in CLIProxyAPI's parsed ID-token
claims, and Claude accounts by account and organization UUIDs from the profile
endpoint. The same organization UUID scopes the prepaid balance lookup.
The API exposes an account ID and, when available, email and reported
plan category in the authenticated quota response. An account's last success
and errors are tracked separately. Legacy history has an unknown account; it is
not attributed retroactively. Percentages from separate accounts are not added.
If a raw endpoint has multiple matching accounts, pass `?account_id=...`.

The server config can provide an owner-chosen label and tier for an account.
Copy the exact account ID from the authenticated `/v1/quotas` response. A
configured tier is a user annotation, distinct from `plan_type`, the category
reported by the provider; the latter may not identify an exact subscription.
For example:

```toml
[accounts."codex:provider-account-id"]
label = "main"
tier = "Pro"
```

The CLIProxyAPI management surface is not exposed through the public
`cli-proxy-api.allegedly.works` route; that route only forwards `/v1` model
traffic. The integration key is broad by design, so keep it limited to this
in-cluster path.

The API bearer token is a SOPS-encrypted Kubernetes Secret at
`cluster/k8s/aiquota/aiquota-api-bearer.sops.yaml`.
