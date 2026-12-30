# Git size measurements

**2026-12-25** · [`8ff8c836e9`](https://github.com/agentydragon/ducktape/tree/8ff8c836e93a53ce1fd5e9eeb00a3c77661110d2)
has **215.56 MiB** in 31,608 paths, **189.09 MiB** in 24,263 distinct
blobs. These are uncompressed Git contents. Checkout, packed history and
clone transfer answer different questions. No rewrite proposed.

## Checkout by path

Five largest two-level directories in December. November comparison at
[`7efcea7d9f`](https://github.com/agentydragon/ducktape/tree/7efcea7d9f8b162d783195aa49ab2ddf13868cc6).

| Directory                 | Nov 23 MiB | Dec 25 MiB | Dec paths | Dec distinct MiB |
| ------------------------- | ---------: | ---------: | --------: | ---------------: |
| `props/specimens`         |     105.57 |      83.80 |    15,358 |            61.59 |
| `devinfra/claude`         |      15.72 |      15.68 |       433 |            15.68 |
| `agentplane/system_tests` |      13.78 |      13.49 |       455 |            13.49 |
| `website/static`          |      11.65 |      11.65 |        32 |            11.56 |
| `devinfra/js`             |      19.85 |      10.87 |     3,824 |            10.86 |

`GIT_NO_LAZY_FETCH=1 git ls-tree -rzl <commit>` → sum blob bytes by path,
then once per object ID within each scope. Require sizes for every included
path. Two missing November blobs under `agentplane/environments` fall
outside the comparison. All December paths had sizes.

- `props/specimens` includes frozen source trees. Of its distinct 61.59 MiB,
  57.47 MiB occur **only** there in this tree. Older revisions can still
  reference those blobs. Preserve specimen inputs and provenance.
- [Web environment references](../devinfra/claude/web_env/reference/) occupy
  13.23 MiB. The [Dockerfile](../devinfra/claude/web_env/Dockerfile) still
  needs `environment-manager.gz` and `process_api.gz`.
- The June inventory predates [Augur golden retirement](https://github.com/agentydragon/ducktape/pull/3302),
  [notebook cleanup](https://github.com/agentydragon/ducktape/pull/4613)
  and [inference log consolidation](https://github.com/agentydragon/ducktape/pull/27884).
  `website/notebooks` now holds 0.11 MiB. The old
  `finance/augur/frontend/__screenshots__` and `cluster/docs/inference/runs`
  paths are absent. Frozen copies can still appear elsewhere.

## Historical storage evidence

**2026-11-23** · Partial clone. `git rev-list --objects --missing=print origin/devel`
with lazy fetching disabled reported 31,365 missing objects. Local packed
size (649.76 MiB) and temporary pack garbage (1.58 GiB) cannot establish
remote history growth or reclaimable bytes.

**2026-06-14** · [Original tables, blob IDs and reference scan](https://github.com/agentydragon/ducktape/blob/752fdd415bee5e761d4fb008aec1d0d66827604b/debug/git_history_size.md#historical-analysis-2026-06-14).
`git rev-list --disk-usage --objects --remotes=origin --tags` reported
392.75 MiB reachable, `--all` 393.62 MiB. Local `.git/objects` occupied
479 MiB including 455.22 MiB packed, 21.80 MiB loose. No LFS files observed.

Historical blob costs from `git rev-list --objects --all` paths and
`git cat-file --batch-check` sizes (`objectsize:disk` once per blob).
PNG 150.46 MiB, gzip 106.54 MiB, bundles 35.33 MiB.
Recompressing filtered PNG IDAT streams with zlib level 9 saved an
estimated 1.70 MiB of 18.11 MiB unique PNGs in the June tree. That probe
didn't optimize filters or touch historical versions.

### What the June estimates counted

Count a blob only if **all** paths retaining it disappear in a scenario.
Each row stands alone. Numbers reflect the old pack layout and refs,
before any new delta selection, repack or server-side retention.

| Hypothetical exclusions                                |      Packed |         Raw |
| ------------------------------------------------------ | ----------: | ----------: |
| Evaluation `results.dump`                              |    5.84 MiB |    5.99 MiB |
| Historical `.bundle` files                             |   35.33 MiB |   39.24 MiB |
| Dump and bundles (base)                                |   41.17 MiB |   45.24 MiB |
| Base + superseded web environment binaries             |  126.96 MiB |  133.01 MiB |
| Base + all web environment binaries                    |  147.70 MiB |  153.84 MiB |
| Base + superseded Augur screenshots                    |  136.84 MiB |  152.27 MiB |
| Base + all Augur screenshots                           |  139.87 MiB |  155.45 MiB |
| Base + both superseded sets                            | ≈222.63 MiB | ≈240.04 MiB |
| Base + both full sets, notebooks and cluster eval logs |  257.89 MiB |  316.91 MiB |
| `props/specimens` alone (160.71 MiB checkout then)     |  931.30 KiB |    6.92 MiB |
| `website/notebooks` alone                              |    5.19 MiB |   46.07 MiB |
| `cluster/docs/inference/runs` alone                    |    6.30 MiB |    6.78 MiB |

## Dependencies to check before reconsidering history storage

- Measure a complete fresh mirror. Inventory protected branches, tags,
  PRs, forks and downstream pins. Account for retained objects, caches
  and old links. Compare actual fresh clone sizes separately from checkout.
- [Bazel's self-archive](../devinfra/bazel/artifacts.MODULE.bazel)
  (`specimen_ducktape_2025_09_03_code`) pins
  `4ad33013af27e159863bed92ffcfdb55b388e46c`. Keep the exact archive
  retrievable or validate its replacement, URL, strip prefix and checksum
  against [the specimen](../props/specimens/ducktape/2025-09-03-00/BUILD.bazel).
  Also check Gaffer's Bazel source and patch URLs, Nix lock and CI tool pins.
- Separate executable pins from [Airlock](../airlock/frontend/visual/oauth_consent.fixture.tsx)
  and [Augur](../finance/augur/api/server_test.py) deployment fixtures,
  historical evidence and image tags. Replacing a deployed tag can change
  the workload. Preserve historical identifiers and a mapping where needed.
- Moving future binary updates to LFS or pinned artifacts leaves old
  objects reachable. Verify byte availability in CI, mirrors, source
  archives and Docker builds before switching. Test compressed inputs
  against accidental pointer files.
- Any published rewrite needs separate approval, a merge freeze,
  recoverable original refs, a rehearsal in isolation, tree comparison,
  fresh clone and CI checks, plus coordinated PR and clone recovery.
