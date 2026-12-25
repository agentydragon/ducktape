# Choosing models and runtimes

For private coding and agent workloads, first compare published results on
the same benchmark and harness. Then measure whether the exact local build
fits and delivers a useful response in time. Choose from the
[Wyrm2](../wyrm2/README.md) or [Rugged](../rugged/README.md) measurements.

## Coding evidence

[Meta and Mistral's published comparisons](../wyrm2/runs/2026_12_25_models/candidates.md#evidence-for-the-daily-models)
report Terminal-Bench 4.1 scores of 34.9 for Muse, 32.8 for Nano and 21.2 for
stock Qwen4. Quantization, reasoning effort and the agent harness can change
the outcome. The abliterated Qwen4 pack has local serving results only.
We have no local comparison of how ablation affects coding or refusal rates.

- [Laptop candidates and independent evaluations](../rugged/runs/2026_12_23_coding/README.md#2046--published-coding-evidence)
- [Alternative engines and newer checkpoints](../wyrm2/runs/2026_12_25_models/round4/survey.md)
- [Generated tokens per task and time estimates](../wyrm2/runs/2026_12_25_models/round5/survey.md)
- [Earlier analysis of reasoning in coding agents](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/reasoning_vs_agentic_coding.md)

## Capacity and latency

Separate GPU weight placement from KV capacity. A server can admit more
requests than it can keep fully resident. On Wyrm2 [Nano restored histories
from host memory](../wyrm2/runs/2026_12_25_models/round4/README.md#nano-can-resume-two-1m-conversations-with-host-memory).
On Rugged, [offloading fewer layers](../rugged/runs/2026_12_23_coding/README.md#04360440--matched-qwen4-layer-placement)
slowed warm Qwen4 turns. Compare prompt depth, cache hits, host pressure and
time to a visible answer alongside decode speed.

The [earlier KV precision survey](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/kv_cache_quantization.md),
[backend matrix](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/backend_comparison.md) and [historical plots](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/model_comparison)
record the versions and assumptions of those comparisons. Use the dated
runs above for measured behavior on these two hosts.
