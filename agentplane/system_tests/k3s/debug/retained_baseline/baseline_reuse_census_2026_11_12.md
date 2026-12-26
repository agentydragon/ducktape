# K3s baseline reuse in CI

[Tracking issue #16027](https://github.com/agentydragon/ducktape/issues/16027)
asks which cold starts were avoidable. Neither sample isolates a bad
recycling key or measures a fleet hit rate. Keep cleanup and compatibility
checks intact. [Selected trial pairs](k3s_persistence.md) use different
selection criteria.

## November 12 · selected PR heads

[Per-action JSON](baseline_reuse_census_2026_11_12.json) · latest 12 green
single-attempt production-backend heads in the latency cohort, ordered by
first workflow (22:27:48–23:54:04 UTC). Of 36 target opportunities, 18
were absent, three in one unavailable invocation and three cached.
Cached artifacts describe their original action.

| Suite       | Cold | Warm | Fresh outcomes |
| ----------- | ---: | ---: | -------------: |
| VM          |    2 |    1 |              3 |
| Pod         |    1 |    2 |              3 |
| MCP Actions |    3 |    3 |              6 |

12 fresh outcomes across 15 physical attempts. All 12 reported completed
cleanup and distinct namespace, PostgreSQL Pod and root Secret UIDs.
Two VM and two non-VM fingerprint families. One fingerprint appeared
both cold and warm. These artifacts lack the rebuild decision.

## November 13–17 · devel after instrumentation

[Supplement](https://github.com/agentydragon/ducktape/issues/16027#issuecomment-6941991828) ·
[`baseline_followup` data](https://github.com/agentydragon/ducktape/blob/a045a2418929c8225e71576ee7180d9da91cd500/reliability/evidence.json).
UTC `[Nov 13 03:27:02, Nov 17 07:00:00)`, three full UTC days.
573 invocations × four targets. Exclude 1,547 cached runs, 364 absent
targets and one build without test summary.

- 380 fresh result events → 48 cold, 166 warm, 166 unknown. Traces
  available for 155, identity artifacts for 161, both for 102.
  385 distinct physical execution IDs. Two results lacked a matching
  producer. Never infer cold from missing evidence.
- 23 clean-marker fingerprint mismatches. All 13 matched to earlier
  inputs had changed fingerprinted files. The necessity of each rebuild
  remains unproven. Another 11 cold observations lacked a reason span.
- 14 missing markers. [Recovered VM metadata](../../../debug/vm_boot_stalls/vm_runtime_connection_2026_11_17.md#retained-baseline-provider-boundary)
  points to fresh runners. It cannot explain provider selection.

## Remaining evidence

For the proposed seven complete UTC days and ≥50 fresh results, separate
PR and devel cohorts. Exclude cache hits, deduplicate physical IDs and
retain failures, cancellations and missing artifacts. Group by backend,
worker, recycling key, runtime fingerprint and [open reason](../../README.md#diagnosing-cold-starts).
Preserve paired input manifests, cleanup refusals and invalidations.
Resolve stable-key misses with provider evidence before expanding retention.
