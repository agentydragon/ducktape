# Wyrm2 follow-up on the three 1M routes

See also the [updated model and runtime survey](survey.md).

This is the fourth window on December 25. [Earlier measurements](../README.md)
cover the model picker, single histories and stock Qwen4. Times are UTC.

## Plan and decision criteria

- Test the client path with synthetic data. Check tool execution and reuse
  after a long input. Record the actual input length and any client limits.
- Run the deployed abliterated Qwen4 settings with four independent 1M
  histories. Check two warm bursts, replay the oldest and replace a history.
  Compare with [stock Qwen4](../README.md#four-qwen-histories-and-a-replacement).
- Fill the gaps in [Nano capacity](../README.md#nano-with-a-larger-context).
  Test three 512K histories and two 1M histories. Stop escalating after
  a cache miss or memory pressure.
- Test Muse with a worker per card at longer context. Compare with the
  existing split and replica measurements. Investigate effort on retrieval.
- Review new local models and runtimes alongside the trials. Prioritize
  candidates that could materially change capacity or latency on two 5090s.
  Use published coding evaluations for quality.

Use the [same probe](../probe.py) on loopback. Count a warm burst only
if every stream reuses over 99% of its prompt and generates 256 tokens.
Report exact retrieval separately. Measure the first streamed delta
(including reasoning), aggregate decode over the burst, GPU headroom and
cgroup peak. Check the backing device for every pack. Use SSD for disk reads.

Pause only an idle Basalt deployment. Arm a recovery timer before scaling
down and reserve the end of the four-hour window for restoration. Stop for
desktop pressure, OOM or repeated cache misses. Verify the deployment,
Flux and client routes after restoration.

## Four million-token histories on abliterated Qwen4

**Four steady histories worked. A replacement disturbed a second
history.** The [tool exchange](qabl/tools.jsonl), four exact label
checks and oldest replay passed. Basalt 0.11.0 used the deployed
[split, MTP and RAM n-gram settings](qabl/launch.txt) on the abliterated
pack. The server was ready in 41 s. Both runs used trial 25, four slots,
the same synthetic inputs and no explicit session IDs.

| Check                                              | [Abliterated](qabl/four.jsonl) | [Stock, earlier router run](../round2/router/qwen.jsonl) |
| -------------------------------------------------- | ------------------------------ | -------------------------------------------------------- |
| Cold first deltas, seconds                         | 22.1 / 44.5 / 66.7 / 88.9      | 22.4 / 45.3 / 68.3 / 90.7                                |
| Three bursts, total tok/s including waiting        | 720 / 512 / 502                | 734 / 470 / 476                                          |
| Oldest replay, time to first delta                 | 214 ms                         | 230 ms                                                   |
| Returning histories after replacement, prefix hits | 2 of 3                         | 1 of 3                                                   |
| Returning first deltas, seconds                    | 21.3 / 21.5 / 45.1             | 21 / 44 / 67                                             |

All twelve warm requests retained over 99.98% of input. The first
delta took 314–943 ms. A fresh fifth history started one second before
the other three resumed. One returning job reprocessed its entire prompt,
and the burst fell to 16.8 tok/s. One run per pack cannot establish
a difference in their eviction policies. [GPU headroom](qabl/memory.csv)
stayed above 2 GiB on each board. The [server](qabl/observed18080.jsonl)
reported 10,240 of 10,240 expert slots and no preemption.

    python3 ../probe.py --trial 25 --sessions 4 --concurrent 3 --mixed --timeout 1050

## Operational log

- 17:23 UTC. Basalt idle, zero queued. Saved the deployment, armed a
  210-minute restore timer and paused reconciliation for that deployment.
  All three active packs are on NVMe. Only loopback listeners for trials.
- The installed OpenCode profile on Wyrm2 still lists stock Qwen4 alone
  for Basalt. OpenCode 2.5.0 in standalone mode lists all three routes
  using the evaluated Wyrm2 Nix configuration from devel at `0a476d3290d`.
  This test leaves the installed profile unchanged.
