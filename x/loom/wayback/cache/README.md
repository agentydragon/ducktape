# Wayback cache

The parked Wayback cache is a write-through Internet Archive cache for Loom's
archive-backed evals. Its Flux Kustomization is suspended; its replay bucket was
emptied and deleted. The source and deployment manifests remain under
<../cache/> and <../deploy/> for a future revival.

The service supports Availability, CDX, and replay paths. Input pods serve
cached records and enqueue misses; filler pods fetch and persist them. The
<../proxy/README.md> enforces the agent's `WAYBACK_AS_OF` policy and emits
evidence manifests.

Replay identity is capture timestamp, modifier, and canonical original URL.
Postgres owns replay records, Availability/CDX metadata, and fill queue rows;
replay bodies are stored by content hash in S3. A metadata row must not commit
before its blob exists; an S3 write followed by a failed database commit can
leave an orphan blob. Oversize replay bodies are classified as `body_too_large`
rather than retried as transient failures.

Filler pods claim queue rows and perform Internet Archive egress. Postgres
deduplicates cold misses and uses `LISTEN/NOTIFY` to wake fillers and waiters.
Runtime settings are mounted as YAML; database and S3 credentials and the
optional bearer token are env-backed.

Availability, CDX, and replay have separate adaptive in-flight limiters per pod,
so throttling one node's egress IP need not stop other nodes. When the input
pod stops waiting for a fill it returns `503` with `Retry-After: 30`. The filler
schedules its own retries independently. Replay errors carrying
`Memento-Datetime` are historical content. Some stored errors still trigger a
retry (see <PLAN.md#reliability-after-revival>). Metrics distinguish input
fill waits, limiter waits, acquisition failures and upstream status.

**Gotcha:** Cold CDX misses have saturated the endpoint limiter and exhausted the
queue budget even when Availability and replay records were already present.
Investigate queue waits and upstream timeouts separately before raising filler
concurrency. Internet Archive API details are in <../../docs/archive_org_apis.md>.

## Publish the image for revival

The [Flux Kustomization](../deploy/flux-kustomization.yaml) is suspended
and outside the active bundle. The archived package still points at the
[retired Forgejo registry](../../../../TODO.md#forgejo-leftovers).
Keep it parked during preparation.

1. From the reviewed `devel` revision, authenticate to the
   [GitLab image registry](../../../../cluster/docs/container-images.md#gitlab-hosted-images)
   with package write access. Build and publish one image for both processes.

   ```bash
   bbr test //x/loom/wayback/cache:wayback_cache_test
   bb run //x/loom/wayback/cache:load
   cache_tag="devel-$(date -u +%Y%m%d%H%M%S)-$(git rev-parse --short=7 HEAD)"
   cache_image="registry-gitlab.allegedly.works/agentydragon/ducktape/wayback-archive:$cache_tag"
   docker tag wayback-cache:latest "$cache_image"
   docker push "$cache_image"
   ```

2. Allow pull-secret reflection into `wayback-cache` per the registry guide.
   Pin that image and select the GitLab pull Secret in both the
   [input](../deploy/deployment.yaml) and [filler](../deploy/filler-deployment.yaml)
   Deployments. Drop the obsolete `forgejo-images` dependency and the
   [Forgejo ExternalSecret](../deploy/forgejo-images-creds-eso.yaml) from the
   [package](../deploy/kustomization.yaml).
3. Restore the database, [bucket](../deploy/bucket.yaml) and S3 identity
   with the package. The former bucket was deleted. Check the remaining
   Flux dependencies, restore the Kustomization to the active bundle and
   clear its suspension only for a deliberate revival. Verify image pulls
   and storage access for both Deployments.
