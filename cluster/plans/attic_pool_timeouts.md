# Attic pool timeouts

`attic-next` returns 500s when no connection in its 10-connection database pool
frees up within 30 seconds. Evidence and mechanism:
[Attic pool investigation](../debug/attic_db_pool_timeouts.md). Deployment:
[Nix binary cache](../docs/nix_cache.md).

Requirements from the 2026-12-19 survey ([#26675](https://github.com/agentydragon/ducktape/pull/26675)):
presigned-URL downloads, chunk dedup (1.3 TB of NARs in 44 GB; SeaweedFS has no
dedup of its own), per-cache tokens and signing keys, concurrent CI pushes. The
`attic` bucket quota is 100Gi.

## In progress: Attic with upstream #376

[zhaofengli/attic#376](https://github.com/zhaofengli/attic/pull/376) (open)
releases each chunk's hold inside its upload task, under the 10-permit
semaphore, instead of in a detached task when the upload returns.

1. Build `attic-server` from the pinned nixpkgs (upstream `7a19204df10d`,
   2026-07-06) with the #376 diff as a Nix patch. Publish it through the
   [Nix image roster](../../devinfra/ci/nix_images.json). The diff applies
   cleanly there.
2. Once devel has published it, pin its digest in
   [`attic.py`](../cdk8s/nix_cache/attic.py) in place of `18574aba…`. Pin by
   hand, not through image automation: a new server can run one-way migrations.

Rollout: the deployed binary's newest migration is
`m20230112_000006_add_nar_completeness_hint`. The new server adds two indexes
and `m20260624_000001_remove_chunk_recovery`, which drops
`chunkref.{chunk_hash,compression}` and `nar.completeness_hint` with no `down`.
The old image reads those columns, so it cannot run on the migrated database,
and `attic-db` has no backups. Rollback after step 2: drop the patch (same
schema), or start a fresh `attic_s3` and re-run the bootstrap Job (cached
chunks lost).

Acceptance: pushes that overlap a large, mostly deduplicated NAR log no pool
timeouts. The 2027-01-02 07:08 UTC case was the ~1.6 GiB
`agentplane-environment-vm.tar.gz` alongside three other pushes.

Drop the patch once upstream merges #376 or an equivalent.

## Fallbacks if #376 is not enough

- **Bigger pool.** Upstream [#311](https://github.com/zhaofengli/attic/pull/311)
  (open) or the `matteo-pacini/atticus` fork's `[database] max-connections`.
  More connections only shorten the queue behind a release burst. The fork is a
  second upstream to follow.
- **Split modes.** Stateless `api-server` replicas, one `garbage-collector`,
  `db-migrations` as a Job. Each replica adds 10 connections: three use 30 of
  PostgreSQL's 100. A burst still starves requests on its own replica. The
  rotator and bootstrap Job `exec` into `deploy/attic-next`, so they need a
  stable target.
- **Move to [niks3](https://github.com/Mic92/niks3).** Clients upload NARs
  straight to presigned S3 URLs. Postgres tracks store paths and references
  for GC. It has OIDC for CI, `push --stdin` and a post-build-hook uploader.
  Costs:
  - No chunk dedup: whole NARs, zstd-compressed. Expect far more than today's
    44 GB, even with GC.
  - No multi-cache server seen: likely one instance each for `main`, `gaffer`
    and `public`.
  - Rewrite the Attic Crossplane provider, the JWT rotator, the host
    substituter modules, the CI actions, `nix_images.py` and gaffer-private's CI.

## Not pursued

- CI push retries: Rai closed [#28788](https://github.com/agentydragon/ducktape/pull/28788) on 2026-12-30.
- Hosted caches (Cachix, FlakeHub Cache, Garnix): closures would leave the cluster.
- harmonia, nix-serve-ng: serve one host's store, with no push API.
- `nix copy --to s3://` with no server: no GC.
- ncps: a pull-through proxy, not a push target.
