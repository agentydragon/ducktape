# GitHub Observer

GitHub Observer processes GitHub App watches, reconciles GitHub state and reports diagnostics to Dispatcher. Actions publishes its own request events.
Dispatcher owns subscriptions and supplies the execution Identity. Agents read, acknowledge
and message through the Dispatcher's Session mailbox, not through this service.

- [Agent workflows](../notifications/docs/agents/index.md) are available from the shared guide service through `agentplane guide /notifications/index.md`.
- [API](../notifications/docs/api.md) covers caller authentication, subscription ownership and source outcomes.
- [Architecture](docs/architecture.md) covers source scheduling and storage.
- [Staging GitHub acceptance](docs/staging_github_acceptance.md) records live delivery and its limits.

The shared provider client watches Dispatcher assignments. Each connection starts
with the current set, then sends changes and removals. On reconnect the client
rebuilds the set. Local refreshes keep active follows alive and retry temporary
failures. Both providers require a Dispatcher with streaming support.

## Reads for Actions

The [GitHubReads RPC](api/reads.proto) admits only the Actions service SVID. For
`github_public_repository`, Observer asks GitHub anonymously. Concurrent requests for the same
repository share one in-flight lookup. Each later decision requires fresh evidence. A missing
peer, timeout, redirect or rate limit leaves the rule unmatched. No installation permissions
or webhook state can prove public visibility.

The [linked reader](linked/reader.go) runs inside Actions against the MCP connection recorded
on the approval request. It reads label colors and resolves a branch to one commit before reading
file baselines. Actions checks the account before and after the read and rechecks the pending
push receipt before displaying the comparison. A GitHub App installation can see a different
set of repositories, so it cannot stand in for the operator.

### Advisory refreshes after GitHub writes

After a successful GitHub MCP write, Actions can [nudge](api/reads.proto) an existing
branch or pull request watch. Branch and file writes target the named branch. PR updates
and merges target the PR. Conversation comments, reviews and inline replies target the
corresponding PR feedback list. The [sender](../action_service/cmd/github_hints.go) uses
explicit targets from known GitHub contracts and skips writes without a usable target.

Only the Actions service SVID can send a hint. It contains a repository and target,
never a result, token or proposed observation. Observer advances a matching refresh
deadline and wakes followers. The worker checks access and reads GitHub as usual.
Already due or in-flight work, failure backoff and API budget waits take precedence.
Actions drops hints when its sender is busy; it never waits for delivery or retries
the write. Webhooks and periodic repair still cover missed changes.

### Deferred: service-backed Action executors

If more integrations need durable background work, consider letting GitHub Observer
implement GitHub Actions and their previews. Actions would still own the catalog,
caller authorization, policy decisions, approvals and audit history. A GitHub executor
could resolve targets, present a diff, enforce an approved branch head, recover ambiguous
writes and schedule refreshes locally.

Revisit with one Action such as `push_files` before defining a shared protocol. Work out
which preview facts bind approval, how to preserve the linked account, how Actions can
inspect typed policy evidence and when an interrupted write is safe to retry. Opaque
preparation tokens alone cannot answer those questions. Execution stays in Actions for now.

### TODO: Further Actions integration

- [ ] Define account-scoped delegation before serving private previews remotely. Cover account
      changes and revocation, and isolate caches and request budgets by credential scope.

### Watch snapshots and anonymous quota

Actions can call GitHubObservations with a live watch ID. Observer validates the installation
generation and access deadline and returns the last branch or PR observation. Check runs,
commit statuses and reviews have independent freshness timestamps. Recheck preconditions
at execution time; never authorize a mutation from a watch snapshot.

Anonymous requests share a PostgreSQL budget across replicas (60/hour, burst five).
GitHub reset and retry deadlines override pacing. Track admissions, pacing, backoff and
exhaustion by event in `agentplane_github_observer_anonymous_budget_events`.
Completed visibility answers are never cached.

## Running and deployment

The binary, Deployment and Service use `github-observer`. Actions connects to
`spiffe://agentplane/github-observer`. The webhook hostname, database, migration
history and persisted Dispatcher provider key retain their original names.

