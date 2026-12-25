# Incremental agent turns on Wyrm2

Follow-up to the [capacity checks](../round4/README.md). All times UTC.
Keep normal serving on the same three routes after the window.

## Plan

- Measure appending about 2K, 8K and 16K words of synthetic tool-like
  data in successive turns at roughly 128K, 512K and 1M. Preserve each
  previous assistant message. Check prefix reuse and first delta, count
  reasoning in completion tokens and report full reply latency separately.
- Test Nano's existing peer split against shorter MTP windows and another
  placement within 52 GiB. Check available quants. Restrict larger tests
  to promising configurations.
- Restart the patched Muse vLLM image with the compiler cache retained.
  Check a tool round trip and two simultaneous long histories. Compare
  with Basalt on the same synthetic sequence.
- Screen modified Muse and Qwen4 packs for published quality evidence.
  Compare generation time using published output counts where compatible.
  No local benchmark suite.
- Verify the restored router and client behavior. Investigate the
  OpenCode paste limit and use the Agentplane operator path if available.

## Nano on the deployed settings

[Raw measurements](n4/append.jsonl) for one high-effort session per
starting size. These are seconds from request start through the first
nonempty content, reasoning or tool delta. The parenthesized numbers
are seconds through the end of the stream. Each column after the first
appends to the entire conversation on its left.

| Initial tokens |    Initial read |      Add 2K |      Add 8K |     Add 16K |
| -------------: | --------------: | ----------: | ----------: | ----------: |
|        128,046 |   16.70 (17.33) | 1.63 (2.02) | 3.34 (3.63) | 3.50 (3.78) |
|        512,046 |   61.08 (62.02) | 1.49 (1.74) | 1.69 (1.93) | 4.33 (4.56) |
|      1,000,047 | 142.11 (142.90) | 1.65 (2.13) | 2.27 (2.59) | 4.61 (4.85) |

All 12 labels matched, including the last at 1,027,265 input tokens.
Each follow-up reused all but one token of the previous prompt and
completion. The two dependent tool calls and final label also passed.
A single observation per cell can show the cost of repeating a cold
read. Small differences between history sizes may be noise.

## Reproduce

Use the existing [probe](../probe.py) against an isolated server with
alias `trial` on loopback port 18080. For example, from the repo root
with Nano or Qwen4 running, use

```sh
bb run //cluster/docs/inference/runs/2026-12-25_wyrm2_models:probe -- \
  --effort high --timeout 1200 --chain --turns 128000 512000 1000000
```

For Muse add `--muse-words` and use `--effort low`. The harness generates
seeded word lists, gives the model a new label midway through each log and
checks just that label. Only the first list is shortened for Muse. Each
addition is 2,048, 8,192 or 16,384 words of synthetic data in a user
message. Actual token counts vary by tokenizer. This models the volume of
a tool reply. Only the separate two-call chain uses the tool protocol.
After a missing stop or a large cache miss, the probe skips the remaining
additions at that depth. A match on the latest log says little about
recall of older material.

For the short speed samples run `--effort high --speed 1 4` once each with
`--trial 504`, `505` and `506`, in order. Each asks for Python code with a
512-token generation cap. The single rate excludes time through the first
delta. The four-request rate includes it and sums tokens over wall time.
Both count hidden reasoning. Look at all three samples before interpreting
a small difference. The first includes any startup work left after readiness.

## How much drafting helps Nano

The [published coding comparison](survey.md) gives Nano 39K generated
tokens per OpenCode task in one C++ workload. At 398 tok/s that is about
98 s of generation. With drafting off it would take about 159 s.
Short, low-context streams give a scale for the potential savings. They
omit long-prompt work, scheduling, tool execution and any retries.

| Peer mode, 2 GiB reserve               | Single tok/s | Four combined tok/s |
| -------------------------------------- | -----------: | ------------------: |
| [Default FP8, window 4](n4/launch.txt) |          398 |                 688 |
| [FP8, window 3](n3/launch.txt)         |          389 |                 727 |
| [FP8, window 2](n2/launch.txt)         |          336 |                 725 |
| [FP8, drafting off](n0/launch.txt)     |          245 |                 559 |
| [INT8, window 4](nint8/launch.txt)     |          368 |                 702 |

Medians of three trials. Window 4 means one anchor plus up to three
drafts. Compared with no drafting, the default gained 63% for one
request and 23% for four together. Window 3 is worth keeping in mind
for concurrent users. Its four-way samples ranged from 699 to 745 tok/s
and the default's from 658 to 703. Keep the default given that overlap
and the single-user result.

