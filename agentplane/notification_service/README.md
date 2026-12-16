# Notification Service

Notification Service provides Actions and GitHub App subscriptions and their status. The Session ID keys
each subscription and Dispatcher supplies its exact owning Identity name and UID. Agents read, acknowledge
and message through the Dispatcher's Session mailbox, not through this service.

- [Agent workflows](docs/agents/index.md) are available from the shared guide service through `agentplane guide /notifications/index.md`.
- [API](docs/api.md) covers caller authentication, subscription ownership and source outcomes.
- [Architecture](docs/architecture.md) covers source scheduling and storage.
- [Staging GitHub acceptance](docs/staging_github_acceptance.md) records live delivery and its limits.

## Running and deployment

`:service_image` contains `notification-service`, which applies
[Goose migrations](../postgres/migrate/README.md) before opening listeners or starting workers.
The startup probe waits for initialization. For migration-only startup, pass `--migrate-only` with `AGENTPLANE_NOTIFICATIONS_DATABASE_URL`.
Serving needs a PostgreSQL database, Actions, Dispatcher and PolicyService endpoints with client TLS.
PolicyService supplies live workload credential resolution and Identity attribution. Verify an Action
subscription through a newly opened harness after rollout.

Replicas use the environment's rolling profile: existing replicas keep accepting webhooks and serving requests
while replacements apply migrations and start, so every migration must stay compatible with both old and new
writers (expand–migrate–contract; [migration contract](../postgres/migrate/README.md)). A migration that drops
what the previous image reads needs the `Recreate` hold of
[staging data preservation](../docs/staging_data_preservation.md) until serving replicas run and pass their
checks on the new schema.