Roll out the compatible Actions and Dispatcher images before switching the workload.
Verify that the selected `agentplane-github-observer` image tag has been published.
After rollout, check receiver readiness, webhook delivery, an existing watch and an
anonymous visibility read. Roll back the chart and image pin together before reverting
identity compatibility. No subscription migration is required.

`:service_image` contains `github-observer`, which applies
[Goose migrations](../postgres/migrate/README.md) before opening listeners or starting workers.
The startup probe waits for initialization. For migration-only startup, pass `--migrate-only` with `AGENTPLANE_GITHUB_OBSERVER_DATABASE_URL`.
Serving needs a PostgreSQL database and a Dispatcher endpoint with client TLS. Verify an Action
subscription through a newly opened harness after rollout.

**Rolling document migration (57–59).** Keep the normal rolling profile. Startup adds nullable
columns with a short DDL lock timeout and installs a procedure. New replicas write the full JSON
and a temporary JSONB projection in the same transaction. Readers prefer the new fields and
fall back to old rows. Old readers cannot see escapes that JSONB rejects. If an old writer
supersedes a current observation, a trigger invalidates the stale copy. New signed bodies go
directly into `raw_body`; expiry clears both body columns. Old bodies have already lost their
original formatting, so only their normalized text can be copied. Keep the original digest.

After **all** replicas run this version, use an autocommit session against the observer database
with permission to update the tables. Run [the backfill](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/github_observer/migrations/notifications/00059_copy_documents.sql)
once per database, outside Goose and outside a transaction block:

```sql
SET lock_timeout = '250ms';
CALL github_copy_documents();
```

Allow space for the new columns and WAL. The procedure locks and copies at most 500 rows per
transaction, rechecks for missing destinations on each table and leaves committed batches in
place on cancellation or lock timeout. Rerun the call after an interruption or any return to
legacy writers. Check old and new subscriptions, redelivery, expiry and snapshot reads.

**Reader cutover (60–62).** Upgrade only after every writer is on version 59 and the call above
has completed successfully in each environment. The new binary reads and writes only the new
document columns. Migration 60 mirrors writes for replicas still on 59 and enforces the copy
invariants for new rows. Migration 61 validates existing rows without blocking ordinary writes.
If validation finds missing documents, keep the version 59 replicas serving, rerun the copy and
retry startup. Do not roll back to a version before 59.

Migration 62 builds the replacement expiry and matching indexes concurrently. For large databases
the three `CREATE INDEX CONCURRENTLY` statements in
[migration 62](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/github_observer/migrations/notifications/00062_document_indexes.sql) can also be run individually
in autocommit after the copy and before the rollout to keep index builds outside the startup budget.

Verify snapshot reads, redelivery and expiry on the new replicas.

**Document cleanup (63).** Upgrade existing deployments through version 62 first. Once every
writer uses the new columns and rollback to 59 is no longer needed, deploy version 63. It keeps
the stored PR fields, derives subsequent PR and commit projections from `payload_json`, and
removes the copy procedure, mirror triggers and legacy columns in one transaction. Version 62
replicas can continue serving during the rollout. **Do not restart version 59 after cleanup.**
The webhook queries still use `github_legacy_projection` to extract typed fields safely from
documents containing escapes that PostgreSQL text cannot represent.

