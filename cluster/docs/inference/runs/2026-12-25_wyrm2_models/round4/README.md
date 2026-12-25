# Wyrm2 follow-up on the three 1M routes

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