The CLI reads the Session from `AGENTPLANE_SESSION_ID` or `--session ID`. For an older central
Session whose prompt names `AGENTPLANE_DESTINATION`, pass `--session ID` or open a new Session.
See [CLI credentials and configuration](../docs/agent_cli.md#configuration-and-credentials).
Retry uncertain creations with the original idempotency key.

The service logs JSON to stderr. `request_timeout_s` (default 15) bounds backend work and each watch
write. Watches revalidate credentials and, for workload callers, Session ownership every 15 seconds.

The TLS listener (`rpc.listen_address`) serves native `Notifications` and `grpc.health.v1`.
`rpc.tls` supplies the server certificate and key, and `rpc.auth` configures SPIFFE client trust.
`operator_reader_services` grants exact service SVIDs the
[subscription diagnostic watch](docs/api.md#session-subscription-diagnostics).
Health probes need no bearer. Service `""` reports readiness (the LISTEN connection and a database
query) and becomes unhealthy on shutdown. `livez` checks process liveness. The HTTP listener (`host`, `http_port`) serves only the signed `POST /v1/webhooks/github`
when the provider is enabled. The App owns the browser facade.

An unexpectedly stopped worker ends the process and logs error types without values. Source events
are appended to the Session's Dispatcher mailbox, which owns notices, acknowledgement and quotas.

Branch-head reconciliation logs changed observations with repository, branch, previous and current head, and
whether a matching push was visible since the previous poll. The counter
`agentplane_notifications_github_branch_observations_total` uses only the `webhook` attribute: `seen`,
`not_seen_at_poll`, or `unknown` for a first observation or rename. `not_seen_at_poll` is not proof of a lost
webhook because the delivery may arrive later. No repository, branch or SHA is a metric attribute.

### Rollback

[Baseline 36](migrations/notifications/00036_baseline.sql) creates a fresh database or adds branch
observations and checkpoints to staging version 35. Before upgrading version 35 it checks
the repository and subscription tables and both delivery matching indexes. If that check fails,
repair the incomplete schema before retrying. Roll back the service image with the schema in place. Mailbox event keys can outlive the observation tables, so never reset the version sequence.

Before deploying [migration 47](migrations/notifications/00047_github_revision_key.sql), confirm all
replicas run the image with [migration 46](migrations/notifications/00046_github_subject_commits.sql)
or newer. Only those workers can read and write revisions using the subject repository alone and consume
queued receipts without a second list of revisions. After migration 47, roll back at most to the migration
46 image and keep the schema in place.

Restore a backup only before admitting
new writes, never over newly accepted work. Keep the Deployment stopped during restore, then verify
readiness, authorization, new writes, expiry and replay deduplication. Staging
verification also includes a fresh Action subscription and a real GitHub webhook delivery;
database checks alone do not prove ingress or runner notice delivery.

## Configuration

Set `AGENTPLANE_NOTIFICATIONS_CONFIG_FILE` to a YAML file checked against [`config.proto`](config.proto); a missing
file fails startup, and unknown keys, including the retired `runner_gateway`, are logged and ignored.
The file is the sole source for static settings; other environment variables cannot override its values.
[`cmd/config.go`](cmd/config.go) adds the checks the schema cannot state. The database URL, GitHub private key, and
webhook secret are read explicitly from their Secret-backed environment inputs; the same keys in the file are ignored.
Configuration changes require a service restart.

`actions` retains its `url`, plus optional `request_timeout_s` (default 5).
The URL must be an HTTP(S) origin; Go derives the gRPC host and port from it, using h2c for `http`
and TLS for `https`. A peer `tls` block verifies its configured server SPIFFE URI and CA.
With `cert_file`, `key_file` and `client_uri`, it presents Notifications' exact service SVID and
requires `token_file` to be absent. This block applies independently of the legacy Actions URL scheme. The
separate `session_dispatcher` connection pins
`spiffe://agentplane/session-dispatcher`.
`session_dispatcher` contains a `target` (`request_timeout_s` is optional). The setting is required.
Staging selects service SVIDs for both peers, with no bearer fallback: no peer sets `token_file` and the
Deployment projects no ServiceAccount token. A bearer-configured peer instead sets `token_file` to its rotating,
audience-specific projected ServiceAccount token and sends no client certificate. The Action
Service client rereads that token file for each RPC. Set `AGENTPLANE_NOTIFICATIONS_DATABASE_URL` through a Secret-backed
environment variable rather than putting the DSN in the ConfigMap.

Roll the application image and its settings ConfigMap together. The settings schema is versioned
with the code.

### Resource quotas

The Notification Service settings accept these deployment-configurable defaults:

```yaml
quotas:
  sessions_per_account: 64
  active_subscriptions_per_session: 64
```

Each value must be positive and is set in the deployment YAML. Configure the same quotas on all replicas.
Lowering a quota does not delete retained data; it blocks new allocations
when capacity is exhausted. `sessions_per_account` counts the Sessions with subscriptions per execution
Identity, across Sandbox incarnations, and `active_subscriptions_per_session` counts a Session's subscriptions that
are neither cancelled nor expired.

### GitHub event retention

Set both windows under `github`, alongside `app_id` if using the webhook source. Retention
settings also apply when no GitHub App is configured. For example:

```yaml
github:
  fact_retention_hours: 168
  raw_body_retention_hours: 6
```

`fact_retention_hours` defaults to 168 and accepts whole hours from 1 to 87600;
`retain_facts_indefinitely: true` replaces it for infinite fact retention. It bounds replay, late association
matching and delivery-ID deduplication, including for active subscriptions.

`raw_body_retention_hours` defaults to 72 and accepts 0 to 87600 hours;
`retain_raw_bodies_indefinitely: true` replaces it for infinite body retention. It cannot exceed fact retention, and
infinite body retention requires infinite fact retention. A file still carrying the retired `null` spelling fails startup. Staging uses the three-day default. Zero stores no new raw
body and begins expiring existing bodies on the next maintenance pass. Expiring a body preserves
its receipt position, digest, identity, compact fact and subject links.
Each [maintenance pass](internal/sources/github/publication/fanout/retention.go)
expires up to 1000 bodies without backfilling. Matching skips receipts that predate compact facts. Their `fact`
column contains JSON null. The same body and fact retention settings apply to them.
Fact cleanup skips receipts awaiting [publication](docs/transactions.md#github-receipt-and-publication).
Once published, an expired receipt and its links are eligible for deletion even if a subscription
has yet to match it. Setting `retain_facts_indefinitely: true` disables that cleanup while the body
setting still applies independently. Neither setting deletes
[Dispatcher mailbox entries](../session_dispatcher/dispatcher/SPEC.md#dispatcher-owned-mailboxes).

Fact cleanup uses the same page size independently for receipts, mergeability transitions,
CI transitions, review/lifecycle transitions and obsolete CI head facts. Unconsumed transitions
can expire. Current PR snapshots and CI facts for actively followed heads remain.

Each subscription can record a checkpoint for the same observation. Cleanup deletes up to one page of
expired observation checkpoints per pass, only after their events are gone. Extra checkpoints
can remain across passes without extending event retention. These settings do not enable the GitHub
provider.

For a rollback across the [hourly settings change](https://github.com/agentydragon/ducktape/pull/20054),
omit both retention keys to use defaults with either binary. Older binaries reject hour keys and
newer binaries reject day keys. Convert custom windows when switching binaries (24 hours per day).

Use a rollback image that writes compact facts and skips JSON-null markers. Writers that omit
the required fact column cannot insert receipts. Readers that treat a marker as a fact could
publish a JSON-null payload.

### GitHub source work and mailbox delivery

Subscription creation, renewal and [publication](docs/transactions.md#github-wake-selection)
can trigger a read. After a successful read, check
[`next_source_check_at`](docs/api.md#current-source-processing-observations). A partial page
continues immediately. A drained subscription goes idle only when it has no repair or retry due.

- Active PR subscriptions keep a [periodic repair deadline](#periodic-pull-request-repair).
- Branch subscriptions selecting `push`, `create` or `delete` schedule the next head check
  `github.freshness_seconds` after the last successful read. This setting also bounds reuse of
  observations and access checks (default 600 seconds, range 60–3600).
- Branch and fixed-commit CI events still depend on webhooks. See the
  [matching contract](docs/api.md#github-webhook-ingestion-and-matching) for catch-up limits
  and [webhook troubleshooting](#github-webhook-troubleshooting) for redelivery.

The service exports these reconciliation metrics through the shared OTLP metrics pipeline:

- `notification.github.subscription.reconciliation.attempts` counts each due GitHub subscription read started.
- `notification.github.subscription.reconciliation.completed` counts finished reads with one `outcome` attribute:
  `success`, `deferred`, `error`, `superseded` (the claim was lost), or `canceled` (the caller was canceled).
- `notification.github.subscription.reconciliation.duration` records processing time in seconds for each finished read.
- `notification.github.subscription.reconciliation.start_delay` records seconds from the persisted scheduled attempt
  time to when processing starts, for reads with a scheduled time. It describes worker delay for a claimed
  subscription; it does not measure webhook delivery gaps or branch-head recovery.

Only the fixed `outcome` values are metric attributes. The service exports cumulative OTLP metrics.
A failed read counts toward `error` even if cancellation or renewal prevents a retry. Look for
`notification source retry` to see which retries committed. Each warning identifies the subscription,
provider, failure kind, safe cause and retry delay. A [closed mailbox](#mailbox-retries) can cause
a retry even when webhook receipt and publication succeeded.

The earliest scheduled or lease deadline cannot tell you how many subscriptions await processing.
The [receipt queue](#github-webhook-troubleshooting) measures a separate stage.

The `agentplane_notifications_github_lock_wait_seconds` histogram measures time waiting to acquire the shared
GitHub-state advisory lock, including deadline and canceled attempts. The lock wait and hold histograms
break down time by `operation` and `outcome`. Hold time includes commit or rollback.
The `agentplane_notifications_database_connections_{open,in_use,limit}` gauges and
`agentplane_notifications_database_pool_waits_total` / `agentplane_notifications_database_pool_wait_seconds_total`
counters sample the service's `database/sql` pool. These metrics contain no SQL text, delivery IDs, or repository labels.

## Mailbox retries

When the Dispatcher refuses an event append, the worker records a processing error and schedules
a retry. The subscription and the retry log distinguish `MailboxSessionClosed` from `MailboxMissing`.
Other refusals, including unclassified responses from older Dispatchers, remain `MailboxError`.
Transport failures follow the separate unavailable path.

- `agentplane_notifications_mailbox_retries_total` counts committed retry schedules by `provider`
  and `reason` (`session_closed`, `no_mailbox`, or `other`). Sum increases across replicas.
- `agentplane_notifications_mailbox_retry_subscriptions` and `agentplane_notifications_mailbox_retry_sessions`
  count active subscriptions and distinct destination Sessions by the last refusal reason. They include
  subscriptions in backoff. A Session can appear under multiple reasons. Each replica samples the same
  database once per export, so take the maximum across replicas for each reason.

A closed Session may have reopened since the last attempt. The gauges clear on successful processing,
cancellation or expiry, and omit samples when the database read fails. The append RPC counter covers
all attempts, including those whose subscription changed before the worker could record a retry.

## GitHub App setup

To enable GitHub ingestion, set `github.app_id` and any non-default provider settings in YAML
alongside both Secret-backed environment variables below. Setting a provider option without the
App ID and credentials fails validation. Retention settings alone leave ingestion disabled.

- `AGENTPLANE_NOTIFICATIONS_GITHUB__PRIVATE_KEY`: PEM App private key.
- `AGENTPLANE_NOTIFICATIONS_GITHUB__WEBHOOK_SECRET`: random webhook signing secret, at least 16 characters.

The private key and webhook secret are read explicitly, validated with the static settings at startup, and never
printed. Remove the App ID, provider overrides and Secret references together to disable the
source. Keep any retention settings for existing receipts. Installation IDs come from GitHub.

Staging is enabled and the operator has installed the App; see the
[live acceptance record](docs/staging_github_acceptance.md). Testing remains disabled.
For another environment, register a separate App, supply its credentials through encrypted deployment
configuration and `secretKeyRef`, and expose only `/v1/webhooks/github` through HTTPS ingress with
matching network policy and TLS. The only public path is the signed webhook; never expose the workload gRPC listener publicly. Verify real App delivery
through the mailbox and harness rather than relying solely on configuration or a successful ingress response.

GitHub issue subscriptions require the App installation to grant Issues read permission; generated
installation tokens request it alongside Metadata, Contents and Pull requests read. Enable
`issues` and `workflow_job` webhook events when configuring the App. Workflow-job notifications
are opt-in; ordinary issue subscriptions default to lifecycle events and comments. See the
[ingestion and matching contract](docs/api.md#github-webhook-ingestion-and-matching).

Current PR check-run and commit-status repair use independent installation-token profiles requesting Checks read
and Commit statuses read respectively. These permissions are not added to the ordinary notification-read token
profile. If an installation cannot grant one repair profile, that refresh reports the access error while the other
resource and ordinary webhook processing continue.

See [current source-processing observations](docs/api.md#current-source-processing-observations)
and the [agent GitHub guide](docs/agents/github.md#follow-github-activity) for review and lifecycle events.

### Subscribing to a fork

A PR subscription follows checks in the base repository, including checks that build a contributor's
head SHA. To follow CI run by the contributor's repository, subscribe to that repository's branch or
commit directly. It needs its own App coverage.

- [ ] **Operator TODO** — Install the staging Notifications GitHub App (ID `5188971`) on
      [agentydragon-agent/ducktape](https://github.com/agentydragon-agent/ducktape).
      Select just this repository in the bot account. Verify that a direct branch or commit
      subscription receives a check run on the fork.

### Periodic pull request repair

The [provider](internal/sources/github/provider.go) schedules the earliest of subject repair,
selected resource repair, mergeability settling and explicit retries. Each successful read
starts its own repair interval. Followers of the same PR share a jitter of up to 20% of
`github.pr_repair_interval_seconds`. The interval defaults to `github.freshness_seconds` and
must be at least that long. See the [settings schema](config.proto)
for bounds and the [deployment](../../cluster/cdk8s/agentplane/notifications.py) for staging values.

A default or `--feedback` PR watch adds one paginated conversation read and one inline comment read
per refresh, shared by followers of the same PR and installation. Each list has its own lease,
diagnostics and backoff. The first read starts with the oldest active follower. Subsequent reads
overlap the previous success by one configured repair interval. The counter
`notification.github.comment.repaired` counts comment versions first discovered by polling, grouped
by `event` (`issue_comment` or `pull_request_review_comment`). A late webhook can still arrive, so this
count alone cannot establish how many deliveries GitHub lost.

**Rolling out comment repair.** Deploy the migration 48 writer to every Notification replica before
starting a binary with migration 49. The first release records webhook versions and can deliver
recovered observations. Migration 49 starts existing PR watches at activation, skipping the period
when an older writer could have delivered a comment without recording its version. New watches
start at creation. To stop polling, roll back to the migration 48 writer with the schema in place.

Ordinary and periodic PR reconciliation share `github.pr_api_requests_per_hour` and
`github.pr_api_request_burst` across replicas per installation. App-authenticated installation
lookups have a separate App budget. Token mints and subsequent pages count against their scope.
An admitted multi-page read can borrow future credit to finish. GitHub's rate-limit reset and
`Retry-After` suspend requests within that scope.

The following gauges use one database snapshot per scrape. They count each resource selected
by an active PR subscription once, even when multiple followers share it. Use `max by (resource)`
across replicas. A failed snapshot omits the gauges.

- `agentplane_notifications_github_pr_refresh_outstanding` counts missing, stale, failed and
  in-flight refreshes. A stale cache can be waiting for its normal jittered repair deadline.
- `agentplane_notifications_github_pr_refresh_oldest_success_seconds` reports the age of the
  oldest retained success. It is absent for a resource with no retained successes.
- `agentplane_notifications_github_pr_refresh_without_success` counts selected refreshes
  with no retained success, including rows whose success was invalidated.

A successful reconciliation can still reschedule individual resources. To diagnose slow repair,
compare these counters by shared `resource` and budget `scope` (`installation` or `app`).

- `agentplane_notifications_github_pr_api_requests_total` counts request attempts by `outcome`.
  `admitted` charges the budget. `local_pacing` and `github_backoff` defer the request before
  it reaches GitHub. An active GitHub block takes precedence when both limits apply.
- `agentplane_notifications_github_pr_api_rate_limits_total` counts GitHub responses that
  impose a block, including successful responses with no quota remaining. One such response
  can defer many later requests.

`agentplane_notifications_github_pr_api_wait_seconds` measures wall time from a shared
resource's first budget deferral to its next admission in the same scope. The histogram
groups completed waits by `resource`. It includes time between worker attempts, even across
replicas or restarts. It omits requests admitted immediately and waits still in progress.
A token mint or the first page can end the wait. Further pages do not add samples.

Migration 50 adds nullable timestamps to the shared refresh rows. Leave them in place on
rollback. During a mixed roll only upgraded replicas record waits.

During a rolling upgrade, [maintenance](internal/sources/github/maintenance.go) seeds up to 100
idle PR subscriptions per pass at startup and each minute, spreading first deadlines over the
interval. On rollback leave the budget table in place and verify webhook-triggered delivery.
A replica without periodic repair can leave subscriptions idle until an upgraded replica
reschedules them.

### GitHub API transport overrides

The `github` settings also own `api_url` (default `https://api.github.com`),
`request_timeout_s` (default 5, positive and finite), and `api_version` (default `2022-11-28`).
Set them in deployment YAML. Restart the service after changes.
HTTP(S) mock endpoints and REST path prefixes such as `/api/v3` are supported. URLs with
embedded credentials, query strings or fragments are rejected; redirects remain disabled.
The configured endpoint receives App JWTs and installation tokens: only use trusted endpoints,
and use fixture credentials for local mock services. These are deployment-owned settings,
not subscription-controlled destinations, and do not alter egress authorization.

## GitHub webhook troubleshooting

Open [GitHub notifications](https://grafana.allegedly.works/d/agentplane-notifications) in Grafana’s
**Agentplane** folder to compare admission failures with database contention and worker activity.
First distinguish requests waiting for a replica to read the body from committed receipts
waiting for the worker. Only committed receipts survive a restart.

### HTTP admission and refusals

Check the [staging settings](../../cluster/cdk8s/agentplane/notifications.py) per replica.
Workers (`source_workers`), gRPC and webhooks share the database pool (`database_max_open`,
`database_max_idle`). Under `github`, `webhook_concurrency` limits active requests through the
response. Up to `webhook_queue_size` more can wait before a body read. A zero or omitted size
rejects overflow immediately. The wait consumes up to `webhook_queue_wait_ms` of the total
`webhook_timeout_ms` budget.

Under `agentplane_notifications_github_webhook_`, compare `attempts_total` with `accepted_total`
(outcomes `new`, `duplicate`, `ping`) and `failures_total` by reason. Short bursts can fall between
samples of `active` and `waiting`. If a counter's first sample is already positive, an increase
over the window can miss those failures. Check raw values, replica restarts and rejection logs.

- Before body read, `ingress_busy` means no room to wait, `admission_timeout` means the wait or
  request deadline expired, and `admission_cancelled` means the request was cancelled.
- For body reads, distinguish `body_deadline_unavailable`, `body_timeout`, `body_unreadable` and
  `body_too_large`.
- Check `invalid_delivery_id`, `invalid_signature`, `unsupported_event`, `missing_repository` and
  `payload_validation` against the [webhook contract](docs/api.md#github-webhook-ingestion-and-matching).
  Only `payload_validation` includes a `problem` naming schema fields and array positions.
- `payload_unreadable` indicates an internal decoding failure. `delivery_reused` means the event
  or body conflicts with a retained delivery. For storage failures, distinguish `ingest_timeout`,
  `ingest_unavailable` and `ingest_failed`.

Search for `GitHub webhook rejected` with the HTTP status and fixed reason. The log omits
`delivery_id` unless it parses as a UUID. Treat headers as untrusted even when the body signature
passes. The log caps `event` at 64 characters and indicates truncation with `event_truncated`.
Rejection logs omit the body, signature, secret and raw backend errors.

GitHub does not automatically retry failed requests. A timeout can follow a successful commit.
Redeliver the same ID from the App's Recent Deliveries or use the App delivery-attempt API with
App authority. A retained receipt returns `duplicate: true` even after raw payload expiry.
A new commit returns `duplicate: false`.

### Durable receipt queue

Roll out migration 40 and the receipt worker to **every replica** before enabling
`github.async_receipts`. Omission keeps inline processing. The switch leaves admission limits
and `github.wake_mode` unchanged. See [receipt and publication](docs/transactions.md#github-receipt-and-publication).

HTTP 202 confirms durable receipt for non-ping deliveries. Compare `github.ingest` transaction
latency with `github.apply_receipt`. The queue metrics share the prefix
`agentplane_notifications_github_receipt_queue_`.

- Take the maximum of `depth` and of `oldest_seconds` across replicas. Each samples the same
  database. Age measures the receipt at the lowest pending position, the one the worker tries
  next. Both gauges read zero on an empty queue and omit the sample if the query fails.
- Sum rates of `enqueued_total` and `applied_total` across replicas to compare committed
  arrivals and completions. Inline processing normally leaves both flat. An inline writer
  joins an existing backlog to preserve order. Duplicates and empty polls count toward neither.
- `publication_seconds` measures each queued receipt once, from the database receipt timestamp
  through the worker observing a successful publication commit. It includes retries and excludes
  subsequent mailbox delivery. Aggregate bucket rates across replicas before computing percentiles.
  Pair this with `oldest_seconds` since a stalled receipt contributes no latency sample until it succeeds.
- Sum increases in `failures_total` across replicas to count failed worker attempts.
  Repeated failures can all refer to the same receipt.

This query identifies the head of the queue in the Notifications database.

```sql
SELECT q.pending, q.oldest_position, now() - d.received_at AS oldest_age
FROM (SELECT count(*) AS pending, min(delivery_position) AS oldest_position FROM github_delivery_work) q
LEFT JOIN github_delivery d ON d.position = q.oldest_position;
```

If the oldest position stops advancing, look for `GitHub receipt processing failed`.
A persistent failure blocks later receipts. Fix the cause and let the worker retry.
Redelivering a pending ID only confirms the duplicate. To roll back, first disable
`async_receipts` on every replica and verify the queue drains before reverting to a
binary without a worker. Leave the additive migration in place.

### Dispatcher subscription cutover

Use the deployment's `subscription_rollout` setting in order. Each step requires a
completed rollout. Do not switch existing watches in place.

1. **legacy** (default). Deploy the Dispatcher, Notifications and CLI builds that understand
   both modes. Verify every replica and rollback image before changing settings.
2. **providers**. Dispatcher accepts new watches. Notifications scans both providers every
   ten seconds. Existing clients and watches continue on their old path. Once all workers
   have rolled, run a canary with `AGENTPLANE_SUBSCRIPTION_BACKEND=dispatcher` and
   `AGENTPLANE_SESSION_ID` set. Follow a PR and an Action owned by that Identity. Verify
   an acceptance before updates, denial of another Identity's Action, and no duplicates
   after a worker restart. Close and reopen the canary Session and verify one cancellation
   summary. Check that the legacy CLI still lists only its own watches.
3. **dispatcher**. Drain legacy writers before starting this phase. Notifications
   cancels legacy watches on startup. Roll all clients, including existing runner
   processes: templates apply the backend variable only to newly started processes.
   Suspend and resume every running Environment right after the rollout; resume
   re-derives its spec from the current template. Until then its CLI still creates
   legacy watches, which no longer deliver.
   Verify the CLI can create, list, renew and cancel through the Sessions route and
   the app can read the Session's watches. Use `--session` for another owned Session;
   list pagination now uses the last version as `--after`.
4. Once existing clients can resubscribe, set `subscription_cutover_before` to the fixed
   RFC3339 cutover instant. Dispatcher sends one inbox event to each still-open Session
   created before it. Reusing the same cutoff and event key is safe. Remove the setting
   after rollout. Old entries remain readable; changes in the gap may require a fresh
   source read.

During the canary, roll back clients before providers. After retiring old watches, keep
provider support running and roll forward: returning to legacy mode cannot restore
cancelled subscriptions. The Notification Service retains source checkpoints under a
per-watch scheduling key. Dispatcher checks current eligibility at every delivery, even
if the provider's two-minute scheduling lease has not expired.

### Subscription delivery

Check subscription and mailbox state separately. HTTP acceptance alone cannot confirm that a
runner received the notification or an agent acknowledged it.

Check for unpredicted nonempty pages before narrowing wakeups. In `shadow` mode the prediction
tests subject and revision selection. In `targeted` mode it tests CI event selection and records
`agentplane_notifications_github_event_shadow_pages_total`. Look for
`GitHub shadow routing missed a nonempty page` in the service logs. The `raw` and `generated` counts
distinguish matching deliveries from entries generated by state observations. Independent triggers
can also schedule a read. Shadow and branch totals reset as replicas turn over.
