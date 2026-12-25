# Wyrm2 model trials, 2026-12-25

See [the sixth window](round6/README.md) for Muse with explicit 50/50 GPU shares.

See [the fifth window](round5/README.md) for incremental agent turns and runtime tuning.

See [the fourth window](round4/README.md) for follow-up capacity and client checks.

We paused Basalt at 11:58 and restored it at 13:38
on 0.11.0 with the original flags. After the serving change rolled out, we
paused it again at 14:28 and restored the four-model router at 16:01:52.
See [production verification](#production-verification). A third pause
ran from 16:24 to 16:51 for [one million tokens on Muse and Nano](#one-million-tokens-on-muse-and-nano).
Times are UTC.

## Recommendation

For four private coding agents with long histories, choose the deployed
[abliterated Qwen4](round4/README.md#four-million-token-histories-on-abliterated-qwen4).
Both it and stock Qwen4 sustained four concurrent 1M histories. Replacing
a history can trigger expensive cache misses on either pack. Use MTP with the [20/20 layer split](#qwen4-with-an-equal-layer-split).
Basalt’s automatic split incurred a host restore at four million-token histories.
The new placement kept all four on GPU and cut the slowest cached first
delta from 1.034 s to 88 ms. The configuration shipped in
[the serving PR](https://github.com/agentydragon/ducktape/pull/27758).

For shorter coding jobs, use **Muse Glimmer** with
[one worker per GPU](#muse-with-one-worker-per-gpu). Use low effort for short retrieval answers.
**Mistral 5 Nano in peer mode** took 138 seconds to ingest a million
tokens, compared with 666 seconds for Muse. Both passed the follow-up
from cache.
[Neutrino-2](#neutrino-2) saves checkpoint storage but its million-token
reads took minutes, even on these GPUs.

The [second run](#follow-up-on-the-deployed-router) confirmed four
simultaneous Qwen agents at 1M, with a risk of expensive prefix misses
when a new agent joins. Keep MTP for that use. For 112K sessions,
[split DFlash2](#qwen-session-ids-and-drafters) improved both warm
bursts. Pooling was faster with stable IDs but stalled at 1M.
[Abliterated Qwen4](#smaller-abliterated-option) passed a 986K read
and is the smaller modified checkpoint in [the deployed roster](https://github.com/agentydragon/ducktape/pull/27781).

### First run

| Configuration               | Single tok/s | Four total tok/s | Successful long input | First delta |
| --------------------------- | -----------: | ---------------: | --------------------: | ----------: |
| Qwen4 20/20                 |          486 |            1,142 |                4 × 1M |     23–94 s |
| Neutrino-2 one slot per GPU |          177 |                — |                2 × 1M |   395–400 s |
| Inkling 2 Mini one GPU      |          366 |              757 |                  133K |      11.4 s |
| Muse split FP16             |          269 |              602 |       128K low effort |      17.8 s |
| Nano peer                   |          379 |              732 |                  123K |      11.6 s |
| Nano tensor                 |          483 |              495 |                   31K |       3.1 s |
| Nano abliterated peer       |          350 |              735 |                   31K |       3.2 s |

Speeds come from short coding prompts, separate from retrieval. The
long-input column shows what passed. Treat these as lower bounds on
accepted length. Input sizes differ. Every row passed the tool exchange.
In the first run only Qwen went through Kubernetes and LiteLLM.
The alternatives ran in loopback-only Docker containers on Wyrm2. See [method](#method) below and the [December 25 candidate and runtime review](candidates.md).

## Follow-up on the deployed router

At 14:28 UTC [#27758](https://github.com/agentydragon/ducktape/pull/27758)
had rolled out. The Qwen tool exchange passed directly and through LiteLLM.
Paused the idle Basalt Deployment only and armed recovery for 17:58 UTC.
The [same router config](round2/models.json) ran on loopback in a 52 GiB
container with 4 concurrent slots and one loaded model. Read-only config
prevents Basalt from persisting lifetime totals. Live metrics still work.

### Sequential model switches

The [router](round2/router/config) took 52 s from container launch to Qwen
startup readiness. On each switch, we sent a tool request to the new alias
and [checked status](round2/router/status.jsonl) after the answer. Only the
requested checkpoint was loaded. The cold times below include queueing,
unloading, loading and the first tool call up to the first streamed delta.
All calls and answers passed. The measured long retrievals and cached replays
also passed on all three alternatives at the served effort.

| From → to                                        | Cold first output | Retrieval input | Retrieval first output | Cached replay |
| ------------------------------------------------ | ----------------: | --------------: | ---------------------: | ------------: |
| [Qwen → Muse](round2/router/1.jsonl)             |            26.6 s |         111,991 |                14.34 s |        107 ms |
| [Muse → Nano](round2/router/2.jsonl)             |            23.7 s |         112,046 |                10.22 s |        103 ms |
| [Nano → abliterated Nano](round2/router/3.jsonl) |           516.1 s |          24,046 |                 2.80 s |         82 ms |
| [Abliterated Nano → Qwen](round2/router/0.jsonl) |            29.6 s |               — |                      — |             — |

[Peak cgroup use](round2/router/memory.csv) was 47.9 GiB. GPU 0 retained at
least 2,003 MiB for the desktop. Only 656 MiB remained at the tightest
sample on GPU 1. The abliterated Nano pack is on the cache volume.
A scratch download and repository checks overlapped its load. This is one
contended cold start. Allow for minutes on the first request, during which
the single router is occupied. The other two packs are on faster storage.
The check used localhost, so it does not test all proxy timeouts.

### Four Qwen histories and a replacement

[Run log](round2/router/qwen.jsonl). Four independent reads of 1,000,055 to 1,000,056 tokens
passed. First deltas arrived in 22.4, 45.3, 68.3 and 90.7 s. Each of three
bursts branched off those four histories with new 256-token coding continuations.
All twelve kept at least 99.98% of the prompt. Total throughput including
queueing was **734, 470 and 476 tok/s**. The oldest history still answered
correctly in 230 ms to first delta.

Then we retired the history we had just replayed and sent a fresh 1M prompt.
One second later the other three histories submitted work. The new read took
22 s to first output. The three returning agents waited **21, 44 and 67 s**.
Only the first kept its prefix. The other two processed a million tokens
each again. That makes four a demonstrated steady batch, with a significant
latency risk during turnover. This tests five distinct prefixes over time,
at most four simultaneous requests. A cache miss can happen without a
scheduler preemption.

    bb run //local_llm/tools/probe -- --model qwen4-35b-a3b-nvfp4-1m --trial 25 --timeout 520 \
        --tools --speed 1 4 --sessions 4 --concurrent 3 --mixed

### Qwen placement and turnover

Each run started with four independent 1M reads. Next came three warm
bursts, a replay, and a new cold history with three returning agents.
The new request went to the worker whose oldest history we had just
replayed. We did not tell the server which cache entry to evict. Times
below are to the first streamed delta, including reasoning. Throughput
includes prefill and queueing. Each burst branches from the original
retrieval answer and generates 256 tokens per agent.

| Setup                                              | 4th cold | Warm aggregate tok/s | Returning prefix hits | Returning first deltas |
| -------------------------------------------------- | -------: | -------------------: | --------------------: | ---------------------: |
| [Deployed split](round2/router/qwen.jsonl)         |   90.7 s |      734 / 470 / 476 |                   1/3 |   21.1 / 44.2 / 67.3 s |
| [Five slots](round2/qfive/qwen.jsonl)              |   89.4 s |      753 / 491 / 527 |                   2/3 |   28.9 / 28.9 / 52.3 s |
| [10 GiB host cache](round2/qpark/qwen.jsonl)       |   96.4 s |        701 / 98 / 98 |                   2/3 |   25.2 / 29.8 / 54.9 s |
| [Independent replicas](round2/qpairmtp/qwen.jsonl) |   80.9 s |        106 / 65 / 39 |                   2/3 |     1.2 / 1.4 / 76.6 s |

[Five slots](round2/qfive/config) also set a 1,792 MiB reserve.
During turnover the engine parked 7.29 GiB on the host and GPU expert
slots [fell](round2/qfive/observed18080.jsonl) from 10,240 to 6,956.
One returning agent still had to repeat the read. We did not run five
simultaneous decodes.

[Independent workers](round2/qpairmtp/config) used 26 GiB each and MTP.
We pinned each conversation to one port. Direct n-gram reads from
`/games` avoided two 10.7 GiB RAM tables. Atlas backs this device with
[NVMe](#storage-for-repeats) despite the guest's rotational flag.
A scratch checksum overlapped this run. At
[112K](round2/qpairmtp/med.jsonl) four agents got 677 and 452 tok/s
combined. At 1M the two workers retained as few as 7,369 and 6,567
expert slots each. Even when prefix hits were perfect, the three bursts
slowed down. The two agents on the other GPU resumed quickly during
turnover. The one sharing the new read fared worse than on the split.
The experiment changes placement and I/O together.

The [10 GiB conversation cache](round2/qpark/config) recovered one
more returning prefix than the baseline. The [engine](round2/qpark/observed18080.jsonl)
reported a 543 ms restore of 1,000,051 tokens. One other prefix was still
lost. Even before turnover, starting the second and third bursts took
9.0–9.4 s despite four cache hits in each. The container's 8 MiB locked
memory limit prevented pinning the large snapshots. These results apply
to pageable host memory. Keep this option off for the tested workload.

### Built-in pool

[Basalt's own pool](round2/qpool/config) used DFlash2 and two slots per
GPU. Engine logs confirmed GPU 1 created a 10.73 GiB shared n-gram table
and GPU 0 attached without a second read. Both workers fit within one
52 GiB cgroup ([49.0 GiB peak](round2/qpool/memory.csv)). The status
endpoint reported loaded after 37 s while the second worker was still
loading. The first [tool request](round2/qpool/basic.jsonl) waited another
13.4 s to the first streamed delta.

One short stream generated 637 tok/s. Four together delivered 1,669 tok/s.
With no session header, four [112K reads](round2/qpool/med.jsonl) all
answered correctly in 2.9–5.8 s to first output. Only two of the four
returning agents hit their prefixes. That burst fell to 277 tok/s total.
We stopped before 1M on this configuration.

### Muse with one worker per GPU

The [default split](round2/musesplit/config) placed 16.1 GiB on GPU 0 and
0.3 GiB on GPU 1. [Two workers](round2/musepair/config) each had a 26 GiB
host limit and two slots. We assigned each conversation to one port for
the whole run. Both setups used INT8 KV, low effort, a 1,792 MiB VRAM
reserve and a 1,048,576-token server ceiling. The alias at the time used
one card and a 131,072-token ceiling. The [three-model router](#three-model-router)
initially used one card at 1M. The [production pool](https://github.com/agentydragon/ducktape/pull/27871)
now has two slots per card. For a 22/30 layer split with substantial weights
on each card, see the [equal-share comparison](round6/README.md).
See also the [two-worker 1M test](round4/README.md#two-1m-muse-histories-on-separate-workers).

| Layout                                  | Histories | Cold first delta | Warm first delta | Warm total tok/s |
| --------------------------------------- | --------- | ---------------: | ---------------: | ---------------: |
| [Split](round2/musesplit/m1.jsonl)      | 1 × 112K  |           14.5 s |       100–106 ms |        262 / 249 |
| [Split](round2/musesplit/m2.jsonl)      | 2 × 112K  |           29.0 s |       186–215 ms |        361 / 381 |
| [Split](round2/musesplit/m4.jsonl)      | 4 × 112K  |      14.5–58.1 s |       363–406 ms |        429 / 420 |
| [Pair](round2/musepair/m1.jsonl)        | 1 × 112K  |           13.9 s |       111–131 ms |        215 / 237 |
| [Pair](round2/musepair/m2.jsonl)        | 2 × 112K  |      14.0–14.3 s |        99–128 ms |        597 / 369 |
| [Pair](round2/musepair/m4.jsonl)        | 4 × 112K  |      14.0–28.7 s |       110–251 ms |        532 / 596 |
| [Pair](round2/musepair/m246000-1.jsonl) | 1 × 256K  |           52.9 s |       356–367 ms |        138 / 129 |
| [Pair](round2/musepair/m246000-2.jsonl) | 2 × 256K  |      53.4–54.1 s |       185–259 ms |        352 / 296 |
| [Pair](round2/musepair/m246000-4.jsonl) | 4 × 256K  |     53.4–109.3 s |       194–546 ms |        473 / 414 |
| [Pair](round2/musepair/m492000-1.jsonl) | 1 × 512K  |          181.3 s |       635–742 ms |         77 / 104 |
| [Pair](round2/musepair/m492000-2.jsonl) | 2 × 512K  |    181.0–185.2 s |       310–390 ms |        160 / 202 |
| [Pair](round2/musepair/m492000-4.jsonl) | 4 × 512K  |    180.8–373.3 s |      640–1002 ms |        272 / 272 |

All listed retrievals and oldest-history replays passed. Each burst produced
256 tokens per stream with at least 99% of every prompt cached. For four
short prompts, the [pair](round2/musepair/short.jsonl) delivered 1,152 tok/s
vs 764 on the [split](round2/musesplit/short.jsonl). The replicas use both
cards productively on concurrent reads. At four 512K histories the oldest replay started in 492 ms. Minimum
[free VRAM](round2/musepair/memory.csv) was 3,581 and 4,900 MiB. Prefix
hits establish reuse. The live gauge only reported one sequence's worth
of KV per worker during much of the last test, so these measurements
cannot establish where Basalt stored every byte.

For parallel Muse reads, two independent workers with fixed routing cut the longest cold
wait at 112K in half. A 256K option looks useful for agents reusing a
prefix. Allow over six minutes for four cold loads around 512K.

### Live Agentplane Sessions on Muse

On December 25 we observed four real Agentplane Sessions on the deployed
[Muse pool](../../../../cluster/cdk8s/inference/README.md#basalt). We matched 185
requests to Basalt by prompt, output and cached token counts. Of those,
178 ended in tool calls. The median request reused 98.5% of its prompt.
Median time to first token was 0.2 s and p95 was 1.3 s.

Worker samples identified the GPU for 59 requests. Both GPUs served
overlapping requests and follow-ups reused cached prefixes. We inferred
routing from those matches without capturing Session headers at Basalt.
The longest observed prompt was 127,454 tokens. The 1M trials used
separate worker ports.

**A busy worker can break affinity.** While both slots on GPU 1 were
busy, a returning Session moved to GPU 0. It reused zero of 120,227
prompt tokens and took 15.8 s to first output. Its next request stayed
on GPU 0, reused 120,372 tokens and took 0.2 s to first output.
[Testing whether to wait for the warm worker](../../TODO.md#can-a-returning-muse-session-avoid-a-cold-read-on-the-other-gpu)
remains open.

### Nano with a larger context

[Peer configuration](round2/nanopeer/config), FP8 KV, high effort,
2,048 MiB display reserve and a 1,048,576-token server ceiling. The
[tool exchange](round2/nanopeer/tools.jsonl) passed. The route at the time
capped each conversation at 131,072. The [current route](#three-model-router)
uses 1M. Each row below passed retrieval,
two 256-token bursts with at least 99% prefix reuse, and the oldest replay.

| Layout                                  | Histories | Cold first delta | Warm first delta | Warm total tok/s |
| --------------------------------------- | --------- | ---------------: | ---------------: | ---------------: |
| [Peer](round2/nanopeer/n112000-1.jsonl) | 1 × 112K  |           10.8 s |        52–112 ms |        321 / 307 |
| [Peer](round2/nanopeer/n112000-2.jsonl) | 2 × 112K  |      10.4–21.8 s |        60–218 ms |        419 / 392 |
| [Peer](round2/nanopeer/n112000-4.jsonl) | 4 × 112K  |      12.6–50.1 s |       166–418 ms |        573 / 511 |
| [Peer](round2/nanopeer/n256000-1.jsonl) | 1 × 256K  |           26.8 s |        76–149 ms |        289 / 270 |
| [Peer](round2/nanopeer/n256000-2.jsonl) | 2 × 256K  |      35.6–67.4 s |       233–491 ms |        310 / 271 |
| [Peer](round2/nanopeer/n256000-4.jsonl) | 4 × 256K  |     30.9–125.5 s |       471–801 ms |        418 / 366 |
| [Peer](round2/nanopeer/n512000-1.jsonl) | 1 × 512K  |           57.4 s |        81–356 ms |        249 / 218 |
| [Peer](round2/nanopeer/n512000-2.jsonl) | 2 × 512K  |     63.2–123.1 s |       315–462 ms |        319 / 292 |

**Two 512K histories or four 256K histories** are the largest stable
batches we saw on Nano. At [four 512K](round2/nanopeer/n512000-4.jsonl)
the four initial answers were correct. First deltas took 59–218 s.
The first burst retained all prefixes but fell to 143 tok/s combined.
In the second burst one history got zero cached tokens and had to wait
57.4 s. Throughput fell to 17.6 tok/s. The harness stops on that miss.
The [conversation cache](round2/nanopeer/observed18080.jsonl) reported
up to 12.9 GiB, even with the optional host tier set to zero. Basalt also
parks idle slots to free GPU space. [Peak host use](round2/nanopeer/memory.csv)
was 42.1 GiB in the cgroup. The display card kept at least 2,048 MiB
free. GPU 1 reached 600 MiB free.

For a single 512K read, Nano reached first output in a third of the
time Muse needed. At four concurrent 512K histories, the Muse replicas
took longer to load but stayed warm and delivered 272 tok/s twice.
Qwen4 on the deployed split still supports the longest histories.

### Nemotron Labs Cascade 3 on llama.cpp

[Q5_K_M](https://huggingface.co/bartowski/Nemotron-Labs-Cascade-3-30B-A3B-GGUF/tree/c7f1d2f6a84bee199e8f31f2d7ae92b308beb1f5)
ran on GPU 1 with the official Linux CUDA build of
[llama.cpp b13710](https://github.com/ggml-org/llama.cpp/releases/tag/b13710).
We verified the download digests. [One slot](round2/cascade/config),
131,072 context, Q8_0 K and V, bundled chat template and default
reasoning settings. [GPU 1](round2/cascade/memory.csv) retained at
least 5,984 MiB. Cold startup from scratch storage took 344 s. The
[first tool call](round2/cascade/tool.jsonl) took a further 12.0 s to
first output. Both parts of the exchange passed.

- [Short decode and retrieval](round2/cascade/decode.jsonl) measured
  321 tok/s on one short stream. Three labels at 34,539 tokens were
  correct, with a 2.66 s first delta and 89 ms cached follow-up.
- At [121,055 tokens](round2/cascade/long.jsonl) the first delta took
  11.06 s. The request used 1,024 output tokens and returned no visible
  answer. The prompt fit. Retrieval failed at this output budget.

This is a viable one-GPU candidate for smaller coding tasks with a
different server. The [published results](candidates.md) vary by task,
and we have no local basis to replace Qwen4 for long histories.

### Smaller abliterated option

[Shockem's Qwen4 NVFP4 pack](https://huggingface.co/Shockem/Qwen4-35B-A3B-Abliterated-NVFP4-Basalt/tree/7e622c9c3ccd5e838e897199985a0d3db26e3a40)
is 32.0 GiB. We verified its SHA-256 and used the
[same split and MTP flags](round2/qabl/config) as stock Qwen4.
Cold startup from scratch storage took 327 s. The [tool exchange](round2/qabl/basic.jsonl)
passed and one short run gave 540 tok/s, 1,138 combined at four.
[Peak host use](round2/qabl/memory.csv) was 36.3 GiB.
These single measurements do not establish a speedup over stock Qwen4.

| Input tokens                         | First delta | Follow-up first delta | Result                                 |
| ------------------------------------ | ----------: | --------------------: | -------------------------------------- |
| [123,303](round2/qabl/context.jsonl) |      2.73 s |                 38 ms | All three labels and follow-up correct |
| [985,758](round2/qabl/longer.jsonl)  |     21.65 s |                 97 ms | All three labels and follow-up correct |

This is my first candidate for a smaller opt-in route. It takes about
23 GiB less disk than abliterated Nano, works with the existing engine
and passed a much longer retrieval. We did not test refusal behavior,
coding quality, simultaneous million-token sessions or a router switch
for this pack. The deployed abliterated alias still serves Nano.

### Qwen session IDs and drafters

[Basalt](https://github.com/jesdga95/basalt/blob/v0.11.0/docs/configuration/gpus.md#request-pooling)
can route conversations by session ID. We repeated the built-in pool
test with `--session-ids` to send a stable `X-Session-Id` per synthetic
history. A replacement history gets a new ID. These calls went directly
to the trial server. We later [tested Muse with live Agentplane Sessions](#live-agentplane-sessions-on-muse)
through LiteLLM.

[At 112K](round2/qsticky/med.jsonl) all eight continuations reused
their prefixes. Aggregate throughput was 1,455 and 1,452 tok/s.
[At 1M](round2/qsticky/qwen.jsonl) all twelve also hit, but throughput
fell to **169, 28 and 140 tok/s**. Both workers hit the
[RAM guard](round2/qsticky/guard.txt). The display worker had 1,488 MiB
free against the 2,048 MiB threshold. All four agents waited over 31 s for
the second burst. The container [peaked](round2/qsticky/memory.csv) at
50.7 GiB out of 52. During turnover, all three returning histories got
zero cached tokens and waited 40.3, 77.8 and 87.7 s to first output.

With the model split across cards, changing just the drafter kept the
[20/20 placement](round2/qdflash2/placement.txt). The 112K runs used
the same four prompts (trial 125), no session header and a single model.
At 1M, trial 25, the MTP comparison uses the original router measurement.
Here and in the other tables, rates include reasoning tokens. Some
fixed-length speed prompts never got past reasoning. Only the tool and
label checks scored the answer.

| Configuration                                     | Last cold 112K | Warm tok/s, 4 × 112K |                         Last cold 1M | Warm tok/s, 4 × 1M |
| ------------------------------------------------- | -------------: | -------------------: | -----------------------------------: | -----------------: |
| [Split MTP](round2/qmtp/med.jsonl)                |         11.2 s |            774 / 607 |   [90.7 s](round2/router/qwen.jsonl) |    734 / 470 / 476 |
| [Split DFlash2](round2/qdflash2/med.jsonl)        |          7.9 s |        1,124 / 1,085 | [92.5 s](round2/qdflash2/qwen.jsonl) |    888 / 440 / 439 |
| [Pool DFlash2 with IDs](round2/qsticky/med.jsonl) |          5.8 s |        1,455 / 1,452 |  [80.1 s](round2/qsticky/qwen.jsonl) |     169 / 28 / 140 |

DFlash2 on the split improved both 112K bursts. At 1M it won the first
burst and lost the other two. On turnover, both drafters lost two
prefixes and the last returning agent waited 67–70 s. Keep the split
for long sessions. DFlash2 is worth considering for shorter tool loops.
This test does not measure end-to-end coding time.

**How much do the IDs matter?** On one fresh [pool](round2/qroute/config)
we interleaved six batches of four new 112K histories. The first burst
reused over 99% of the prompt in **12/12** continuations with IDs and
**6/12** without. All cold label checks passed. The probe stops at the
first burst with a miss, so the first burst is the common denominator.

| Trial                                | Stable ID | Hits on first burst | Aggregate tok/s by burst |
| ------------------------------------ | --------- | ------------------: | -----------------------: |
| [201](round2/qroute/plain201.jsonl)  | No        |                 1/4 |                      159 |
| [202](round2/qroute/sticky202.jsonl) | Yes       |                 4/4 |            1,489 / 1,382 |
| [203](round2/qroute/sticky203.jsonl) | Yes       |                 4/4 |            1,544 / 1,375 |
| [204](round2/qroute/plain204.jsonl)  | No        |                 1/4 |                      160 |
| [205](round2/qroute/plain205.jsonl)  | No        |                 4/4 |              1,612 / 160 |
| [206](round2/qroute/sticky206.jsonl) | Yes       |                 4/4 |            1,494 / 1,464 |

Even trial 205 lost three histories on the next burst. With IDs every
warm first delta arrived within 170 ms. That supports testing affinity
through the proxy before offering a pooled profile. It doesn't fix the
1M memory problem.

[Tensor parallelism](round2/qtensor/config) with DFlash2 passed the
[tool exchange](round2/qtensor/basic.jsonl) and reached 622 tok/s on
one short request, 1,308 combined on four. But the [112K test](round2/qtensor/med.jsonl)
took 7.1, 14.2, 21.2 and 28.3 s to first output. All four reads and
the oldest replay were correct. At 1,119 and 992 tok/s the warm bursts
offered no clear gain over split DFlash2. We skipped the 1M extension
because the last cold request exceeded the 15 s threshold.

### Production verification

At 16:01:52 the restored Deployment was ready (1/1) with its pre-trial
spec. The temporary reconciliation annotation was gone and Flux reported
Ready. The restore timer was disarmed and no trial servers remained.
After the [direct tool exchange](round2/production/direct.jsonl) and
[LiteLLM checks](round2/production/litellm.jsonl), the display GPU had
15,574 MiB free and the other had 16,420 MiB free. Through the proxy,
Qwen returned the three labels at 123,304 input tokens (3.08 s to first
delta) and the follow-up (463 ms, 123,427 of 123,451 tokens cached).

LiteLLM advertised all four aliases. The [Agentplane staging sampler](../../../../cluster/cdk8s/agentplane/wyrm2.md)
had two ready replicas and all four routes in its settings. We lacked an
authenticated Agentplane session, so the following calls started at
LiteLLM. Before each switch we checked for zero active and queued requests.
After each completed tool exchange we verified that only the requested alias was loaded.

| Live switch                                                              | First tool delta | Follow-up first delta |
| ------------------------------------------------------------------------ | ---------------: | --------------------: |
| [Qwen → Muse](round2/production/switch1.jsonl)                           |           26.5 s |                447 ms |
| [Muse → Nano](round2/production/switch2.jsonl)                           |           22.5 s |                203 ms |
| [Nano → abliterated Nano, cold](round2/production/cold3.jsonl)           |   504 at 300.1 s |                     — |
| [Abliterated Nano, retry while loading](round2/production/switch3.jsonl) |           26.8 s |                166 ms |
| [Abliterated Nano → Qwen](round2/production/switch0.jsonl)               |           23.9 s |                154 ms |

**A cold switch to abliterated Nano can time out through public LiteLLM.**
The deployed Cilium gateway had a 300 s [stream idle timeout](https://www.envoyproxy.io/docs/envoy/latest/faq/configuration/timeouts)
and no idle override on the LiteLLM route. Its 2,400 s request timeout
did not prevent this failure. The client timeout was 915 s. Basalt still
reported loading after the 504. We retried the synthetic lookup once,
17 s later. The first tool delta arrived about 344 s after the initial
request. The retry and every other tool exchange passed. For a real agent,
check whether the previous request had side effects before retrying.

Agentplane staging's LLM ingress uses the in-cluster LiteLLM Service,
bypassing that public gateway. Its [sampler](../../../../cluster/cdk8s/agentplane/staging.py)
allows 900 s for Basalt response headers. We did not test a cold switch
from an Agentplane thread. The switch times include loading
and the first request. They vary with disk activity and cache state.
Group jobs by model to avoid repeatedly paying these costs. We left
Qwen4 loaded.

## One million tokens on Muse and Nano

[Serving PR #27781](https://github.com/agentydragon/ducktape/pull/27781)
deployed Muse, Nano and abliterated Qwen4 in Agentplane and OpenCode.
We tested one history per model on Wyrm2 with Basalt 0.11.0 and a
1,048,576-token context including output. Each run used a 52 GiB host
memory limit, four slots, a single active request and synthetic data.
The older 128K and 32K client budgets reflected what we had exercised.

| Pack                                             | Input tokens | First delta | Cached follow-up | Uncached follow-up tokens |                    Min free MiB, GPU 0 / 1 |
| ------------------------------------------------ | -----------: | ----------: | ---------------: | ------------------------: | -----------------------------------------: |
| [Nano](round3/nano1m/high.jsonl)                 |    1,005,877 |     137.6 s |            90 ms |                        16 |  [2,048 / 1,190](round3/nano1m/memory.csv) |
| [Muse](round3/muse1m/high.jsonl)                 |    1,004,276 |     666.0 s |           621 ms |                        20 | [30,839 / 5,246](round3/muse1m/memory.csv) |
| [Nano abliterated](round3/abl1m/high.jsonl)      |    1,005,877 |     144.0 s |           148 ms |                        16 |   [2,047 / 1,190](round3/abl1m/memory.csv) |
| [Qwen4 abliterated](round3/router3/route2.jsonl) |    1,005,897 |      22.4 s |           114 ms |                        24 | [2,047 / 7,520](round3/router3/memory.csv) |

First delta includes prefill and may be reasoning. Times exclude loading
the checkpoint. “Cached follow-up” is also time to first delta. The last
column shows the minimum sampled free VRAM per device over the trial.
Qwen ran last in the router trial. Its minima cover **all three models**.
Memory samples cannot establish how many additional requests would fit.

For the [probe](../../../tools/probe/probe.py), the model had to return the exact labels of
three records placed near 5%, 50% and 95% of the input, then look up the
middle one again with the previous turn in context. We allowed 8,192
output tokens and 4,096 on the follow-up. This checks retrieval and cache
reuse. It says little about a long coding task. The value of `--read` seeds
the word count. Use the reported prompt tokens for comparisons.

    bb run //local_llm/tools/probe -- --effort high --trial 310 --read 1070000 --read-output 8192 --append-output 4096 --timeout 1050
    bb run //local_llm/tools/probe -- --effort high --trial 310 --read 1027000 --read-output 8192 --append-output 4096 --timeout 1050

Use the first command for [Nano](round3/nano1m/launch.txt) and
[abliterated Nano](round3/abl1m/launch.txt), the second for
[Muse](round3/muse1m/launch.txt). Both Nanos used FP8 KV and peer mode
with a 2,048 MiB display reserve. Muse used INT8 KV on GPU 1.

All four packs answered both queries exactly at high effort.
Muse spent 11 minutes and 6 seconds on the cold read. The earlier
[shorter Muse trial](#muse-with-one-worker-per-gpu) exhausted its
1,024-token reply budget. This time Muse used 324 tokens. The prompt
and sampling also changed, so the larger budget alone cannot explain
the outcome.

Abliterated Nano's old 32K route was a conservative setting.
The model handled the same input as stock Nano. The bigger operational
cost was a 365 s load on its current disk, compared with 30 s for
stock Nano. We kept only stock Nano in the proposed picker.

### Three-model router

Load the [generated config](round3/router3/models.json) with
[these flags](round3/router3/launch.txt). We checked the
[loaded model](round3/router3/loaded.jsonl) after each model’s checks.
The first two tool exchanges used `bb run //local_llm/tools/probe -- --model ALIAS --tools --timeout 1050`
for [Muse](round3/router3/route0.jsonl) and [Nano](round3/router3/route1.jsonl).
For [abliterated Qwen4](round3/router3/route2.jsonl), add
`--trial 313 --read 1070000 --read-output 8192 --append-output 4096`.
The Qwen pack used MTP, NVFP4 KV, RAM for the n-gram table and a 20/20 split.

Muse was ready after 28 s. All three packs requested the expected
tool with the correct argument and returned its result. Time to first
delta on the tool request was 144 ms on preloaded Muse, 36.8 s to
switch to Nano and 36.3 s to switch to abliterated Qwen4. Each switch
left just the requested checkpoint loaded. The long Qwen request used
a fresh history after its short tool exchange.

These runs went directly to a loopback server. OpenCode crosses the public
gateway, where [300 seconds of silence](#production-verification) can end
a stream. The proposed LiteLLM change sends SSE comments every 30 seconds.
The [proxy test](https://app.buildbuddy.io/invocation/ef96705c-6235-48d8-8094-45c4dd9b5e64)
held upstream headers until the client saw a comment, then checked that
the answer and completion marker arrived. Agentplane staging uses an internal
Service. We did not test a 1M prompt through either deployed client.

### Storage for repeats

On December 25 we matched Wyrm2's mount sources and PCI paths to the
[VM disks](../../../../cluster/terraform/main/proxmox-vms.tf) and checked VM 110's
zvol sizes and pool devices on Atlas. Use `findmnt -T` on the pack path.
The guest's `ROTA` flag alone cannot tell these virtual disks apart.

| Guest location                       | Atlas storage | Third run                     |
| ------------------------------------ | ------------- | ----------------------------- |
| `/games/llm-models`                  | rpool, NVMe   | Nano and restored stock Qwen4 |
| `/var/lib/llm-models-ssd`            | rpool, NVMe   | Muse and abliterated Qwen4    |
| `/var/cache/agentydragon/llm-models` | tank, HDD     | abliterated Nano              |
| `/tmp`                               | tank, HDD     | scripts and measurements      |

Basalt reported the same initial placement for [Nano](round3/nano1m/placement.txt) and
[abliterated Nano](round3/abl1m/placement.txt), 4.3 GiB on
GPU 1, 27.5 GiB on GPU 0 and 21.8 GiB in host RAM. The 365 s vs 30 s
startup comparison includes different source disks. It cannot establish
a speed penalty from abliteration. We did not measure per-request
physical disk reads. Stage the weights on SSD when inference depends
on disk. For load-time comparisons use the same storage tier and
record cache conditions.

### Third restoration

At 16:51 UTC the original four-model Basalt Deployment was ready (1/1).
The restored spec matched its pre-trial value, Flux was ready, and both
staging sampler replicas were available. Stock Qwen4 passed the
[direct tool exchange](round3/production/direct.jsonl) and
[LiteLLM tools, 123,304-token read and follow-up](round3/production/litellm.jsonl).
We confirmed stock Qwen4 was the sole loaded model, disarmed the recovery
timer and found no remaining trial containers.

### Live Muse through LiteLLM

After [#27781](https://github.com/agentydragon/ducktape/pull/27781) rolled out,
the Wyrm2 client key and Agentplane staging sampler config both listed
the three 1M routes. Flux reported Ready. We sent synthetic requests only
through public LiteLLM using the Wyrm2 key. The tool exchange passed.
The proxy sent a keepalive comment at 30.5 s on both cold reads.

For a short lookup inside a long prompt, **try low effort on Muse**.
Using the same 250,539-token prompt (trial 330, `--read 256000`), we saw:

| Effort                                           | Cached input tokens | First delta | Generated tokens | Outcome                                                    |
| ------------------------------------------------ | ------------------: | ----------: | ---------------: | ---------------------------------------------------------- |
| [High](round3/proxy/muse-high.jsonl)             |                   0 |      53.0 s |            4,096 | Hit cap without visible text                               |
| [High retry](round3/proxy/muse-high-retry.jsonl) |             250,537 |      831 ms |           16,384 | Hit cap without visible text                               |
| [Low](round3/proxy/muse-low.jsonl)               |                   0 |      53.2 s |               73 | Exact labels, correct follow-up with 779 ms to first delta |

The direct 1M high-effort success used a different prompt. These checks
establish that the route accepts a prompt above its old 128K budget.
We have no end-to-end 1M result through OpenCode or Agentplane.

## Next four hours on Wyrm2

**Completed early.** This was the initial plan for the second window.
We added Qwen placement and affinity tests after seeing prefix losses,
and tried Cascade 3 and abliterated Qwen4 after the [survey](candidates.md).
The deployed limits stayed unchanged. The results above record which
context lengths we ran and why we stopped.

Validate the [serving PR](https://github.com/agentydragon/ducktape/pull/27758)
and [Agentplane budgets](../../../../cluster/cdk8s/agentplane/wyrm2.md).
Optimize for **multiple sessions on the same model**. Give each model both
5090s when useful. For each layout, report how many histories stay resident
at each tested context length and how fast agents can keep working. Use the
published evaluations above for coding ability.

| Elapsed     | Work                                                                                                                                                                                                                       | Decision                                                                                                                                                    |
| ----------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 0–15 min    | Check active requests, desktop memory, disk space, image and pack hashes. Save the live spec and Flux state. Arm automatic restoration and run a baseline tool turn.                                                       | Start only when idle. Reserve the final 25 minutes for recovery.                                                                                            |
| 15–70 min   | Qwen4 split 20/20. Fill four independent 1M histories, append 256 tokens on all four concurrently, then replay the oldest. Repeat with one cold prefill alongside three warm agents.                                       | Compare stalls, expert eviction and host parking with the [serial appends](#qwen4-with-an-equal-layer-split). If four stall, find the largest stable batch. |
| 70–130 min  | Muse at low effort. Compare two replicas, one per GPU, with one model split across both GPUs. Hold INT8 KV and prompts fixed. Start at 112K input with one, two and four sessions. Try 256K and 512K on the better layout. | Pick the layout with the best per-session latency and total throughput at the required context. Confirm retrieval and warm prefix reuse.                    |
| 130–190 min | Nano peer with 2 GiB display reserve. Start at 112K input with one, two and four histories. Step up to 256K then 512K while memory permits. Check abliterated Nano separately at 24K.                                      | Find the largest reliable window for each session count. Compare desktop headroom with the [earlier baseline](#mistral-5-nano).                             |
| 190–215 min | Repeat the closest capacity boundary. Switch back to Qwen4 and verify readiness and a tool turn. If deployed, check one synthetic tool exchange and long-context follow-up through LiteLLM and Agentplane.                 | Confirm the proposed limits and normal model selection. Label direct-only checks separately.                                                                |
| 215–240 min | Stop trial servers, restore the saved deployment and reconciliation state, and check readiness, live alias, LiteLLM tool turn and desktop VRAM.                                                                            | Confirm no leftover trial processes. Cancel the restore timer only after recovery. Record results and recommended changes here.                             |

Use the rendered router with the pod's 52 GiB limit for the baseline of each
model. Check the alias and readiness at each sequential load. Record cold load
time separately. Keep the same memory budget across both Muse replicas combined.

Use [probe.py](../../../tools/probe/probe.py) for lookup, retrieval and throughput. Add `--concurrent N` to
`--sessions` to issue N bursts after the initial loads. For context sweeps raise the trial server limit independently of the
advertised client budget. Record actual token counts, cold and warm time to first
delta, completed output tokens per second per stream and in total, prefix hits,
parked bytes, expert count, peak board and cgroup use, and minimum desktop headroom.
Keep prompts synthetic and store measurements without private text.

Stop an arm on OOM, desktop disruption, corrupted tool calls, or repeated cache
thrash. Skip longer contexts after a failed read. If time runs short, cut the
larger context sweeps first. A load failure in the proposed router takes priority
over any further tuning. Use the current production backend for recovery even
if a candidate is faster.

## Original run plan

- Prepare pinned weights, runtimes, synthetic tasks and an independent
  restore timer. Record the current deployment and measure Qwen4 NVFP4.
- Hour 1. Try Muse Glimmer 1.5 on one and two cards, Neutrino-2 and
  its parent Inkling 2 Mini. Distinguish parallel requests from single-stream speed.
- Hour 2. Try Mistral 5 Nano on one card with host memory and on two
  cards with peer and tensor modes. Include the abliterated pack.
- Hour 3. Try Mistral 5 Flash 422B with partial expert offload.
  Check feasibility of DeepSeek V4.1 Flash 1214 against storage and RAM.
- Hour 4. Repeat promising configurations. Start restoring production
  by 3h30 and verify Flux, deployment readiness and a LiteLLM tool turn.

Use [Meta's comparison](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B),
[Mistral's Nano comparison](https://huggingface.co/mistralai/NemoChonk-Nano-95B-A7B-Preview)
and [Flash comparison](https://huggingface.co/mistralai/NemoChonk-Flash-422B-A24B-Preview)
for general capability. On Terminal-Bench 4.1 these report Qwen4 21.2,
Muse 34.9, Nano 32.8, Flash 44.4 and DeepSeek 1214 53.0. These are reference
model results. The local quants and tool parsers may behave differently.

Limit local work to short checks that answer deployment questions. Can the server complete a tool turn and retrieve records from a long prompt? How much memory, latency and prefix reuse
do we see here, especially without GPU peer reads? Do concurrent requests
finish cleanly? Skip expensive benchmark suites. No private inputs.

## Progress

- 11:28–11:34. Created the isolated worktree, recorded the production
  settings and started downloads on HDD. Verified the Neutrino weights
  and Basalt release hashes. Built the candidate server and checked its CLI.
  Qwen4 is still online.

- 11:36. [Live Qwen4 baseline](qwen080/probes.jsonl). Single stream
  475.5 tok/s median (454.8–505.7), four concurrent requests 1,108.7 tok/s
  aggregate. Three labels retrieved at 123,301 tokens, 3.058 s to first
  delta. The follow-up reused 123,451 of 123,475 tokens and started in
  41 ms. Tool round trip passed directly and [through LiteLLM](qwen080/litellm.jsonl).

- 11:52. [Basalt upgrade](https://github.com/agentydragon/ducktape/pull/27742)
  merged and [published](https://github.com/agentydragon/ducktape/actions/runs/51779395683).
  Built Fermion 0.3.34. The first
  TernaryNet build failed linking libcuda. Rebuilt successfully with the toolkit stub
  in the linker's search path.

- 11:57. [Image pin](https://github.com/agentydragon/ducktape/commit/c8ee6ce3eb4c155d39708d912e98851cae1418a9)
  rolled out. [Qwen4 on 0.11.0](qwen011/probes.jsonl) passed directly
  and [through the proxy](qwen011/litellm.jsonl). Median 490.3 tok/s,
  1,096.1 at four. Cold retrieval 2.721 s at 123,301 input tokens,
  24.129 s at 1,015,295. Both exact, follow-ups 37 and 105 ms.
- 11:58. Armed a user systemd timer to stop the trial containers,
  restore the replica and resume Flux. Waited for idle, suspended the
  ollama Kustomization and scaled down Basalt. Free VRAM 30,841 and
  32,170 MiB. Trial servers run in unprivileged Docker containers on
  Wyrm2 with read-only weights and loopback listeners.

- 12:06. [Neutrino-2](fer131/probes.jsonl) at 131K BF16 KV, draft head,
  one slot, measured 190.9 tok/s median. Four simultaneous requests
  totalled 190.2 on one GPU and 364.9 across two warmed replicas.
  The first dual request included 8.46 s warming the second replica.
  Tool passed. 133,245 tokens rejected, 113,316 passed in 13.531 s
  to first delta, then 270 ms with a cached prefix.
- 12:07. Parent Flux reconciliation restored Basalt during the next
  Fermion run. Discarded those measurements. The launcher detected
  the deployment and skipped the next starts.
- 12:10. Measured Qwen residency on that restored production pod.
- 12:11. Paused reconciliation only on the Basalt Deployment and
  scaled it back down. Kept the original restore deadline and updated
  the timer's script to remove the per-resource annotation on restore.

- 12:12–13:38. Ran the isolated trials below, finishing with Flash.
  Restored the Basalt replica and removed the temporary reconciliation
  annotation. At 13:38:44 the rollout was ready. [Direct](restored/direct.jsonl)
  and [LiteLLM](restored/litellm.jsonl) tool exchanges passed. The Deployment
  spec matched the pre-pause snapshot. Flux reported ready, no trial
  containers were left, and the 15:18 restore timer was disarmed.

## How many million-token sessions fit?

Qwen4 on the live Basalt 0.11 deployment held **three without parking**.
[Four independent requests](qpressure/probes.jsonl) arrived together,
1,000,055–1,000,056 tokens each. They all answered correctly. Cold reads
queued, with first deltas after 23.9, 47.9, 73.7 and 97.8 seconds.
[GPU use](qpressure/gpu.csv) rose to 24,018 and 28,118 MiB at three.
On the fourth, Basalt [parked 7,757,115,236 bytes](qpressure/pool.jsonl)
in RAM. All four follow-ups reused over 99.99% of their input.
Three started in 87–107 ms, the oldest took 1.034 s (595 ms restoring).
After restoring the fourth, GPU use reached 26,772 and 31,514 MiB.
No preemptions. The final expert count was 9,843 of 10,240.

Reproduce with `--sessions 4` on the probe. A single cold batch followed
by short individual appends checks prefix residency. This does not measure
four streams continuously decoding at 1M.

### Qwen4 with an equal layer split

**Use `--gpu 1,0 --gpu-mode split --gpu-share 54,46` for four 1M histories.**
The first GPU in this list has no desktop. Basalt's planner assigns
18 and 22 layers with equal shares. With the new shares the
[engine confirmed a 20/20 cut](qbalance/placement.txt).
Keep [the other settings](qbalance/config), including four slots, NVFP4 KV,
MTP, elastic cache and the n-gram table in RAM. This was an isolated
Docker experiment with a 52 GiB host limit. The second run started after production moved to this split.

[All four cold requests](qbalance/probes.jsonl) and four appends passed.
Cold first deltas arrived at 23.3, 46.5, 70.5 and 93.8 s. Each follow-up
started in **84–88 ms** and reused all but 22 tokens. [Board peaks](qbalance/memory.csv)
were 29,879 and 29,136 MiB (GPU 0 and 1). The container peaked at 35.7 GiB
including file cache. All 97 one-second samples showed 10,240 expert
slots and no parked conversation. See [changes in active slots and queue depth](qbalance/residency.jsonl)
and [final counters](qbalance/pool.jsonl). The short tool exchange passed.
Median decode was 486.4 tok/s and the four-way burst reached 1,142.4 tok/s.
The useful improvement here is avoiding the slow restore on the oldest history.

### Neutrino-2

**Budget one 1M conversation per 5090.** The [published context](https://huggingface.co/FermionResearch/Neutrino-2)
is 131K. Fermion 0.3.34 accepts `--ctx 1M --kv compact --no-spec`.
Automatic parallelism selected one slot on GPU 1. With CUDA visibility
restricted to one card per process, both replicas completed the three-label
retrieval and cached follow-up. Their reads overlapped for about 53 s.
The CLI has no layer split or remote KV option. Each replica loads its
own 4.80 GB checkpoint. Peak board memory includes display use on GPU 0.

| GPU                      |    Prompt | Cold first delta | Cached first delta | Peak MiB |
| ------------------------ | --------: | ---------------: | -----------------: | -------: |
| [1](fer1m/probes.jsonl)  | 1,001,636 |         395.25 s |             2.19 s |   23,924 |
| [0](fer1m0/probes.jsonl) | 1,002,087 |         399.80 s |             2.86 s |   25,175 |

Forcing [two slots on GPU 0](fer1m2/config) started at 1M.
One cold input already left just 748 MiB free and memory was still growing.
Stopped at that point to protect the display. This establishes pressure,
not an OOM. The short lookup
passed on GPU 1. A single 512-token decode measured 177 tok/s. At 1M,
the two retrieval replies decoded at 68–70 tok/s including reasoning.

At 131K, the [four-slot rerun](fer4clean/probes.jsonl) on GPU 1 used BF16
KV with drafting off. It hit 178.4 tok/s on one stream and 383.4 at four
(28,878 MiB peak). Tool use, a 33,309-token read and a cached append all
passed. One batched instance served four short requests at slightly higher
aggregate throughput than two single-slot replicas.

### Two long sessions on one 5090

[Both passed on GPU 1](ferpair/probes.jsonl) with `--parallel 2 --ctx 1004544 --kv compact --no-spec`.
This leaves much less output space than a 1,048,576-token window.
[Both slots were busy](ferpair/observed.jsonl) with no queue. The server
reported 8,654,159,872 KV bytes per slot and exposed the cache mode as
`balanced` (4-bit on CUDA). [Peak use](ferpair/memory.csv) was 32,024 MiB,
only 148 MiB below the board's usable 32,172 MiB. No resets recorded.

| Input tokens | First delta | Cached tokens / follow-up | Follow-up first delta |
| -----------: | ----------: | ------------------------: | --------------------: |
|    1,001,174 |   475.696 s |     1,001,212 / 1,001,227 |               2.604 s |
|    1,001,259 |   812.981 s |     1,001,429 / 1,001,444 |               2.907 s |

Reproduce with `--model neutrino-2 --sessions 2 --session-words 927000 --timeout 1250`.
One slot on the display card plus two on the other card looks possible
under pressure. The two configurations were tested separately. Two slots
per card would leave insufficient room for the desktop at this peak.

### Why the smaller checkpoint still hits pressure

- Each Fermion process loads the 4.80 GB checkpoint and allocates its
  own runtime. In [0.3.34](https://pypi.org/project/fermion-research/0.3.34/),
  `fermion/_neutrino2/platform_check.py` estimates the compact full-attention
  cache at 8 passes × 8 heads × 132 bytes = **8,448 bytes/token**. That is
  8.25 GiB per 1,048,576 tokens plus 160 MiB of sliding cache. The automatic
  slot picker targets at least 15% free on these cards. Forcing a slot
  count bypasses that margin.
- [One slot](fer1m/memory.csv) used 18,604 MiB after short requests,
  peaked at 23,924 MiB during prefill and returned to 18,624 MiB.
  The peak matters when loading another conversation. [Two slots](fer1m2/memory.csv)
  on the display GPU reached 31,384 MiB during the first read alone.
- Basalt splits one Qwen4 model across both cards and locks the 10.73 GiB
  n-gram table in host RAM. Its NVFP4 KV pool grows on demand.
  The second and third million-token conversations each added
  2,746 + 4,066 MiB on the two boards, about **7,143 bytes/token**
  including allocation overhead. The unequal increases also explain why
  free space on GPU 0 is of limited help once GPU 1 fills.

The memory CSVs sample board use once a second. Files named `memory.csv`
retain changes of at least 512 MiB from the last recorded sample, the
peak and endpoints. Timestamps in the CSVs are PST (UTC−8).

## Muse Glimmer 1.5

[One card](muse1/config) with INT8 KV handled the lookup and ran at
306.8 tok/s median, [691.5 aggregate at four](muse1/probes.jsonl).
Adding a warmed second replica raised throughput to 818.7 at four,
628.8 at two. The intervening 376.8 burst was a warmup on the new server.
The [default split](muse2/config) with FP16 KV placed 15.0 and 1.3 GiB
of weights on the two cards. It managed [269.3 and 601.9](muse2/probes.jsonl)
and passed the tool check. Both placement and KV precision changed.

Both configurations spent the 1,024-token response budget without a
visible answer at 128,451 tokens on high effort. The split passed at
low effort on the same input (17.835 s to first delta, 107 ms for the
cached follow-up). On one card the longer prompt was rejected at
1,056,438 tokens, then ran at 898,103 and also exhausted the output
budget after a 527 s prefill. A 1M configuration alone says little
about interactive use.

## Inkling 2 Mini

[One GPU with FP8 KV](ink1/config) and a 1,048,576-token limit passed
the tool exchange and [133,226-token retrieval](ink1/probes.jsonl).
It took 11.445 s to start answering and 57 ms on the cached follow-up.
Median 366.3 tok/s, 757.1 aggregate at four. Peak 23,446 MiB.
This is a stronger single-card throughput result than Neutrino-2.
We did not fill the entire configured context on Inkling.

## Mistral 5 Nano

FP8 KV, 1,048,576 configured, with shorter smoke checks. Both the
[one-card](nano1/probes.jsonl) and [peer](nano2/probes.jsonl) servers
passed tools, retrieval and cached follow-up in the current 52 GiB
container limit. On one card Basalt put 17.2 GiB of weights on CUDA
and 34.8 GiB in RAM. In peer mode that changed to 4.3 GiB on GPU 1,
29.0 GiB on GPU 0 and 20.8 GiB in RAM.

| Placement                      | Single tok/s | Four total tok/s | Read tokens | First delta | Cached | Peak GPU 0 / 1 MiB |
| ------------------------------ | -----------: | ---------------: | ----------: | ----------: | -----: | -----------------: |
| [GPU 1](nano1/config)          |        147.2 |            200.8 |      30,877 |     2.815 s | 116 ms |      idle / 26,660 |
| [GPU 1 + peer 0](nano2/config) |        379.3 |            732.2 |     123,284 |    11.614 s |  38 ms |    31,603 / 30,504 |

The default peer reserve left only 569 MiB on the display card. The
cold loads took 343 and 364 seconds from scratch storage. [Tensor mode](nanot/probes.jsonl)
refused to pin the full expert store within the 52 GiB limit. The
HTTP health check alone missed this failure.

With the container limit raised to 60 GiB, [tensor mode](nanot60/config)
started in 345 seconds. It peaked at 50.1 GiB of cgroup memory including
file cache. Basalt also checks for a reserve before pinning. The [single
slot](nanot60/probes.jsonl) handled tools and retrieval at 30,877 tokens
(3.070 s, cached 30 ms). Median 482.5 tok/s on one stream (420.8–539.8).
Four requests serialized at 495.1 aggregate, the last waiting 3.18 s for
a first delta. Peak board use was 31,431 / 31,394 MiB. Prefer peer mode
for concurrent requests within the current RAM limit.

### Abliterated Nano

The [pack author](https://huggingface.co/samurai-hps/NemoChonk-Nano-95B-A7B-Uncensored-MXFP4-Basalt)
identifies this as a directional ablation. On the [same two GPUs](abl/config)
with `--peer-reserve-mib 2048`, it [passed](abl/probes.jsonl) tools
and the 30,877-token read (3.154 s to first delta, 28 ms on append).
Median 349.6 tok/s and 735.3 at four. Board peaks 30,125 / 29,926 MiB.
The larger display reserve and different weights both changed. This checks
server compatibility. We did not assess refusal behavior or the effect
of ablation on coding ability.

## Mistral 5 Flash 422B

Feasible at 32,768 configured tokens, a poor fit for this agent workflow.
With [TernaryNet's llama.cpp](https://github.com/TernaryNet/llama.cpp/tree/ce0c72eb0641aff2a686b883bb95ef7f1f0c8cc7)
built for CUDA architecture 120, the [launch flags](flash/config) put
the routed experts through block 27 on the CPU. The remaining tensors
used a layer split with one slot. Startup from scratch HDD took 711 s.
Peak use was 30,047 / 27,426 MiB on the GPUs. The container approached
the entire 52 GiB limit including file cache, with 47.3 GiB in shared memory.

[One coding stream](flash/probes.jsonl) ran at 19.1 tok/s. No lookup
was emitted. The GGUF's [template capabilities](flash/template.json)
report no tools or tool calls. The retrieval at 7,776 tokens reached
the 1,024-token output limit without the required answer. Omitted the
generated text from that record. These are limitations of this tested
stack and budget. The original model may behave differently.

## Placement estimates before maintenance

Basalt 0.11.0 with `--gpu-plan` and the live Qwen process's expected
reclaimed VRAM (18,980 and 19,900 MiB). These are memory estimates.
On GPU 1, Muse fits 1,048,576 tokens with INT8 KV and 976,896 with FP16.
Split supports 1,048,576 with FP16. Inkling Mini with FP8 KV can start at
1,048,576 on one card, with experts spilling to the host above 589,824.

The [DeepSeek 1214 UD-IQ1_M pack](https://huggingface.co/jesdga/DeepSeek-V4.1-Flash-1214-Basalt/tree/1e350a449593b6c9b260ddd514fce81d7bfa714a)
header lists 110,595,290,400 bytes for Engram and 132,214,947,840 for
experts. The random-access table alone takes 103 GiB. It exceeds the
available SSD space by 31 GiB. Avoided a 260 GB download and random
reads from the scratch HDD.

## Inputs

Hugging Face revisions. Verify downloaded weights against LFS SHA-256.
Basalt trials used the [0.11.0 image recipe](https://github.com/agentydragon/ducktape/pull/27742).
Launch records use local image tags. Substitute the Basalt 0.11.0 server,
`fermion serve neutrino-2` from fermion-research 0.3.34 or the TernaryNet
`llama-server` build linked above. Use the GPU indices shown on Wyrm2.
The first number on each launch line is the probe port. Readiness times
include loading weights and vary with storage and page cache.

- [FermionResearch/Neutrino-2](https://huggingface.co/FermionResearch/Neutrino-2/tree/8b242b071c7ff77d34a57c42deb4450d36ce7c27)
- [FermionResearch/Neutrino-2-Draft](https://huggingface.co/FermionResearch/Neutrino-2-Draft/tree/3fe722ca90d186221731f2a438c72f28e44756d3)
- [jesdga/Inkling-2-Mini-Basalt](https://huggingface.co/jesdga/Inkling-2-Mini-Basalt/tree/98f097d09dc22378360ed83602ecf41d7cad417a)
- [jesdga/Muse-Glimmer-1.5-Basalt](https://huggingface.co/jesdga/Muse-Glimmer-1.5-Basalt/tree/cc9927ff66a17699b784c3840ca2537e61a841d3)
- [jesdga/Mistral-5-Nano-Basalt](https://huggingface.co/jesdga/Mistral-5-Nano-Basalt/tree/3a5683425369909fd2b9cb48fb8793567c6e156b)
- [samurai-hps/NemoChonk-Nano-95B-A7B-Uncensored-MXFP4-Basalt](https://huggingface.co/samurai-hps/NemoChonk-Nano-95B-A7B-Uncensored-MXFP4-Basalt/tree/69b312ca995061614b5727211a4f8d3ac8fb228c)
- [TernaryNet/T-NemoChonk-Flash-422B-A24B-Preview-GGUF](https://huggingface.co/TernaryNet/T-NemoChonk-Flash-422B-A24B-Preview-GGUF/tree/f264864067b40d76d74f849fbbf5e06ae26c91c7)

## Method

[probe.py](../../../tools/probe/probe.py) sends synthetic streaming requests at high reasoning
effort by default and temperature 0.6. We used low effort for Muse unless
indicated otherwise. The coding prompt runs for 512 output tokens,
including thought. Its purpose is to measure throughput. The client never
executes model output. Decode is (output tokens − 1) over time after the
first text, reasoning or tool delta. Burst throughput includes startup of
all requests on an already loaded server. The retrieval check inserts three
labels at 5%, 50% and 95% and appends a question about the middle label.
Use actual reported prompt tokens, since the argument sets a word budget.
The only tool is a synthetic lookup with checked arguments and a fixed reply.

Run against an already loaded server with model alias `trial` on localhost port 18080.

    bb run //local_llm/tools/probe -- --tools --speed 1 2 --read 32768
    bb run //local_llm/tools/probe -- --trial 2 --speed 1 4 --read 131072
    bb run //local_llm/tools/probe -- --trial 3 --speed 1

## Preflight

- Wyrm2 has two 32 GiB RTX 5090s. CUDA peer reads are unavailable.
- 94 GiB host RAM, about 43 GiB available with the production pod running.
  The model SSD has 72 GiB free. Scratch has 759 GiB free on HDD.
- Production started on Basalt 0.8.0 with Qwen4 NVFP4 across both cards, four
  slots and a 1,048,576-token context. The independent upgrade moved it to 0.11.0.
