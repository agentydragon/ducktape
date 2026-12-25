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
