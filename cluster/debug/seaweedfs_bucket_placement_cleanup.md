# SeaweedFS Bucket placement rules after deletion

## Observed behavior

On 2026-12-19, deleting a placement-pinned `Bucket` left its filer
`fs.configure` path rule present 70 seconds later. It was removed manually.
Clearing `spec.placement` on a live `Bucket` also left the rule.

The deployed operator was 1.0.46. Upstream `master` at chart 1.0.50 had the
same gap: `handleDeletion` called `DeleteBucket` but did not remove the filer
path rule. A GitHub search on 2026-12-25 found no matching upstream issue or
PR.

The wrapper in `cluster/cdk8s/providers/seaweedfs/bucket.py` maps placement
directly to the operator's `BucketSpec`; the operator turns it into a filer
rule for `/buckets/<name>/`.

## Safe handling

- When retiring a placement-pinned bucket, remove its rule in `weed shell`:
  `fs.configure -locationPrefix=/buckets/<name>/ -delete -apply`.
- Do not add explicit placement to every existing `Bucket` until checking how
  a new path rule affects data already written.
- File an upstream issue if the behavior is still present when taking this
  work up; recheck current versions and search results first.

## Attic SSD placement evidence

Issue [#26402](https://github.com/agentydragon/ducktape/issues/26402) is still
open. A throwaway bucket on 2026-12-19 confirmed that
`placement.diskType: ssd` sends new filer writes to SSD volume servers. This
did not test existing-object migration or cutover safety.
