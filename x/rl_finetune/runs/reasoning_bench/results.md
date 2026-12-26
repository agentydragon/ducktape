# Thinking probes, 2026-05-04–05

Qwen3-1.7B, 2× RTX 5090 (32 GB each), vLLM on GPU 0 and GRPO on GPU 1.
One optimizer step per [probe](../../bench.py), batch 1, accumulation 64,
eight generations, gradient checkpointing on. All four exited 0.
[Launch and artifacts](../../README.md#benchmarks).

| Probe               | Date  | Rollout / context | vLLM reservation | Wall / trainer (s) | Samples/s | vLLM ready / peak (MiB)    | Trainer peak (MiB) |
| ------------------- | ----- | ----------------- | ---------------- | ------------------ | --------- | -------------------------- | ------------------ |
| `think_1024_safe`   | May 4 | 1024 / 4096       | default          | 153 / 106          | 0.602     | ~30.8 GiB reported / 30940 | 11200              |
| `think_1024_mem075` | May 4 | 1024 / 4096       | 0.75             | 185 / 147          | 0.434     | 25990 / 27399              | 11200              |
| `think_4096_mem075` | May 5 | 4096 / 8192       | 0.75             | 500 / 420          | 0.152     | 26147 / 27522              | 17136              |
| `think_8192_mem075` | May 5 | 8192 / 16384      | 0.75             | 801 / 742          | 0.086     | 26032 / 27375              | 29814              |

The old ~30.8 GiB ready estimate exceeds the recorded 30940 MiB peak if
interpreted literally. Compare measured peaks. Lowering the reservation saved
3541 MiB at 1024. A single step cannot isolate the cause of the slower run.

| Rollout      | Tokens mean / max | Mean terminated length | Clipped | Tool calls | Mean terminal reward | Unique valid guesses | Invalid word / length |
| ------------ | ----------------- | ---------------------- | ------- | ---------- | -------------------- | -------------------- | --------------------- |
| 1024 default | 999.8 / —         | —                      | 98.4%   | 0.953      | 0                    | 0.922                | —                     |
| 1024 at 0.75 | 1001.4 / —        | —                      | 95.3%   | 0.906      | 0                    | 0.859                | —                     |
| 4096         | 3732 / 4071       | 2619                   | 78.1%   | 2.141      | 0.000                | 1.641                | 0.469 / 0.016         |
| 8192         | 5634 / 8125       | 5235                   | 14.1%   | 4.891      | 0.013                | 3.047                | 1.328 / 0.281         |

The [training launch](../reasoning_train_2026_05_05/notes.md) used 8192/16384.
It cut clipping at the cost of trainer memory and time. Invalid and repeated
guesses remained common.

## Transcript check

Counts from `/tmp/wordle_grpo_output/completions/completions_00001.parquet`
for each May 5 probe.

| Rollout | 1 response | 2   | 3   | 4   | 5   | 6   |
| ------- | ---------- | --- | --- | --- | --- | --- |
| 4096    | 28         | 13  | 15  | 4   | 2   | 2   |
| 8192    | 4          | 1   | 6   | 8   | 13  | 32  |

At 8192 exactly half the transcripts had six response tags. Model-generated
tags can inflate counts. Use [environment metrics](../../wordle_env.py) for
valid guesses and wins.
