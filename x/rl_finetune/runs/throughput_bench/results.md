# Wordle GRPO throughput bench (Qwen3-1.7B, 2× RTX 5090)

[Benchmark driver](../../bench.py), 2× RTX 5090 (32 GB each), vLLM on GPU 0,
trainer on GPU 1 except colocate. LoRA rank 16 on q/k/v/o/gate/up/down_proj.
Batch × accumulation = 64.

The driver reports `raw_compl/s` as Trainer samples/s × generations.
`ss_compl/s` uses 64 × generations divided by mean step time after the first
step. These are derived rates. The baseline includes warmup and lacks step
timings. Ratios against it mix timing methods.

## Run 1 — 10 steps, one change at a time

| probe         | what changed                                                                 | runtime_s | raw_compl/s | vs baseline |
| ------------- | ---------------------------------------------------------------------------- | --------- | ----------- | ----------- |
| baseline      | (May baseline: bs=1, grad_accum=64, num_gen=8, grad_ckpt=on, max_compl=1024) | 774       | **6.62**    | 1.00×       |
| num_gen_16    | num_generations 8 → 16                                                       | 778       | **13.15**   | 1.99×       |
| no_grad_ckpt  | gradient_checkpointing on → off                                              | 576       | 8.88        | **1.34×**   |
| max_compl_512 | max_completion_length 1024 → 512                                             | 720       | 7.11        | 1.07×       |
| colocate      | server → colocate (single GPU, vLLM at 0.3 mem util)                         | 757       | 6.77        | 1.02×       |

Doubling generations barely changed runtime. Mean rollouts of 170–200 tokens
rarely hit 1024. Colocation was close to server throughput despite the
smaller KV allocation (9.6 vs 28.8 GB).

## Run 2 — 5 steps with per-step timings

| probe          | what changed                        | ss_step_s | ss_compl/s | vs baseline raw   |
| -------------- | ----------------------------------- | --------- | ---------- | ----------------- |
| prefix_caching | vLLM `--enable_prefix_caching=True` | 96.2      | 5.32       | **0.80× (hurts)** |
| bs2_ga32       | bs=2, grad_accum=32                 | 45.9      | 11.15      | 1.69×             |
| bs4_ga16       | bs=4, grad_accum=16                 | 35.4      | 14.45      | 2.19×             |
| **bs8_ga8**    | bs=8, grad_accum=8                  | **24.2**  | **21.15**  | **3.20×**         |
| bs16_ga4       | bs=16, grad_accum=4                 | OOM       | OOM        | OOM               |

Batch 16 exhausted memory both in-process and in a subprocess (~29 GB used,
~5.8 GB requested). Prefix caching was slower with this short prompt.
The sweep did not isolate the cause.

## Run 3 — 5 steps, 16 generations, checkpointing off

Batch 8 with accumulation 8 ran ~50 MB short at 31.31/31.36 GB.

| probe      | config                                 | ss_step_s | ss_compl/s | vs baseline raw |
| ---------- | -------------------------------------- | --------- | ---------- | --------------- |
| **all_on** | bs=4, ga=16, num_gen=16, grad_ckpt=off | **16.1**  | **63.65**  | **9.62×**       |

Fastest step 9.8 s. **Batch 4 failed on longer runs** around step five at
31.3/31.4 GB despite Liger and `expandable_segments:True`.
[Trainer defaults](../../wordle_train.py) switched to batch 2, accumulation 32,
16 generations, Liger on and gradient checkpointing off.
The [original 7× estimate](https://github.com/agentydragon/ducktape/commit/10b83406452)
is unsupported by the recorded extrapolation. Even assuming independent
effects, 11.15 × 2 × 1.34 / 6.62 ≈ 4.5×. The
[640-step sample](../wordle_2026_05_03/notes.md) recorded ~36 s/step and
31.8/32 GB on the trainer. [Remaining comparisons](../../TODO.md#training-and-throughput).
