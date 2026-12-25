# Muse with equal GPU shares on Wyrm2

**Prefer a replica per GPU for concurrent Muse agents.** Both GPUs held
substantial weights in the split, but each request still traversed the
two sets of layers in sequence. Two replicas processed independent reads
at the same time. Four agents each reading 112K tokens waited up to
28.7 s on replicas versus 57.5 s on the equal split.

## Placement

We ran [Basalt 0.11.0](half/launch.txt) with the same NVFP4 pack, DFlash 2,
INT8 KV, GPU order, 1,792 MiB reserve and four slots as the
[automatic split](../round2/musesplit/config). The only change was
`--gpu-share 50,50`. The host memory limit stayed at 52 GiB.
The pack was on the root NVMe device and the API was ready after 23 s.

[Basalt's placement log](half/placement.txt) confirmed equal shares.
GPU 0 held layers 0–21, the embedding and the output head. GPU 1 held
layers 22–51. That put 8.7 and 7.6 GiB of weights on the two cards,
compared with 16.1 and 0.3 GiB under automatic placement. Equal shares
produced a **22/30 layer split**. The reported 5.29M KV positions are
a startup estimate. This run did not test four million-token histories.

## Matched short and 112K requests

We repeated the [earlier split and replica trials](../README.md#muse-with-one-worker-per-gpu)
at low effort. Two replicas means one full copy per card and two slots
per worker. Clients chose the same port for each turn of a conversation.
Cold time is the longest wait for a first nonempty delta among simultaneous arrivals.
The throughput columns show two bursts of 256 generated tokens per caller
on the same warm histories. All rates are aggregate tokens per second.

| Histories                 | Cold auto | Cold 50/50 | Cold replicas | Warm auto | Warm 50/50 | Warm replicas |
| ------------------------- | --------: | ---------: | ------------: | --------: | ---------: | ------------: |
| [1 × 112K](half/m1.jsonl) |    14.5 s |     14.4 s |        13.9 s | 262 / 249 |  200 / 241 |     215 / 237 |
| [2 × 112K](half/m2.jsonl) |    29.0 s |     28.7 s |        14.3 s | 361 / 381 |  345 / 392 |     597 / 369 |
| [4 × 112K](half/m4.jsonl) |    58.1 s |     57.5 s |        28.7 s | 429 / 420 |  381 / 468 |     532 / 596 |

The [tool call and answer](half/tools.jsonl), all seven initial lookups
and all three replays passed. Every warm burst reused over 99% of each
prompt. The [short four-caller burst](half/short.jsonl) reached 707 tok/s
versus 764 automatic and 1,152 with replicas. These are individual runs,
so the small gap between the two splits on cold reads is inconclusive.

## High-effort coding requests

The [same three short trials](../round5/README.md#reproduce) gave the
following median rates on Basalt. Single-stream decode excludes time to
first delta. Four-stream throughput includes it. Both count reasoning.

| Layout                                           | One stream (tok/s) | Four streams total (tok/s) |
| ------------------------------------------------ | -----------------: | -------------------------: |
| [One 5090](../round5/README.md#muse-on-one-5090) |                317 |                        632 |
| [50/50](half/launch.txt)                         |                234 |                        626 |

Single-stream rates on the split were [234](half/short504.jsonl),
[261](half/short505.jsonl) and [206](half/short506.jsonl) tok/s.
All three fell below the one-card range of 293–330 tok/s. The four-stream
medians were within 1%. The one-card baseline used the default reserve
and ran in an earlier window. Neither test measured tensor parallelism.

## One million tokens and three follow-ups

We repeated the [one-card test](../round5/muse/append.jsonl) at low
effort. Each turn retained the previous replies and added a synthetic
log. Times are seconds to the first nonempty delta, including reasoning.
Column headings for additions count words.

| Basalt layout               | 1,000,101 tokens | Add 2,048 | Add 8,192 | Add 16,384 |
| --------------------------- | ---------------: | --------: | --------: | ---------: |
| One 5090                    |           661.30 |      2.80 |     11.02 |      22.25 |
| [50/50](half/million.jsonl) |           652.28 |      3.09 |     10.96 |      21.98 |

The split saved 9 s (1.4%) on a single cold read. That small difference
does not establish a repeatable speedup. All four latest-log labels
matched through 1,028,000 input tokens. Each follow-up reused all but
one token of the previous prompt and completion. This checks cache reuse
and simple retrieval. It leaves reasoning over the full history untested.

[Minimum free VRAM](half/memory.csv) across all split trials was 16,459
and 17,786 MiB. The container peaked at 7.2 GiB of host memory.
The split has room to test more long histories. This run provides no
evidence that distributing the layers speeds up a single coding agent.

## Production verification

Basalt was paused at 19:55:43 and ready again at 20:10:33 UTC.
The original Deployment spec matched after restoration, Flux was ready,
and both Agentplane sampler replicas were available. The sampler settings,
Basalt and LiteLLM listed the same three routes. Muse was loaded and
passed a [tool round trip through LiteLLM](restored.jsonl). The trial
container was removed and the recovery timer was inactive.

## Reproduce

Run the [probe](../../../../tools/probe/probe.py) against the [launch configuration](half/launch.txt)
with `--timeout 1050`. Use these arguments in order.

- Low effort with `--tools --speed 1`, then `--trial 14 --speed 2 4`.
- Low effort with `--sessions N --session-words 107500 --concurrent 2`.
  Use 1, 2 and 4 sessions with trials 131, 132 and 134 respectively.
- High effort with `--speed 1 4` and trials 504, 505 and 506.
- Low effort with `--muse-words --turns 1000000`.
