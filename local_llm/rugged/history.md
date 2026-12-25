# Rugged · October baselines

[Current profiles](README.md) · [Original investigation](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/rugged_local_llm.md) · [Run directories](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs)

- [Coding and OpenCode trials](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-10-13_rugged_coding) used 20 frozen HumanEval+ tasks with three draws each. Augmented tests passed on 39/60 NPU Qwen2.5-Coder 1.5B generations on battery, 54/60 Qwen3 4B and 58/60 Gemma 4 E4B on AC. See [frozen inputs](../tools/eval/fixtures/) and [protocol](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/rugged_local_llm.md#completed-coding-cohorts). The models and power sources differ.
- [Long-context checks](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-10-14_rugged_long_context) include the memory sampler, kernel logs and raw results. The Gemma E2B smoke reached 124,005 input tokens and took 496 s to start. It recalled only one of three labels.
- [NPU diagnostics](runtimes/openvino.md) isolated missing compiler libraries. [Raw OpenVINO logs](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-10-13_rugged_npu_openvino) and the [LiteRT trial](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-10-13_rugged_litert) preserve the commands.
- [Original speed screen](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-10-13_rugged_model_speed) · [Speed vs published index](../tools/rugged_plot/intelligence_speed.svg) · [Plot source](../tools/rugged_plot/plot.py)

## Repeated speed probes

The [battery run](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-10-13_rugged_repeated_speed) uses three varied-prefix
prompts at each size, 32,768 total context, and 256 generated tokens. The short
prompts contain roughly 474–513 tokens; long prompts roughly 3565–3738, depending
on tokenizer. Values below are medians; parentheses give observed decode ranges.
Native Ollama counters supply prefill and decode rates. Total request duration
includes both and is not time to first token.

| Model             | Short prefill tok/s | Short decode tok/s | Long prefill tok/s | Long decode tok/s | Long request seconds |
| ----------------- | ------------------: | -----------------: | -----------------: | ----------------: | -------------------: |
| Qwen3 4B Instruct |               514.3 |   17.1 (15.9–22.1) |              215.5 |   10.5 (7.6–10.8) |                 47.3 |
| Gemma 4 E4B       |               319.0 |   27.4 (20.2–28.2) |              139.8 |  25.1 (18.2–25.9) |                 36.0 |
| Qwen2.5-Coder 7B  |               354.0 |   14.4 (11.6–14.9) |              254.0 |  13.7 (10.1–14.2) |                 34.5 |
| Qwen3 8B          |               114.4 |      5.3 (5.2–5.9) |               79.1 |     4.6 (4.1–6.0) |                108.2 |

Gemma 4 E2B QAT completed only one short battery sample before the phase ended
(12.0 decode tokens/s); it is excluded from the repeated table. The explicitly
contended initial Qwen batch is also excluded. The raw summary includes all
completed samples and their denominators.

The [AC rerun](https://github.com/agentydragon/ducktape/tree/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-10-14_rugged_ac_speed) completed all five models with
the same protocol, three repetitions per cell:

| Model             | Short prefill tok/s | Short decode tok/s | Long prefill tok/s | Long decode tok/s | Long request seconds |
| ----------------- | ------------------: | -----------------: | -----------------: | ----------------: | -------------------: |
| Qwen3 4B Instruct |               612.6 |    11.9 (9.4–14.1) |              289.6 |     8.4 (8.1–9.8) |                 50.7 |
| Gemma 4 E4B       |               305.6 |   14.0 (11.1–15.7) |              137.8 |  13.4 (12.5–14.2) |                 47.4 |
| Qwen2.5-Coder 7B  |               339.1 |      5.4 (5.2–5.4) |              279.4 |     4.9 (4.7–5.2) |                 70.1 |
| Qwen3 8B          |               252.0 |      4.7 (4.3–4.8) |              248.3 |   12.2 (5.3–12.6) |                 38.7 |
| Gemma 4 E2B QAT   |               581.5 |   34.0 (33.2–34.4) |              293.9 |  27.5 (25.4–28.0) |                 22.2 |

AC is not a controlled treatment here: workload conditions changed over the
serial sweep. Monitoring captured swap-in around 20 MB/s, substantial I/O wait,
and a 95°C CPU-package snapshot. GPU GT0 was observed at its 2000 MHz maximum;
these observations do not establish the cause of each slowdown. In particular,
Qwen3 8B's later long-prompt decode exceeded its earlier short-prompt decode.
Keep power phases separate and treat cross-model throughput rankings as
provisional working-host observations.

Ollama reported resident accelerator allocations of 7.03 GiB for Qwen3 4B,
6.13 GiB for Coder 7B, and 9.15 GiB for Qwen3 8B. Its Gemma allocation reporting
is inconsistent with the weights. These are neither peak physical-memory
measurements nor directly comparable to the NPU process RSS; they do not support
a cross-backend memory Pareto claim.
