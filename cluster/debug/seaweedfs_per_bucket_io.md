# SeaweedFS per-bucket volume-server I/O

## Measurement gap

SeaweedFS has no per-collection I/O counters on volume servers. The existing
`volume-io` dashboard attributes I/O by volume replica and PVC; its S3 bucket
panels show logical traffic without a node or disk.

On 2026-12-19, live Mimir and upstream `weed/stats/metrics.go` on `master`
showed:

- `SeaweedFS_volumeServer_request_total` labels `code` and `type`;
  `handler_total` and `request_seconds_*` have only `type`.
- Volume-server `collection` labels exist on volume counts, read-only counts,
  total disk size, and vacuuming dropped needles, not on I/O counters.
- S3 `bucket` labels do not identify a volume server or disk.

Repository search on 2026-12-25 found dashboard consumers for
`SeaweedFS_s3_request_total` and `SeaweedFS_s3_bucket_traffic_*`, but none for
the volume-server request counters. A forensic script also names
`SeaweedFS_volumeServer_request_seconds`.

GitHub issue/PR searches on 2026-12-25 found no matching per-collection or
per-bucket metrics proposal in `chrislusf/seaweedfs`.

## Proposed additive metrics

The cluster pins `chrislusf/seaweedfs:4.59`
(`cluster/cdk8s/seaweedfs/cluster.py`). Re-read the exact tag and current
upstream conventions before implementation.

Add these counters next to `VolumeServerRequestCounter` in
`weed/stats/metrics.go`; keep existing metric names and label sets unchanged:

- `collection_requests_total{collection,type}` for `GET`, `PUT`, `POST`, and
  `DELETE`.
- `collection_bytes_total{collection,direction}` for needle-data bytes read
  or written, not wire bytes.

Resolve collections at the handlers that already hold the volume:

- Read: `GetOrHeadHandler` in `volume_server_handlers_read.go`; count bytes
  through `onReadSizeFn`. Resolve regular volumes with `GetVolume` and EC
  volumes with `FindEcVolume`. Skip proxy and redirect branches.
- Write: `PostHandler` in `volume_server_handlers_write.go`; count stored
  data after a successful write.
- Delete: `DeleteHandler`; count the request only.
- An unknown volume's collection label and replicated-write semantics need
  maintainer agreement. Each peer currently receives its own normal write
  request; do not add a replication label without accepting its cardinality.

Do not add `collection` to existing request counters or histograms: dashboards
and alerts consume their label sets, and a histogram multiplies series.

## Work and acceptance

- Open an upstream issue with the evidence and proposal before the PR.
- Follow `weed/server` test conventions. Test read, write, and delete across
  two collections, including EC and a volume not held by the server where
  fixtures allow.
- Measure overhead before and after; collection lookup takes the store lock
  per request. Include results and state what the counters do not measure:
  physical IOPS, page cache, vacuum, or index writes.
- After upgrade, confirm the new series on all six volume servers and every
  collection. Add node/bucket request and byte estimates to the `volume-io`
  dashboard; label them estimates because logical counters do not split page
  cache or vacuum I/O. Only then remove the interim dashboard note and the
  S3 panels' `not disk I/O` caveat where replaced.
