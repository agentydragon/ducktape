# Test hosted K3s snapshot reuse

**Draft. Requires explicit owner approval of this plan and trial.** No deployment, implementation rollout, change to existing CI families, manual invalidation, VM/KVM test or provider message. The earlier CI latency goal stays paused.

Can the [default save policy](../../docs/service_reuse.md#current-configuration-and-the-save-policy-change) seed one isolated Pod family, reuse a healthy K3s baseline and suppress another save? [Preflight observations](../../debug/2026_11_03_snapshot_policy.md) show why restoring a VM alone is insufficient.

## Approval scope

- Use the [commands](commands.md) at the frozen [#14133](https://github.com/agentydragon/ducktape/pull/14133) merge. A changed input needs renewed review. Wait for enclosing checks to pass. The [temporary patch](trial.patch) changes only the recycling-family prefix and `test.retry=false`. Keep save policy unset, `newest`, fingerprints, resource estimates, caching and lifecycle-error invalidation within the experimental family.
- At most **two sequential full Pod-suite submissions**, each requesting 4 compute units and 50 GB scratch plus the normal 8-unit outer runner, prerequisites and lint actions. This bounds submissions only. Stop on failure, unexpected physical retry, unsafe reuse or unknown outcome. On disconnect inspect the saved invocation ID. Never resubmit to get a warm result.
- Require all fourteen cases, both harness paths, exclusive storage case, existing concurrency, fresh fixtures and complete cleanup including loop-device release. Record effective requests, key, fingerprint, baseline and fixture identities, transitions, receipts and save decisions. Separate setup, imports, cases, cleanup, action wall time, CPU and queue time.

## Run order

1. **Seed.** Expect cold setup. Explain any existing attachment. Review cleanup and the clean persistence receipt before continuing.
2. **Consumer.** Submit identical inputs once within the effective refresh interval. Require warm attachment, matching fingerprint and baseline identity, fresh fixture identities and no remote-save intent. Use task and snapshot lineage to distinguish local reuse from remote publication. Stop after the pair.

## Decisions

- **Warm, save suppressed.** Keep the architecture. For a cold consumer, distinguish missing publication from a key, ref, resource, fingerprint, cleanliness or health mismatch. Unobserved publication plus a cold consumer is inconclusive.
- **Unsafe reuse.** Stop. A separately reviewed fallback can remove persistence and remote eligibility for fresh setup/teardown. Keep `always` off, validation and coverage intact, and healthy families available.
- **Cost.** Obtain the alert signal, operating budget, publication counts and transfer counters ([unsent questions](provider-questions.md)). Compare fixed natural-traffic windows by source version, outer runner and inner family. Deduplicate physical execution IDs. Include retries, cancellations, pending work, failures, cold/warm/unknown receipts, new-family churn, workload volume and required-check waits. Require at least twenty green heads for all-gate mean/p90.
- **If over budget.** Test an explicit interval or local-first reads separately. Concurrent writes need a supported throttle or explicit publication ownership. A versioned publisher needs enforceable read-only consumers. `snapshot-key-override` can also select a write key. Keep runtime checks when considering less frequent helper-driven rebuilds.
- **Separate approval.** Consider naturally aged reuse first, then the frozen source's hosted non-KVM VM family. Retain three fresh guests, supervision/OOM checks, journals, console poweroff and loop release. Preserve OAuth coverage and manual/live exclusions. New pools or boot services need their own [deployment review](../../docs/deployment_options.md).
