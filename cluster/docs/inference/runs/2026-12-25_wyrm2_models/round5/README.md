# Incremental agent turns on Wyrm2

Follow-up to the [capacity checks](../round4/README.md). All times UTC.
Keep **Basalt with the three current routes**. Use Muse for everyday
coding, abliterated Qwen4 for frequent large reads and Nano when you
want a second coding model with faster ingestion than Muse. Keep Nano
on both GPUs with its default draft window. The
[published agent runs and time estimates](survey.md) explain why
short decode speed alone can mislead.

| Setup                                                          | Single / four tok/s | 1M read | Add 2K |  Add 8K | Add 16K |
| -------------------------------------------------------------- | ------------------: | ------: | -----: | ------: | ------: |
| [Muse, Basalt](#muse-on-one-5090)                              |           317 / 632 |   661 s | 2.80 s | 11.02 s | 22.25 s |
| [Muse, experimental vLLM](#persistent-caches-for-muse-on-vllm) |           250 / 706 |   340 s | 1.66 s |  5.36 s | 10.66 s |
| [Nano, Basalt](#nano-on-the-deployed-settings)                 |           398 / 688 |   142 s | 1.65 s |  2.27 s |  4.61 s |
| [Qwen4 abliterated, Basalt](#abliterated-qwen4)                |         458 / 1,009 |    24 s | 0.28 s |  0.78 s |  1.48 s |

Rates are medians of three short high-effort coding samples. Times are
single observations to the first nonempty delta on one conversation,
including any reasoning. Muse used low effort for the long reads. Each
addition follows the previous column, with the assistant reply retained.
All four configurations passed the dependent tool chain and all 12 label
checks. The server was already loaded. See the [method](#reproduce) and
[OpenCode workaround](#large-pastes-in-opencode).

For a dedicated Muse worker ingesting large histories, vLLM with a
persistent cache merits a separate deployment trial. The 1M cold read
saved 322 s and both 512K histories stayed warm. For routine model
switching, Basalt started in 28 s versus 79 s for a warm vLLM restart
and generated faster for a single caller. The experiment tested an
isolated patched vLLM server. It did not validate the cluster router or
a production upgrade path with that backend. See the
[two-GPU Muse follow-up](../../../TODO.md#can-muse-use-both-rtx-5090s-to-speed-up-a-single-agent).

## Window plan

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
Each cell is a single observation. Small differences between history
sizes may be noise.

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
and SSD staging during early measurements. The [1M repeat](#final-placement-and-checkpoint-checks) showed a smaller relative gap.

## Abliterated Qwen4

The [deployed split](qabl/launch.txt) returned all 12 labels and passed
the [dependent tool chain](qabl/append.jsonl). It used 458 tok/s single
and 1,009 combined in the short test. For a 1M-token starting history
the entire sequence completed in 26.3 s. The final prompt reached
1,026,873 tokens. Times use the same conventions as the Nano results above.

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

## Muse on one 5090

Both [Basalt](muse/append.jsonl) and [vLLM](warm/append.jsonl) passed the
dependent tool calls and all 12 label checks. Same low effort, log seed,
one GPU and request settings. Compare the complete configurations.
Basalt used the served pack and INT8 KV. The vLLM variant used Meta's
published target and assistant and NVFP4 KV with the sliding-window
exception. The table gives time to first output in seconds, with
elapsed time through the final event in parentheses.

| Backend | Initial tokens |    Initial read |      Add 2K |        Add 8K |       Add 16K |
| ------- | -------------: | --------------: | ----------: | ------------: | ------------: |
| Basalt  |        128,132 |   17.71 (18.03) | 0.49 (0.53) |   1.94 (1.98) |   4.16 (4.20) |
| vLLM    |        128,132 |   14.89 (15.02) | 0.40 (0.47) |   1.38 (1.54) |   2.80 (2.96) |
| Basalt  |        512,037 | 190.08 (190.74) | 1.50 (1.64) |   5.83 (5.98) | 12.01 (12.25) |
| vLLM    |        512,037 | 109.82 (110.15) | 1.06 (1.15) |   3.20 (3.32) |   6.32 (6.43) |
| Basalt  |      1,000,101 | 661.30 (661.80) | 2.80 (4.10) | 11.02 (11.44) | 22.25 (26.97) |
| vLLM    |      1,000,101 | 339.70 (339.95) | 1.66 (1.84) |   5.36 (5.59) | 10.66 (13.33) |

At 1M the four sequential requests took 704.31 s on Basalt and
360.71 s on vLLM. Basalt preserved all but the last token on each
follow-up. The smallest vLLM cache hit on those three follow-ups was
1,000,064 tokens. The reported hits are multiples of 64 tokens. Both servers kept working beyond one million input tokens.
For the final 16K addition the models generated 290 and 219 tokens
respectively, so part of the full-response difference comes from length.
The initial 1M read on vLLM reused 128 tokens.

With [two 512K histories](warm/pair.jsonl) on vLLM, first output came
after 111 and 222 s on simultaneous arrivals. Two concurrent bursts on
the same histories generated 256 tokens per caller each. The four warm
requests started responding in 219–301 ms with over 99.9% prefix reuse,
at 163 then 208 tok/s combined. Both initial labels and the oldest
replay were correct. The bursts measure throughput only. The reported
cache capacity falls short of two full 1M windows. Use
`--effort low --timeout 1050 --trial 571 --sessions 2 --session-words 492000 --concurrent 2`
to repeat this check.

### Same concurrency on Basalt

[One Basalt worker](bpair/pair.jsonl) also retained both 512K prefixes.
The first deltas arrived at 181 and 363 s cold and 638–785 ms warm. The two
bursts measured 183 and 155 tok/s combined. The oldest replay took 448 ms
to start responding. Both loads and that replay returned the right label.
For this workload vLLM improved first output on both cold and warm requests.
The burst rates overlap. Neither worker served the simultaneous cold reads
as quickly as it served a single one.

## Final placement and checkpoint checks

- On [Nano with 8 GiB reserved](n8long/append.jsonl) a 1,000,047-token
  read took 136.03 s to first output, then 1.65 / 2.21 / 4.51 s on
  follow-ups. All four labels passed. The default's 142.11 s read was
  only 6 s slower. Its 398 versus 337 tok/s saves that much time over
  roughly 13K generated tokens at short-prompt rates. Keep the 2 GiB
  reserve for general use.
- [Huihui](huihui/launch.txt) started in 39 s on the same split as
  deployed Qwen4. It passed a [tool round trip](huihui/tools.jsonl)
  and [four label checks](huihui/append.jsonl) ending at 1,026,884
  input tokens. First output took 21.97 s on 1,000,060 tokens and
  0.27 / 0.72 / 1.35 s for additions. At 483 / 1,141 tok/s it beat
  the current edit's 458 / 1,009 medians this round. The deployed
  model [previously reached 540 / 1,138](../README.md), so a durable
  speed advantage is uncertain. [The paired benchmark](survey.md#what-to-test)
  is against stock. Keep Huihui as a candidate for an operator trial.

## Storage and restoration

The guarded window ran 18:38:19–19:40:51 UTC. The recovery timer was
set for 22:08 UTC and disarmed after rollout. Basalt returned to one
ready replica with its original spec and the Flux annotation removed.
Flux reported the serving, LiteLLM, key and staging resources ready.
Both central sampler replicas were ready. The settings and the LiteLLM
model list under the Wyrm2 key contained the same three Basalt routes.

During the window we staged the Meta NVFP4 target and drafter from
Tankshare to `/games` and verified 24 files. All trial weights were
served from NVMe. After shutdown the following directories were left
on Tankshare only, under `/mnt/tankshare/llm-models/` with adjacent
SHA-256 manifests. Each new pack was checked against Hugging Face and
the archived copy before its trial SSD file was removed.

- `wyrm-dec25-muse-nvfp4` (19.30 GB, existing archive)
- `wyrm-dec25-heretic` (19.31 GB, Muse)
- `wyrm-dec25-huihui` (34.37 GB, Qwen4)

The new archives were copied from the separate `/games` device while the Basalt
Muse worker was reading from its own loaded pack on the root device.
The two 512K Basalt concurrency loads ran after the copies finished.
The `/games` filesystem returned to 116 GiB free. Normal serving weights
stayed in place. No further SSD eviction is needed for these routes.

## Large pastes in OpenCode

Keep automatic compaction on for ordinary sessions. For a known-size
one-shot input that [summarizes before its first turn](../round4/README.md#opencode-on-the-restored-router),
the following invocation preserves the full prompt. Check the token
budget first, including history, tools and room for generation. Use it
only for the bounded exchange. Skipping compaction can turn an overrun
into a rejected request.

```sh
OPENCODE_CONFIG_CONTENT='{"compaction":{"auto":false}}' \
  opencode run --standalone --archived --format json \
  --model 'atlas-inference/basalt/oai-chat/qwen4-35b-a3b-abliterated-nvfp4-1m#high' < synthetic-log.txt
```

Use the same override for a near-limit follow-up with `--session`.
The override affects this process. No global config or home profile
changed. The command assumes the new Atlas provider is active. Check
`opencode models --standalone` first. The test used isolated XDG
directories with the evaluated Atlas provider restricted to the three
Basalt routes, all permissions denied and tool use disabled. The
example above only shows the compaction override. The model saw
synthetic data through LiteLLM.

OpenCode 2.5.0 sent 990,546 input tokens in one step and returned all
three labels in order. The follow-up returned the middle label with
990,616 cached tokens and 27 new input tokens. Neither invoked a
tool. See [event summaries](opencode.jsonl). The
[2.6.7 estimator](https://github.com/anomalyco/opencode/blob/v2.6.7/packages/core/src/util/token.ts)
still divides character count by four and the
[compaction code](https://github.com/anomalyco/opencode/blob/v2.6.7/packages/core/src/session/compaction.ts)
still reserves 15% by default. Only 2.5.0 was run.

The final [Muse tool exchange](restored.jsonl) through LiteLLM passed
and left Muse loaded. The live [Agentplane suite](../../../../../../agentplane/system_tests/README.md#running-live)
needs a caller-supplied operator token. No such token or connected
Agentplane Action was available. The deployed sampler and route checks
do not establish end-to-end Agentplane thread behavior.