## Nano placement

| Layout                                            | Single tok/s | Four combined tok/s | Initial 128K, s | Add 2K / 8K / 16K, s |
| ------------------------------------------------- | -----------: | ------------------: | --------------: | -------------------: |
| [GPU 1, GPU 0 reserves 2 GiB](n4/append.jsonl)    |          398 |                 688 |           16.70 |   1.63 / 3.34 / 3.50 |
| [GPU 1, GPU 0 reserves 8 GiB](n8192/append.jsonl) |          337 |                 647 |           11.73 |   1.38 / 2.78 / 2.85 |
| [GPU 1 alone](nsolo/append.jsonl)                 |           91 |                 185 |           10.13 |   1.21 / 2.61 / 2.76 |

Times are through first output. In both peer cases the runtime reported
that peer transfers crossed host memory. GPU 0 held 27.5 and 21.6 GiB
respectively. With GPU 1 alone, host RAM held 34.8 GiB of weights.
The single GPU spent much longer generating despite the faster read.
Its three single rates spanned 84–145 tok/s. All three placements
returned the correct labels. The 2 GiB run overlapped image preparation
and SSD staging during early measurements. Check the longer history before
attributing all of the first difference to placement.

## Abliterated Qwen4

The [deployed split](qabl/launch.txt) returned all 12 labels and passed
the [dependent tool chain](qabl/append.jsonl). It used 458 tok/s single
and 1,009 combined in the short test. For a 1M-token starting history
the entire sequence completed in 26.3 s. The final prompt reached
1,026,873 tokens. The labels in the table use the same conventions as
the Nano results above.

| Initial tokens |  Initial read |      Add 2K |      Add 8K |     Add 16K |
| -------------: | ------------: | ----------: | ----------: | ----------: |
|        128,059 |   2.83 (2.90) | 0.16 (0.19) | 0.47 (0.52) | 0.88 (0.90) |
|        512,059 | 10.34 (10.68) | 0.21 (0.36) | 0.60 (0.65) | 1.21 (1.32) |
|      1,000,060 | 23.57 (23.62) | 0.28 (0.30) | 0.78 (0.81) | 1.48 (1.55) |

## Modified checkpoints

[L3Digital's NVFP4 Muse Heretic](survey.md#what-to-test) loaded in
[28 seconds](heretic/launch.txt) and measured 280 / 623 tok/s on one
GPU. A [high-effort tool call and response](heretic/tools.jsonl)
and [low-effort log sequence](heretic/append.jsonl) passed.
The 128,132-token read took 17.66 s to first delta. Adding 2K, 8K and
16K took 0.49, 1.95 and 4.15 s. The largest verified input for this
edit was 156,033 tokens. A 1M launch flag alone gives no evidence of
recall at that length.

## Persistent caches for Muse on vLLM

Same [patched vLLM recipe](../round4/README.md), Meta NVFP4 target and
DFlash2 assistant on NVMe, GPU 1. Start with an empty Docker volume,
mount it at `/root/.cache` and start the second container from the same
image with the volume intact. Both were limited to 52 GiB host memory
and 8 GiB shared memory. Poll for the served alias every four seconds.

| Observation                                | [Empty volume](cold/launch.txt) | [Reused volume](warm/launch.txt) |
| ------------------------------------------ | ------------------------------: | -------------------------------: |
| Start to ready                             |                           260 s |                             79 s |
| Target + draft weight loading              |                         10.29 s |                           2.98 s |
| Engine initialization                      |                        182.68 s |                          35.41 s |
| Reported compilation within initialization |                         39.25 s |                           0.29 s |
| CUDA graph capture                         |                            74 s |                              2 s |
| Cache after first tool exchange, KiB       |                         263,988 |                          416,452 |
| Reported token capacity                    |                       1,884,815 |                        1,886,177 |

The warm engine logged direct loads of compiled code for both the backbone
and DFlash head. The OS file cache warmed too. Count the 181 s difference
as a repeated-start result. The table includes nested phases, so the
times cannot be summed. Both [cold](cold/tools.jsonl) and
[warm](warm/tools.jsonl) workers completed the tool round trip. The
[warm worker](warm/append.jsonl) also made two dependent calls and used
the second result correctly. It measured 250 / 706 tok/s at high effort.

At 512,037 tokens the first delta took 109.82 s. The next three took
1.06 / 3.20 / 6.32 s with cached prefixes of 512,000 / 514,240 / 522,816
tokens. All four labels matched.
