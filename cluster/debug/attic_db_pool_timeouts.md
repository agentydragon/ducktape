# Attic database pool timeouts

Investigation of `attic-next` connection-pool timeouts observed on 2026-12-19.
The cause remains unconfirmed.

## Evidence

From 07:00 UTC, the pod logged `Failed to acquire connection from pool:
Connection pool timed out` and returned 500s after 30 seconds. Counts were 10
lines from 07:00, 78 from 08:00, and 18 in the first 25 minutes of 09:00;
there were none from 03:09 to 07:00.

Attic exposes no pool settings in its `[database]` config. The server calls
`Database::connect(&url)` with defaults of 10 connections and a 30-second
acquire timeout. PostgreSQL allows 100 connections; 11 were in use at the
check.

A 1 Hz `pg_stat_activity` sample at 09:30 showed 10 mostly idle connections,
at most 2 active, and no transaction older than 2 seconds. It did not capture
a timeout burst.

## Working hypothesis

`server/src/api/v1/upload_path.rs` appears to keep a chunked upload in one
transaction. A few large NARs (up to 89,000 chunks) finishing together could
hold all 10 connections. This has not been observed during a burst.

## Next evidence

- Sample `pg_stat_activity` during a CI-heavy window and align waiters with
  timeout timestamps. Establish which operations hold the pool before scaling.
- Attic's Tower tracing logs full URIs, including arbitrary query strings;
  don't enable it without a sanitized route-level alternative.

## Options after diagnosis

- If API requests saturate the pool, Attic is stateless now that chunks are in
  S3. Its `api-server`, `garbage-collector`, and `db-migrations` modes could
  run separately. The current `attic-next` is one `monolithic` replica with
  `Recreate`; the rotator and bootstrap Job exec into `deploy/attic-next`.
  Preserve one GC owner and run migrations as a Job before changing this
  topology.
- A different cache is a separate choice. Requirements recorded in the
  2026-12-19 survey: presigned-URL redirects, chunk dedup (1.3 TB of NARs in
  44 GB), per-cache tokens and signing keys, and CI push concurrency.
- The deployed image was `latest`, digest `18574aba…`; `main` was 48 commits
  ahead as of 2026-12-19. Read the SeaORM 2.0 migration for pool behavior
  before assuming an update helps. A newer server may migrate `attic_s3`
  irreversibly.
