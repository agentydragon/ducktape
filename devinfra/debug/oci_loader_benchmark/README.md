# Python OCI loader versus `rules_oci` `oci_load` (2026-10-27)

## Decision

Keep the [Python loader's](../../oci/oci.py) digest and daemon-ID check
and per-tag lock. The matched workload saw eight fewer load commands
in 131 PostgreSQL fixture actions. Both arms lost remote inputs. Neither
a full-CI speedup nor a faster tar implementation was established.

## What was compared

Manual base `6d29199a2f24cadf0d08df589d64da6d65c44652`. Python streamed
a Docker tar via `tarfile`, pinned `rules_oci` 2.3.0 via `bsdtar` and mtree.
The [driver](driver.py) also ran `oci_load` under Python's lock and guard.
A hit required the requested manifest digest and the daemon's recorded
image ID to match. A miss rechecked under `flock`, then loaded and
updated the marker. This covers pin changes, pruning and external retags.

Run the manual [targets](BUILD.bazel) with
`bbr test //devinfra/debug/oci_loader_benchmark:compare --nocache_test_results --test_output=all`
and likewise for `:compare_concurrent`. Set `--test_env=FIRST_IMPORTER=python`
to reverse the default first importer. The serial comparison alternated order
over three fresh-tag pairs. Both tests require absent, benchmark-owned tags
and never prune the daemon. Command times include client startup. The
first Python no-ops took 1.149 and 0.872 s, later ones ~0.1 s. The actual
fixture already has a running interpreter.

The two passing comparison invocations are
[Python first](https://app.buildbuddy.io/invocation/881d30c3-41a1-4680-a825-e040eaab1951)
and [rules_oci first](https://app.buildbuddy.io/invocation/4c230353-0560-4a20-991c-b1c2d5f8dbe0).
Their raw BuildBuddy test logs are copied as
[first_python.test.log](first_python.test.log) and
[first_rules.test.log](first_rules.test.log). Both actions
reported Docker 28.1.0 with `overlay2` at `/var/lib/docker`, empty
`DOCKER_HOST`, and `TEST_TMPDIR=/workspace/_tmp/7b00ef401257a97257fb5f26b09367e4`.
The actual benchmark `TestRunner` action platform contained
`workload-isolation-type=firecracker`, `init-dockerd=true`, and
`recycle-runner=true`, with RBE image digest
`sha256:478978590586fa9688ed0b5d8b02c7c8534ed80824b72d27e1c51e9fe53df207`.
The actions ran on different worker IDs and both found the same benchmark tags
absent at start. This proves no observable tag reuse between these two actions;
it does not establish whether arbitrary concurrent test actions share a daemon,
`/tmp`, marker files, or a lock. The outer `bbr` runner configuration alone is
not evidence of the test action's filesystem topology.

| Condition, full command elapsed                      |                        Python first action |                    `oci_load` first action |
| ---------------------------------------------------- | -----------------------------------------: | -----------------------------------------: |
| First observed import, tag absent                    | Python 28.427s; `oci_load` after it 0.755s | `oci_load` 18.591s; Python after it 0.588s |
| Later fresh tags after first import, Python          |                               0.822–0.939s |                               0.384–0.543s |
| Later fresh tags after first import, bare `oci_load` |                               0.663–1.086s |                               0.419–0.495s |
| Repeated warm tag, Python guard                      |                               0.121–0.142s |                               0.100–0.127s |
| Repeated warm tag, bare `oci_load`                   |                               0.585–0.668s |                               0.311–0.393s |
| Repeated warm tag, guarded `oci_load`                |                               0.111–0.122s |                               0.102–0.107s |

A missing tag says nothing about cold layers. Different workers ran the two
first imports. Later fresh-tag times overlapped within each action. Bare
`oci_load` always reloaded. The guarded variant also reloaded a warm tag with
a missing marker, then matched Python on a hit.

These are command times. The first TestRunner spent 51.053 s executing
inside a 105.243 s invocation. Its 118,108 CAS bytes measure neither Docker
tar bytes nor layers unpacked. Client CPU excludes the daemon.

## Fixture and contention boundary

An uncached exact-base `bbr test //util/testing:test_postgres --nocache_test_results`
[passed in 48.9s](https://app.buildbuddy.io/invocation/000ea7f1-1438-49ed-8e2f-6069c41d66ed).
Its uploaded `container_setup.log` recorded Ryuk import 1.1s,
PostgreSQL import 25.7s, and PostgreSQL readiness after container start 6.0s.
The raw phase log is [postgres_container_setup.log](postgres_container_setup.log).
This is one full setup observation; it does not compare the end-to-end fixture
against `oci_load`. The PostgreSQL image had no observed warm guard hit in that
action. The session-scoped fixture normally calls the loader once for each
image per pytest action, so the warm-hit microbenchmark should not be applied
to every PostgreSQL test as a saving.

The August [Docker timeout diagnostic](../../buildbuddy/debug/2026_08_14_docker_test_timeouts.md)
records a plausible concurrent-load herd and a `//haku/console:test_operator_identity`
timeout of 308.8s against a 27.7s alone run. It does not establish that the affected
RBE actions shared a daemon or that image loading caused that timeout. The manual
`:compare_concurrent` target bounds four same-action callers under one daemon;
that tests lock behavior only within that action. Its one passing
[invocation](https://app.buildbuddy.io/invocation/711d2038-d7f7-4192-aa00-da8ee4689754)
first loaded a benchmark-owned PostgreSQL tag in 34.499s, then launched each
four-caller group against a different absent tag with layers already used:

| Four same-action callers | Group wall time | Observed load commands                                                       |
| ------------------------ | --------------: | ---------------------------------------------------------------------------- |
| Python guarded loader    |          5.105s | Python caller logs were empty; source guard/lock enforces one loader per tag |
| Bare `oci_load`          |          4.725s | All four caller logs say `Loaded image`                                      |
| Guarded `oci_load`       |          1.591s | One caller log says `Loaded image`; three are empty                          |

The [raw test log](four_callers.test.log) records command time and client
CPU. Twelve caller logs are attached to the invocation. Order, startup and
daemon warmth confound the two guarded timings.

## Full Bazel CI workload experiment

After the manual comparison, one matched A/B pair ran the normal Bazel CI
workload. This is the `bazel-ci` workload, not all GitHub jobs or a measure of
commit-to-green time. Both arms used `bbr test //... --config=ci --keep_going
--nocache_test_results --test_output=errors`, the usual CI tag filters,
`jobs=50`, RBE, and the remote build/action caches. The fixed query
`tests(//...) except attr("tags", "manual|live_openai_api", tests(//...))`
selected the same 1,545 test labels in each arm; sorted labels had SHA-256
`dfeecac6df86e4faa56ffa6626cb891d489436522039306d17431a973603bc7d`.
The [baseline query](https://app.buildbuddy.io/invocation/095038c0-b184-4c89-9d9a-92a98e05da07)
and [bare-loader query](https://app.buildbuddy.io/invocation/fd333270-9cbf-488b-b8ac-45bf14e66d06)
record the target selection. Test sharding and retries create more TestRunner
actions than target labels.

The baseline checked out research commit
`2de0c87693775f08eae07f46813b9a71968a4729`, with the current Python
guard, lock, and tar importer. The experiment-only
[`codex/oci-ci-bare` commit](https://github.com/agentydragon/ducktape/commit/eedd077070453485f08c7aab7285a2e8b5c9989e)
is its direct child. It supplies the same pinned image layouts through Bazel
runfiles but calls bare `rules_oci` `oci_load` scripts at actual Python loader
call sites, removing the guard and lock. The variant patch SHA-256 is
`73f409a69fee1cd359eaf447533dbd70834184b4e3eb26da06f6b31ef1a0a4bb`.
The old manual benchmark driver is tagged `manual` and excluded; it does not
use the variant's script descriptor. Thus this A/B compares a migration,
including extra `oci_load` graph/runfile inputs, with the existing loader;
it does not isolate the tar backend alone. Analysis requested 8,203 graph
targets in A versus 8,241 in B. Focused builds and uncached PostgreSQL
fixture tests passed on both exact commits before the full runs:
[A build](https://app.buildbuddy.io/invocation/f14cf28a-1fed-459d-9863-ee4a96481a10),
[B build](https://app.buildbuddy.io/invocation/8d0f2c21-8d90-4c3f-81f1-cffac6dfb35c),
[A fixture](https://app.buildbuddy.io/invocation/4585e98c-6b51-488b-9b24-4c27d4535a78),
and [B fixture](https://app.buildbuddy.io/invocation/a292f5b2-422c-4f78-8a67-f4235c11d087).
Their 51.6s and 48.4s fixture durations are single observations, not a
speed estimate.

| Observation                                                      |                                                                     Baseline A |                                                              Bare `oci_load` B |
| ---------------------------------------------------------------- | -----------------------------------------------------------------------------: | -----------------------------------------------------------------------------: |
| Full invocation                                                  | [A](https://app.buildbuddy.io/invocation/f18947d6-4396-46c9-a26d-dc00808d0b3b) | [B](https://app.buildbuddy.io/invocation/db96dc31-d48e-4ba6-812e-97e292c29468) |
| Usable full attempt                                              |                                         A2, terminal but remote-cache-censored |                                       B1, stream closed before terminal result |
| Selected targets                                                 |                                                                          1,545 |                                                                          1,545 |
| Completed TestRunner records / distinct labels before cutoff     |                                                                  2,023 / 1,524 |                                                                  1,994 / 1,525 |
| Bazel elapsed / critical path                                    |                                                           2,206.212s / 647.38s |                                                                    unavailable |
| Bazel test summary                                               |                      1,521 pass, 1 fails to build, 3 fail remotely, 20 skipped |                                                                    unavailable |
| TestRunner worker time / CPU, summed over parallel actions       |                                                              61,886s / 40,791s |                                                              48,408s / 38,478s |
| TestRunner queue / input fetch / execute / output upload, summed |                                                 706 / 15,617 / 36,953 / 3,945s |                                                1,840 / 8,999 / 33,874 / 2,444s |
| Observed PostgreSQL fixture setup logs / labels                  |                                                                      131 / 115 |                                                                      131 / 115 |

The arms shared 1,523 observed labels but differed in action counts, retries,
inputs and cache state. Summed parallel work cannot estimate elapsed savings.
A's critical path was 98.9% a single unrelated VM action (639.94 s).

A1 lost its log stream after ~1,077 targets. A2 ended with
`REMOTE_CACHE_EVICTED` including missing non-OCI binaries. B1 reported lost
inputs and `stream closed with task still claimed`. Automatic retries A3
and B2 were stopped and excluded.

The existing `container_setup.log` phase logs let us measure the same 115
PostgreSQL fixture labels in both arms without adding production timers.
The raw per-action CAS digests are in
[ci_wide_fixture_logs.tsv](ci_wide_fixture_logs.tsv).
A's logs were uploaded as test artifacts. B1's artifact listing was displaced
by the automatic retry; its logs were recovered from each completed
TestRunner's `test.outputs` Tree digest using `bb execution get` and
`bb download`. Each arm contributed 131 setup logs. A recorded 127 Ryuk, 118
PostgreSQL 18, and 9 pgvector load starts; one PostgreSQL 18 load was
interrupted by a test timeout, leaving 117 completions. Four A actions had
neither Ryuk nor database load lines yet reached PostgreSQL startup, consistent
with guard hits. B recorded 131, 122, and 9 completed load commands
respectively, so it issued eight additional load commands. A PostgreSQL 18
completed load duration had median 17.4s (range 4.8–32.9s); B's median was
17.0s (1.1–54.2s). PostgreSQL readiness after container start had median
3.0s in both arms. These are concurrently measured fixture phases, not CI
critical-path savings, and different VM/cache warmth can move their tails.

One skipped action used a worker ID that had run the same test during A1.
Sequential reuse is plausible. Cross-action lock contention requires a
shared daemon and lock filesystem, neither established here.

If the tar builder becomes costly to maintain, compare `oci_load` under
the same guard and lock. Recheck pin changes, pruning and retagging on
owned tags and run an uncached PostgreSQL fixture.