The CLI reads the Session from `AGENTPLANE_SESSION_ID` or `--session ID`. For an older central
Session whose prompt names `AGENTPLANE_DESTINATION`, pass `--session ID` or open a new Session.
See [CLI credentials and configuration](../docs/agent_cli.md#configuration-and-credentials).
Retry uncertain creations with the original idempotency key.

The service logs JSON to stderr. `request_timeout` (default 15s) bounds backend work.
The TLS listener (`rpc.listen_address`) serves only `grpc.health.v1`.
`rpc.tls` supplies the server certificate and key, and `rpc.auth` configures SPIFFE client trust.
The App reads [subscription diagnostics](../notifications/docs/api.md#session-subscription-diagnostics) from Dispatcher.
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

[Baseline 63](migrations/notifications/00063_baseline.sql) creates a fresh database.
On older installations, complete the original chain through v63 first.
Roll back the service image with the schema in place. Mailbox event keys can outlive the observation tables, so never reset the version sequence.

Before deploying [migration 47](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/github_observer/migrations/notifications/00047_github_revision_key.sql), confirm all
replicas run the image with [migration 46](https://github.com/agentydragon/ducktape/blob/c687ba7c4c3294be82c59c51084d943aafcce025/agentplane/github_observer/migrations/notifications/00046_github_subject_commits.sql)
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

The required `session_dispatcher` setting contains a `target` and optional `request_timeout` (default 15s).
Its `tls` block verifies the server SPIFFE URI (`spiffe://agentplane/session-dispatcher`)
and CA, and presents Notifications' exact service SVID through
`cert_file`, `key_file` and `client_uri`. There is no bearer caller credential, and the Deployment projects no
ServiceAccount token. Set `AGENTPLANE_GITHUB_OBSERVER_DATABASE_URL` through a Secret-backed
environment variable rather than putting the DSN in the ConfigMap.

Roll the application image and its settings ConfigMap together. The settings schema is versioned
with the code.

### Resource quotas

The GitHub Observer settings accept these deployment-configurable defaults:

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

Set both windows under `github`, beside `app` if using the webhook source. Retention
settings also apply when no GitHub App is configured. For example:

```yaml
github:
  retention:
    facts: { duration: 168h }
    raw_bodies: { duration: 6h } # or {indefinite: {}}
```

`retention.facts` defaults to 168 hours and accepts 1 to 87600 hours or `indefinite`. It bounds replay, late
association matching and delivery-ID deduplication, including for active subscriptions.

`retention.raw_bodies` defaults to 72 hours and accepts 0 to 87600 hours or `indefinite`. It cannot exceed fact
retention, and indefinite body retention requires indefinite fact retention. The retired flat
`fact_retention(_hours)`, `raw_body_retention(_hours)` and `retain_{facts,raw_bodies}_indefinitely` keys get the
unknown-key warning and the defaults. Staging uses the three-day default. Zero stores no new raw
body and begins expiring existing bodies on the next maintenance pass. Expiring a body preserves
its receipt position, digest, identity, compact fact and subject links.
Each [maintenance pass](internal/sources/github/publication/fanout/retention.go)
expires up to 1000 bodies without backfilling. Matching skips receipts that predate compact facts. Their `fact`
column contains JSON null. The same body and fact retention settings apply to them.
Fact cleanup skips receipts awaiting [publication](docs/transactions.md#github-receipt-and-publication).
Once published, an expired receipt and its links are eligible for deletion even if a subscription
has yet to match it. Indefinite `retention.facts` disables that cleanup while the body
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
[`next_source_check_at`](../notifications/docs/api.md#current-source-processing-observations). A partial page
continues immediately. A drained subscription goes idle only when it has no repair or retry due.

- Active PR subscriptions keep a [periodic repair deadline](#periodic-pull-request-repair).
- Branch subscriptions selecting `push`, `create` or `delete` schedule the next head check
  `github.app.freshness` after the last successful read. This setting also bounds reuse of
  observations and access checks (default 600 seconds, range 60–3600).
- Branch and fixed-commit CI events still depend on webhooks. See the
  [matching contract](../notifications/docs/api.md#github-webhook-ingestion-and-matching) for catch-up limits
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
The delay comes from `source_failure_retry` (default a fixed 60s), growing with how long the source has failed
with the same kind; a wait the source names itself, such as GitHub's rate-limit reset, replaces it.

The earliest scheduled or lease deadline cannot tell you how many subscriptions await processing.
The [receipt queue](#github-webhook-troubleshooting) measures a separate stage.

The `agentplane_notifications_github_lock_wait_seconds` histogram measures time waiting to acquire the shared
GitHub-state advisory lock, including deadline and canceled attempts. The lock wait and hold histograms
break down time by `operation` and `outcome`. Hold time includes commit or rollback.
The `agentplane_notifications_database_connections_{open,in_use,limit}` gauges and
`agentplane_notifications_database_pool_waits_total` / `agentplane_notifications_database_pool_wait_seconds_total`
counters sample the service's `database/sql` pool. These metrics contain no SQL text, delivery IDs, or repository labels.

### Why work was due

Every write of a subscription's `next_attempt` also writes `due_reason`, and `due_reason_at` with the same
deadline. A deadline moved without them, such as by an older replica during a roll, reads as `unknown`.

- `agentplane_notifications_github_passes_total` counts worker reads by `reason` and `outcome`. Reasons:
  `follow`, `wake`, `catch_up`, `continuation`, `repair`, `budget_deferral`, `lease_deferral`,
  `mergeability_recheck`, `branch_freshness`, `failure_retry`, `unknown`. Outcomes: `delivered`, `empty`,
  `lapsed`, `deferred`, `failed`. Many `empty` passes for one reason is churn; start there.
- `agentplane_notifications_github_delivery_latency_seconds` measures each webhook delivery from a `clock`
  until its mailbox append, by event `family`, for pages that checkpointed. `received` starts at storage.
  `provider_update` starts at the `updated_at` GitHub sent on the event's object, for events that carry one
  within the day before receipt. A page retried after its checkpoint failed measures the retry's append.
- `agentplane_notifications_subscriptions` counts unexpired subscriptions by `provider`, `subject_kind` and the
  stored `pr_state` (`open`, `closed`, `merged`, `unknown` before the first read).
  `agentplane_notifications_expired_subscriptions` counts expired rows still stored. Every replica samples the
  same rows, so take the maximum across replicas.

## Mailbox retries

When the Dispatcher refuses an event append, the worker records a processing error and schedules
a retry. The subscription and the retry log distinguish `MailboxSessionClosed` from `MailboxMissing`.
Other refusals, including unclassified responses from older Dispatchers, remain `MailboxError`.
Transport failures follow the separate unavailable path.

- `agentplane_notifications_mailbox_retries_total` counts committed retry schedules by `provider`
  and `reason` (`session_closed`, `no_mailbox`, or `other`). Sum increases across replicas.
- `agentplane_notifications_mailbox_retry_subscriptions` counts active subscriptions by the last refusal
  reason, including those in backoff. Each replica samples the same database once per export, so take
  the maximum across replicas for each reason.

A closed Session may have reopened since the last attempt. The gauge clears on successful processing
or expiry, and omits samples when the database read fails. The append RPC counter covers
all attempts, including those whose subscription changed before the worker could record a retry.

## GitHub App setup

To enable GitHub ingestion, set `github.app` with its `app_id` and any non-default provider settings in YAML
alongside both Secret-backed environment variables below. Setting the App without its credentials fails
validation. Retention settings alone leave ingestion disabled. The retired flat App settings under `github` (beside
the old `github.app_id`) get the unknown-key warning and leave ingestion disabled.

- `AGENTPLANE_NOTIFICATIONS_GITHUB__PRIVATE_KEY`: PEM App private key.
- `AGENTPLANE_NOTIFICATIONS_GITHUB__WEBHOOK_SECRET`: random webhook signing secret, at least 16 characters.

The private key and webhook secret are read explicitly, validated with the static settings at startup, and never
printed. Remove `github.app` and the Secret references together to disable the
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
[ingestion and matching contract](../notifications/docs/api.md#github-webhook-ingestion-and-matching).

Current PR check-run and commit-status repair use independent installation-token profiles requesting Checks read
and Commit statuses read respectively. These permissions are not added to the ordinary notification-read token
profile. If an installation cannot grant one repair profile, that refresh reports the access error while the other
resource and ordinary webhook processing continue.

See [current source-processing observations](../notifications/docs/api.md#current-source-processing-observations)
and the [agent GitHub guide](../notifications/docs/agents/github.md#follow-github-activity) for review and lifecycle events.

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
`github.app.pr_repair_interval`. The interval defaults to `github.app.freshness` and
must be at least that long. Routine checks stop after merge unless the subscriber sets
`--poll-after-merge`. Webhook delivery and pending retries continue until the subscription expires.
An unmerged closed PR or a merged PR with continued polling uses
`github.app.closed_pr_repair_interval` instead, which defaults to the longer of 1 hour and
`pr_repair_interval`. Its webhooks still apply at once, and a reopen webhook refreshes the PR and
returns it to the open interval. See the [settings schema](config.proto)
for bounds and the [deployment](../../cluster/cdk8s/agentplane/github_observer.py) for staging values.

A default or `--feedback` PR watch adds one paginated conversation read and one inline comment read
per refresh, shared by followers of the same PR and installation. Each list has its own lease,
diagnostics and backoff. The first read starts with the oldest active follower. Subsequent reads
overlap the previous success by one configured repair interval.

**What repair finds.** `agentplane_notifications_github_repair_observations_total` counts the entities each
committed repair read returned: the PR's lifecycle (`pull_request`), `check_run`, `status`,
`pull_request_review`, `issue_comment` and `pull_request_review_comment`. Attributes are `resource`,
`pr_state` (`open`, `closed` including merged, `unknown` before the PR's first read, `none` off a PR) and
`outcome`:

- `unchanged`: stored state already had it, whether a webhook or an earlier read recorded it.
- `first_refresh`: the resource's first successful read, a baseline of what already existed.
- `changed_not_seen_at_poll`: new to stored state while no receipt was queued, so no webhook for it had
  arrived when the read was claimed. GitHub may still deliver it later.
- `changed_receipts_pending`: new to stored state while receipts were still queued; one may carry it.

`agentplane_notifications_github_repair_change_age_seconds` (by `resource`, `pr_state`) records how old each
`changed_not_seen_at_poll` change was by GitHub's own timestamp: a check run's completion or start, a
status's update, a review's submission, a comment version's update. PR lifecycle changes carry none.

To tune `pr_repair_interval` and `closed_pr_repair_interval`, compare `changed_not_seen_at_poll` per
`resource` and `pr_state` with webhook-delivered changes
(`agentplane_notifications_github_receipt_storage_total{outcome="new"}`). Near zero means repair rarely
finds anything a webhook missed and can run less often. Ages of a few seconds are mostly webhooks still in
flight; ages near the interval are changes repair alone delivered.

**Rolling out comment repair.** Deploy the migration 48 writer to every Notification replica before
starting a binary with migration 49. The first release records webhook versions and can deliver
recovered observations. Migration 49 starts existing PR watches at activation, skipping the period
when an older writer could have delivered a comment without recording its version. New watches
start at creation. To stop polling, roll back to the migration 48 writer with the schema in place.

Ordinary and periodic PR reconciliation share `github.app.pr_api_requests_per_hour` and
`github.app.pr_api_request_burst` across replicas per installation. App-authenticated installation
lookups have a separate App budget. Token mints and subsequent pages count against their scope.
An admitted multi-page read can borrow future credit to finish. GitHub's rate-limit reset and
`Retry-After` suspend requests within that scope. A refresh the budget turns away retries after the
budget's next slot plus a jittered delay that grows with its wait so far (`github.app.pr_api_retry`),
so denied refreshes don't all wake for the same slot.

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

`agentplane_notifications_github_pr_api_budget_lag_seconds` is how far the App's furthest budget clock runs
ahead of now: the seconds of requests already queued, 0 when idle. A lag that keeps growing means demand
exceeds `pr_api_requests_per_hour`. Take the maximum across replicas.

Migration 50 adds nullable timestamps to the shared refresh rows. Leave them in place on
rollback. During a mixed roll only upgraded replicas record waits.

During a rolling upgrade, [maintenance](internal/sources/github/maintenance.go) seeds up to 100
idle PR subscriptions per pass at startup and each minute, spreading first deadlines over the
interval. On rollback leave the budget table in place and verify webhook-triggered delivery.
A replica without periodic repair can leave subscriptions idle until an upgraded replica
reschedules them.

### GitHub API transport overrides

The `github.app` settings also own `api_url` (default `https://api.github.com`),
`request_timeout` (default 5s, positive), and `api_version` (default `2022-11-28`).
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

Check the [staging settings](../../cluster/cdk8s/agentplane/github_observer.py) per replica.
Workers (`source_workers`), gRPC and webhooks share the database pool (`database_max_open`,
`database_max_idle`). Under `github.app`, `webhook_concurrency` limits active requests through the
response. Up to `webhook_queue_size` more can wait before a body read. A zero or omitted size
rejects overflow immediately. The wait consumes up to `webhook_queue_wait` of the total
`webhook_timeout` budget.

Under `agentplane_notifications_github_webhook_`, compare `attempts_total` with `accepted_total`
(outcomes `new`, `duplicate`, `ping`) and `failures_total` by reason. Short bursts can fall between
samples of `active` and `waiting`. If a counter's first sample is already positive, an increase
over the window can miss those failures. Check raw values, replica restarts and rejection logs.

- Before body read, `ingress_busy` means no room to wait, `admission_timeout` means the wait or
  request deadline expired, and `admission_cancelled` means the request was cancelled.
- For body reads, distinguish `body_deadline_unavailable`, `body_timeout`, `body_unreadable` and
  `body_too_large`.
- Check `invalid_delivery_id`, `invalid_signature`, `unsupported_event`, `missing_repository` and
  `payload_validation` against the [webhook contract](../notifications/docs/api.md#github-webhook-ingestion-and-matching).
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

The GitHub Observer always queues stored deliveries. Keep `github.app.async_receipts: true` in
the deployment settings while an older image that uses the setting can restart or be restored.
Once every runnable image always queues receipts, remove the setting from deployed files.
After those files roll out, reserve the field number and name in the settings schema.
See [receipt and publication](docs/transactions.md#github-receipt-and-publication).

HTTP 202 confirms durable receipt for non-ping deliveries. Compare `github.ingest` transaction
latency with `github.apply_receipt`. The queue metrics share the prefix
`agentplane_notifications_github_receipt_queue_`.

- Take the maximum of `depth` and of `oldest_seconds` across replicas. Each samples the same
  database. Age measures the receipt at the lowest pending position, the one the worker tries
  next. Both gauges read zero on an empty queue and omit the sample if the query fails.
- Sum rates of `enqueued_total` and `applied_total` across replicas to compare committed
  arrivals and completions. Duplicates and empty polls count toward neither.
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
Redelivering a pending ID only confirms the duplicate. To roll back to the previous
queue-capable image, keep `github.app.async_receipts: true` and the existing database schema.
After the replicas come up, verify that the oldest position advances if work is pending.

### Dispatcher watches

Dispatcher owns subscriptions and checks eligibility at delivery. The GitHub and Action
providers watch assignments and refresh them every ten seconds. The two-minute scheduling lease does not grant delivery authority.

Verify create, list, renew and cancel through the Sessions route. Use `--session` for another
owned Session and the last version as `--after`. Verify the App shows the watch, acceptance
precedes updates, and closing and reopening produces one cancellation summary.

### Provider watch health

The shared watch exports `agentplane_notification_provider_` metrics by `provider`
(`github` or `actions`). Check each replica first:

- `watch_ready` is 1 after the Dispatcher snapshot completes and 0 during startup or
  reconnection. If all replicas stay at 0, check the Dispatcher route. Missing series
  can also mean the worker or metrics pipeline is down. `disconnects_total` includes
  failed connects and normal stream ends; repeated increases indicate churn.
  During a rollout, compare the new replicas' `provider watch ready` logs with the
  retiring replicas' `provider watch ended` logs for the same provider. A shutdown
  can export a final zero before the replacement's first periodic sample arrives.
  A gap between samples alone does not establish a gap in watch coverage. These
  transitions track receipt of a complete snapshot, not completion of every delivery.
- While ready, check `pending` and `oldest_pending_seconds` (sampled at catch-up and
  each lease refresh). Use the maximum across replicas; summing counts watches twice.
  Increasing age with rising `retries_total` points to deferred reconciliation. This
  counter counts reattempts within a connection; a new snapshot resets retry tracking.
- A ready watch with no pending decisions or retries can simply be quiet. For an expected
  Action, compare its event history with `action_provider_progress.through_sequence`.
  `agentplane_actions_subscription_checkpoint_writes_total` counts successful writes,
  including concurrent replicas and terminal exclusions. The histogram
  `agentplane_actions_subscription_delivery_lag_seconds` measures event time through
  checkpoint for delivered receipts, including historical replay. For GitHub, compare
  receipt queue publication latency and applied receipts with mailbox retries above.

### Subscription delivery

Check subscription and mailbox state separately. HTTP acceptance alone cannot confirm that a
runner received the notification or an agent acknowledged it.

Check for unpredicted nonempty pages before narrowing wakeups. In `shadow` mode the prediction
tests subject and revision selection. In `targeted` mode it tests CI event selection and records
`agentplane_notifications_github_event_shadow_pages_total`. Look for
`GitHub shadow routing missed a nonempty page` in the service logs. The `raw` and `generated` counts
distinguish matching deliveries from entries generated by state observations. Independent triggers
can also schedule a read. Shadow and branch totals reset as replicas turn over.
