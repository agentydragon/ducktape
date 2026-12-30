# oci-cache

[Zot](https://zotregistry.dev/) as an **on-demand pull-through cache** for upstream
OCI registries. Two goals: fewer external image pulls from the cluster, and letting
in-cluster consumers (agent dind, etc.) reach one internal endpoint instead of
allowlisting every registry CDN.

## Architecture

| Concern             | Choice                                                                                                                                                                                                                                                                                                                                                                                                                      |
| ------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Registry            | Zot (`ghcr.io/project-zot/zot-linux-amd64`, full image — needs the `sync` extension)                                                                                                                                                                                                                                                                                                                                        |
| Content and indexes | `zot-cache` PVC on `piraeus-hdd-2` (100 GiB, two replicas); Zot uses local BoltDB and filesystem hard links for deduplication. `Recreate` keeps a single writer; Zot runs in `hil-ovh`, where the class permits access to its replicas.                                                                                                                                                                                     |
| Metrics             | Zot Prometheus metrics at `/metrics`, scraped by Alloy into Mimir through the namespace-local `ServiceMonitor`                                                                                                                                                                                                                                                                                                              |
| Internal exposure   | ClusterIP, plain HTTP on `oci-cache.oci-cache.svc:80` (→ Zot container 5000), no auth. This is intentional: dockerd's Docker Hub `--registry-mirror` probe does not attach Docker-config credentials for the mirror host. (Port 80 is for conventional addressing; a port-restricted egress policy must still allow the **backend** port 5000 — Cilium enforces egress on the translated targetPort, not the Service port.) |
| Public exposure     | `https://oci-cache.allegedly.works` routes to the nginx `public-auth-proxy` sidecar on Service port 8080. The sidecar enforces the `puller-credential` htpasswd and then proxies to the unauthenticated in-pod Zot listener.                                                                                                                                                                                                |

Upstreams are addressed **by path prefix** (Zot `sync` `destination`); the endpoint
is plain HTTP on port 80, so clients need an `http://` endpoint / insecure-registry config:

| Upstream          | Pull as                                     |
| ----------------- | ------------------------------------------- |
| `docker.io`       | `oci-cache.oci-cache.svc/docker-hub/<repo>` |
| `ghcr.io`         | `oci-cache.oci-cache.svc/ghcr/<repo>`       |
| `quay.io`         | `oci-cache.oci-cache.svc/quay/<repo>`       |
| `registry.k8s.io` | `oci-cache.oci-cache.svc/k8s/<repo>`        |
| `gcr.io`          | `oci-cache.oci-cache.svc/gcr/<repo>`        |

e.g. `docker.io/library/nginx` → `oci-cache.oci-cache.svc/docker-hub/library/nginx`.

Docker Hub is **also** served at the **root** (`oci-cache.oci-cache.svc/library/nginx`),
so it works with Docker's `--registry-mirror` (which is Hub-only and can't take a path
prefix). Note the root is a catch-all — it's listed last so the prefixed registries match
first.

Because that root endpoint is used by classic dockerd as a Docker Hub mirror, keep Zot's
`http.compat: ["docker2s2"]` setting. Docker Hub's multi-arch indexes can reference child
manifests with media type `application/vnd.docker.distribution.manifest.v2+json`; without
`docker2s2`, Zot rejects those children as `invalid manifest content`, returns a failed
mirror response, and dockerd falls back to `https://registry-1.docker.io/v2/`.

## Consumers

- **haku-gitlab-ci** jobs pull haku-state's `rules_oci` base images from the internal root
  (`http://oci-cache.oci-cache.svc.cluster.local/library/...`, haku-state `MODULE.bazel`), so
  their egress PolicySet (`haku-gitlab-ci-build-fetch`) holds no Docker Hub host. Their
  force-proxy policy allows the **backend** port 5000 (Cilium enforces on targetPort, not the
  Service port).

## Eviction

Time/count-based, **not** a hard byte cap. A cached tag is kept if pulled within the
last 30d (`pulledWithin: 720h`) **or** among the 20 most-recently-pulled per repo;
everything else ages out and `gc` reclaims its blobs from the filesystem. Tune `pulledWithin` /
`mostRecentlyPulledCount` in `config.json` to your storage budget. Never add a
external deletion policy under Zot — deleting blobs out from under the registry
corrupts manifests.

## Node-level pull-through (not yet wired)

The public authenticated endpoint is wired, but node-level pull-through is deliberately
deferred because Talos machine-config changes reboot nodes.

1. **Public credential rotation**. Generate the credential from the devshell and update
   `puller-credential.sops.yaml`; `htpasswd` is mounted into the nginx public-auth
   sidecar, while `config.json` is a Docker config for clients that explicitly pull from
   `oci-cache.allegedly.works`:

   ```bash
   htpasswd -nbBC 10 puller "$(openssl rand -base64 30)"   # -> puller:$2y$10$...
   ```

2. **Talos containerd mirrors** — point node pulls at the endpoint in
   `cluster/terraform/main/infrastructure.tf` (`machine.registries.mirrors`), with
   `machine.registries.config.<host>.auth` for the htpasswd cred. **Keep `skipFallback`
   false** so nodes fall back to the origin registry when the cache is down (avoids a
   pull-time SPOF and the CNI-bootstrap cycle).

3. **Authenticated Docker Hub upstream** (optional, higher rate limits) — add a
   `credentialsFile` to Zot's `sync` config keyed by `registry-1.docker.io` with a Docker
   Hub username + PAT. Anonymous pull-through works without it.

## Verification

Smoke test (use a fresh tag to exercise pull-through):

```bash
kubectl -n oci-cache run probe --rm -it --image=curlimages/curl --restart=Never -- \
  curl -sS http://oci-cache/v2/docker-hub/library/busybox/manifests/latest -I
```

Known cosmetic quirk: `GET /v2/_catalog` lists empty even for cached repos (clients pull by
name, not via the catalog, so pulls are unaffected).
