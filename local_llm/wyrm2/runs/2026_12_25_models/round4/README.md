# Wyrm2 follow-up on the three 1M routes

See also the [updated model and runtime survey](survey.md).

This is the fourth window on December 25. [Earlier measurements](../README.md)
cover the model picker, single histories and stock Qwen4. Times are UTC.

## Decision

Keep the three Basalt routes. No deployment change in this run.

- Use **abliterated Qwen4** for several long agent threads. Four
  million-token histories stayed warm. [Start returning agents
  first](#start-returning-agents-first) when scheduling a replacement.
- **Muse** remains the first coding choice for short prompts. For
  [repeated cold 1M reads](#a-faster-million-token-read), patched vLLM
  cut time to first delta from 666 to 340 seconds. It took 223 seconds
  to start with a fresh compiler cache.
- **Nano** is a middle ground for long inputs. It resumed two 1M
  sessions with host memory. At 512K, two had lower latency than three.
- [OpenCode](#opencode-on-the-restored-router) can compact a large paste
  before it reaches the server. We verified a 990K-token turn with
  automatic compaction disabled in the test profile.

These are operating points on one host. For quality see the
[published coding results](../candidates.md#evidence-for-the-daily-models).
[Normal serving resumed](#restoration-and-storage) after 51 minutes.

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

Use the [same probe](../../../../tools/probe/probe.py) on loopback. Count a warm burst only
if every stream reuses over 99% of its prompt and generates 256 tokens.
Report exact retrieval separately. Measure the first streamed delta
(including reasoning), aggregate decode over the burst, GPU headroom and
cgroup peak. Check the backing device for every pack. Use SSD for disk reads.

Pause only an idle Basalt deployment. Arm a recovery timer before scaling
down and reserve the end of the four-hour window for restoration. Stop for
desktop pressure, OOM or repeated cache misses. Verify the deployment,
Flux and client routes after restoration.

## Four million-token histories on abliterated Qwen4

**Four steady histories worked. A replacement disturbed a second
history.** The [tool exchange](qabl/tools.jsonl), four exact label
checks and oldest replay passed. Basalt 0.11.0 used the deployed
[split, MTP and RAM n-gram settings](qabl/launch.txt) on the abliterated
pack. The server was ready in 41 s. Both runs used trial 25, four slots,
the same synthetic inputs and no explicit session IDs.

| Check                                              | [Abliterated](qabl/four.jsonl) | [Stock, earlier router run](../round2/router/qwen.jsonl) |
| -------------------------------------------------- | ------------------------------ | -------------------------------------------------------- |
| Cold first deltas, seconds                         | 22.1 / 44.5 / 66.7 / 88.9      | 22.4 / 45.3 / 68.3 / 90.7                                |
| Three bursts, total tok/s including waiting        | 720 / 512 / 502                | 734 / 470 / 476                                          |
| Oldest replay, time to first delta                 | 214 ms                         | 230 ms                                                   |
| Returning histories after replacement, prefix hits | 2 of 3                         | 1 of 3                                                   |
| Returning first deltas, seconds                    | 21.3 / 21.5 / 45.1             | 21 / 44 / 67                                             |

All twelve warm requests retained over 99.98% of input. The first
delta took 314–943 ms. A fresh fifth history started one second before
the other three resumed. One returning job reprocessed its entire prompt,
and the burst fell to 16.8 tok/s. One run per pack cannot establish
a difference in their eviction policies. [GPU headroom](qabl/memory.csv)
stayed above 2 GiB on each board. The [server](qabl/observed18080.jsonl)
reported 10,240 of 10,240 expert slots and no preemption.

    bb run //local_llm/tools/probe -- --trial 25 --sessions 4 --concurrent 3 --mixed --timeout 1050

## Operational log

- 17:23 UTC. Basalt idle, zero queued. Saved the deployment, armed a
  210-minute restore timer and paused reconciliation for that deployment.
  All three active packs are on NVMe. Only loopback listeners for trials.
- The installed OpenCode profile on Wyrm2 still lists stock Qwen4 alone
  for Basalt. OpenCode 2.5.0 in standalone mode lists all three routes
  using the evaluated Wyrm2 Nix configuration from devel at `0a476d3290d`.
  This test leaves the installed profile unchanged.

## Nano can resume two 1M conversations with host memory

[Two independent reads](nano1m/pair.jsonl) of 1,000,046 tokens each
returned the exact labels. The first streamed deltas came after 149.3 and
289.9 seconds, excluding the [30 s startup](nano1m/launch.txt). One GPU
handled the prefill while the peer held experts. CUDA reported no direct
peer access and Basalt used the host for the exchange.

All four warm continuations kept over 99.98% of their prompts. The
bursts delivered **113 and 135 tok/s combined**. First deltas took
284 ms and 3.55 s in the first burst, 2.81 s and 330 ms in the second.
The oldest replay passed at 2.41 s. [Server telemetry](nano1m/observed18080.jsonl)
showed parked data and a restore of 1,000,045 tokens in 449 ms.
[Peak cgroup memory](nano1m/memory.csv) reached 46.5 of 52 GiB,
including file cache. One parked entry took about 6.2 GiB. Treat two
as a working point with host restores. Three at 1M remains untested.

The [first three-way 512K check](nanopeer/half.jsonl) stopped before
warm bursts because one response hit the 384-token output cap. That
does not measure a capacity limit. For the subsequent Nano and Muse
runs, raise the session load cap from 384 to 4,096 and the oldest replay
cap from 256 to 2,048 in `sessions()` in [probe.py](../../../../tools/probe/probe.py). The
coding continuations still use exactly 256 tokens.

    bb run //local_llm/tools/probe -- --sessions 2 --trial 402 --session-words 1000000 --concurrent 2 --timeout 1050
    bb run //local_llm/tools/probe -- --sessions 3 --trial 645 --session-words 512000 --concurrent 2 --timeout 1050

### Three 512K Nano histories

On the [repeat with more reply room](nanothree/half.jsonl) all three
labels and the replay passed. First deltas were 53.7, 108.0 and 161.5 s
on cold reads. Both warm bursts hit all three prefixes, returning their
first deltas in 0.94–3.55 s and delivering 176 then 175 tok/s overall.
[Peak host memory](nanothree/memory.csv) was 39.2 GiB. GPU 0 kept
2,047 MiB free and GPU 1 reached 896 MiB free.

Use **three** as the demonstrated 512K Nano batch size. At two, the
[earlier runs](../README.md#nano-with-a-larger-context) saw first deltas
within 462 ms and 319 / 292 tok/s combined. At four, a missed prefix
caused a 57 s wait. For interactive work, two may be preferable even when
three fit.

## Two 1M Muse histories on separate workers

Both [independent labels and the oldest replay](musepair/pair.jsonl)
passed at low effort. Cold first deltas took **650.6 and 661.0 s in
parallel** for 1,000,576 and 1,000,548 tokens. These times exclude
[sequential startup](musepair/launch.txt) of 28 and 26 s. The two
warm bursts delivered 104 and 95 tok/s combined, with 638–870 ms
to first delta and over 99.98% cached on every stream. The oldest
history resumed in 850 ms. At least [4,033 MiB](musepair/memory.csv)
remained free on the desktop card. Docker was unpacking the comparison
image during part of prefill, so monitoring samples have gaps.

Both workers used INT8 KV and separate 26 GiB cgroups. We bound each
history to its worker port. The [production pool](https://github.com/agentydragon/ducktape/pull/27871)
subsequently adopted the same two slots per GPU. This preserved the
previous four-request limit. We verified one 1M history per GPU here and
[two 512K histories per GPU](../README.md#muse-with-one-worker-per-gpu)
earlier. Neither run compared two slots against three.

The [concurrency limit](https://github.com/jesdga95/basalt/blob/v0.11.0/docs/running.md#concurrent-requests)
is separate from the 1,048,576-token ceiling per request. On December 25
at 20:31 UTC, the running workers reported shared INT8 KV pools of
1,378,480 positions on GPU 0 and 1,577,497 on GPU 1. Neither could keep
two independent full 1M histories in VRAM at once. Extra slots share
that capacity and increase working memory. See the
[spillover experiment](../../../TODO.md#can-a-returning-muse-session-avoid-a-cold-read-on-the-other-gpu).

    bb run //local_llm/tools/probe -- --effort low --ports 18080 18081 --trial 403 --sessions 2 --session-words 962000 --concurrent 2 --timeout 1050

## Muse runtimes on GPU 1

Each test uses an empty server on the non-display 5090, NVMe weights,
52 GiB cgroup, low effort and temperature 0.6. First check a lookup
and the reply using its result. Then stream 512 tokens on one request
and four concurrent requests. Finally read three labels and ask for the
middle one again. Prompt counts vary with the template. Use total time
for short replies where a server may emit all buffered tokens together.
For example, TabbyAPI's 17-token tool answer took 1.66 s even though
the interval between first and last delta was under 1 ms.

    bb run //local_llm/tools/probe -- --effort low --tools
    bb run //local_llm/tools/probe -- --effort low --speed 1 4
    bb run //local_llm/tools/probe -- --effort low --trial 131 --read 107500 --read-output 4096 --append-output 2048

[TabbyAPI](tabby/launch.txt) with [ExLlamaV3 1.7.6](survey.md#new-runtime-builds)
and [Q8 cache](tabby/settings.txt) passed [the tool exchange](tabby/tools.jsonl).
The server accepted 386 of 1,008 draft tokens on the single coding
stream. The pack uses 4 bpw for both models and a 131,072-token limit.
It left [14,064 MiB](tabby/memory.csv) free at the low point on GPU 1.
A longer configured window would need a separate test.

| Server                                | Ready |            One stream tok/s | Four total tok/s | Read tokens |                    First delta | Follow-up first delta |
| ------------------------------------- | ----: | --------------------------: | ---------------: | ----------: | -----------------------------: | --------------------: |
| [Basalt INT8 KV](sampling/launch.txt) |  29 s | [408](sampling/short.jsonl) |              775 |     105,278 | [13.07 s](sampling/read.jsonl) |                100 ms |
| [TabbyAPI Q8](tabby/launch.txt)       |  59 s |    [195](tabby/short.jsonl) |              318 |     105,278 |    [24.22 s](tabby/read.jsonl) |                237 ms |
| [Patched vLLM](v5/launch.txt)         | 223 s |       [288](v5/short.jsonl) |              860 |     105,278 |       [11.66 s](v5/read.jsonl) |                 85 ms |

[Basalt tools](sampling/tools.jsonl) and both retrieval exchanges
passed. TabbyAPI saved GPU memory at its shorter window. Basalt beat
TabbyAPI on prefill and decode. Both the runtime and weight format
changed. [Patched vLLM also passed tools](v5/tools.jsonl), beat Basalt
with four streams and trailed on one. It reused 128 of 187 prompt
tokens on the four-stream test and 128 of 105,278 on the read.
Take these as single runs. First vLLM startup includes compilation and
autotuning with no persistent compiler cache.

We built [ZeroHopsAI v5](https://github.com/ZeroHopsAI/Muse-Glimmer-1.5-30B-NVFP4-RTX-5090/tree/45560e9badbd755e660d55f39b6a0b87ee5b4a4c)
on vLLM `0.36.0rc1.dev564+gfc6955592`. Verified the Meta target and
assistant against the recipe's 18 SHA-256 digests. The server reported
10.25 GiB of KV space, or 1,884,815 tokens. The 1.80× concurrency
estimate does not establish that two independent 1M prompts fit.
Docker exposed port 8000 on host loopback only.

### A faster million-token read

[Patched vLLM](v5/million.jsonl) delivered its first delta after
**340.5 seconds** on the same 1,004,276-token synthetic input as
[Basalt's earlier 666.0 s run](../round3/muse1m/high.jsonl). It reused
128 tokens on the initial read and 1,004,224 of 1,004,384 on the follow-up.
Both answers were exact. The second first delta took 326 ms versus 621 ms
on Basalt. These times exclude startup. vLLM used low effort and NVFP4
global KV. The earlier Basalt run used high effort and INT8 KV. The
[low-effort dual-worker run](musepair/pair.jsonl) also took over 650 s
on Basalt with similar lengths and different prompts. This estimates the
benefit of a setup, without isolating the cause.

    bb run //local_llm/tools/probe -- --effort low --trial 310 --read 1027000 --read-output 8192 --append-output 4096 --timeout 1050

Consider this build if Muse often ingests new long inputs. Keep Basalt
for daily service pending a warm restart test with persistent compiler
cache and a check on sustained reuse. vLLM left [1,314 MiB](v5/memory.csv)
free on GPU 1. The same settings may crowd the desktop on GPU 0.

### Does changing Muse sampling fix short lookups?

At 250,539 input tokens (trial 330, read target 256000), [high effort
at temperature 0.6](sampling/probe.jsonl) returned the exact labels in
450 tokens. With [Meta's recommended settings](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B-NVFP4/blob/10be8b0abc62ea899ac715f7d9ad29517b203604/README.md#best-practices)
(temperature 1.0, top_p 0.95 and top_k 64), a [high-effort retry](sampling/recommended.jsonl)
reused 250,537 tokens and exhausted the 4,096-token cap with no visible
answer. [Low effort with the same sampling](sampling/low.jsonl) read the
prompt cold, answered in 110 tokens and passed the cached follow-up.

This reproduces the [proxy symptom](../README.md#live-muse-through-litellm)
directly on Basalt. One draw per setting and different cache states
cannot isolate the cause. Prefer low effort for short lookups. There is
no evidence here for changing the coding default.

## What happens when a new Qwen agent arrives?

Repeat trial 25 on the abliterated pack with four server slots. Each time
we replay the first history to finish loading, retire that history, start
a new cold job and one second later send a 256-token coding continuation
on each remaining history. The fresh job uses a different prefix. There
are no explicit session IDs. Replaying the retiring session just before
replacement makes it recently used. The [slot picker](https://github.com/jesdga95/basalt/blob/v0.11.0/serve/engine/process_slots.py#L402-L426)
can prefer an older idle slot when no prompt matches.

With [three histories](qthree/three.jsonl) one slot was empty. Both
returning prompts hit cache, yet both still waited 22 s for the cold
read. Extra room helps retention. It cannot guarantee interactive
response while prefill is in progress.

    bb run //local_llm/tools/probe -- --trial 25 --sessions 3 --session-words 1000000 --concurrent 3 --mixed --timeout 1050
    bb run //local_llm/tools/probe -- --trial 25 --sessions 4 --session-words 512000 --concurrent 3 --mixed --timeout 1050

| Histories before replacement | Steady bursts, total tok/s | Returning cache hits | First deltas on return |
| ---------------------------- | -------------------------- | -------------------: | ---------------------- |
| [4 × 1M](qabl/four.jsonl)    | 720 / 512 / 502            |                  2/3 | 21.3 / 21.5 / 45.1 s   |
| [3 × 1M](qthree/three.jsonl) | 615 / 423 / 446            |                  2/2 | 22.0 / 22.1 s          |
| [4 × 512K](qhalf/half.jsonl) | 827 / 625 / 691            |                  2/3 | 9.1 / 9.2 / 20.4 s     |

At 512K all twelve warm requests kept more than 99.98% of their prompts.
One returning session lost its prefix despite at least [8,969 MiB
free on each card](qhalf/memory.csv). Shortening the prompts alone did
not eliminate the miss. We then reversed arrival order at 4 × 1M.

### Start returning agents first

[Reversing the order](qwarm/warm.jsonl) at 4 × 1M retained **all three**
returning prompts. First deltas took 698–726 ms and the 256-token turns
finished within 3.3 s. The new prompt took 25.0 s to first delta and
returned the correct label. The three preceding steady bursts delivered
635 / 446 / 480 tok/s. To repeat, use the four-history command and
in the mixed phase submit the warm burst to the executor, sleep one
second, then make the cold request in the foreground and join the burst.

If a scheduler knows both are pending, start warm turns before admitting
the large new read. This single reversal tests a planned handoff. It cannot
protect requests that arrive after prefill starts. No scheduler changed.

## OpenCode on the restored router

OpenCode 2.5.0 standalone used the evaluated Wyrm2 provider configuration
with isolated state, through LiteLLM and the abliterated Qwen4 high route.
A synthetic coding session read a Python ledger using its file tool and
gave a correct expression for credits, debits and unknown kinds. It added
an explanation despite the request for just the statement. See
[tool, answers and usage](opencode.jsonl).

For a new conversation, paste a synthetic log via stdin, with three labels
at 5%, 50% and 95%. Ask for all three, then the middle one in the same
session. Counts below come from OpenCode step-finish events.

| Auto compaction   |   Words | Result                                                                               | Cached on follow-up |
| ----------------- | ------: | ------------------------------------------------------------------------------------ | ------------------: |
| Default           | 990,000 | Compacted before first answer. Stopped after the agent searched for the missing log. |                   — |
| Default           | 520,000 | Exact at 520,545 input tokens                                                        |             520,619 |
| Off for this test | 990,001 | Exact at 990,546 input tokens                                                        |             990,664 |

The initial CLI run recorded an automatic compaction before the assistant
turn. Despite the no-tools prompt it listed the fixture directory, read
the ledger and searched the surrounding experiment directory. The two
successful retrieval tests explicitly denied tools. Both follow-ups were
exact and each added 27 uncached input tokens.

OpenCode [estimates new text](https://github.com/anomalyco/opencode/blob/v2.5.0/packages/core/src/util/token.ts)
at four characters per token. The first log was 6,435,850 characters,
about 1.61M estimated tokens. The [default compaction calculation](https://github.com/anomalyco/opencode/blob/v2.5.0/packages/core/src/session/compaction.ts#L1221-L1248)
reserves 15% of this 1,048,576-token window, leaving 891,290. This
explains the early summary. The estimate depends on the text and prior
measured usage. Keep compaction on for routine sessions. A large one-shot
paste can behave differently from a thread that grows over many turns.

## Restoration and storage

- At 18:14:46 UTC Basalt was ready again. Its deployment spec matched
  the saved one, the pause annotation was absent and Flux was ready.
  Cancelled the recovery timer after verification. No trial containers remain.
- Agentplane staging had both sampler replicas available. The live sampler
  settings and authenticated LiteLLM catalog matched the three evaluated
  OpenCode routes. The [live Agentplane suite](../../../../../agentplane/system_tests/README.md)
  needs an operator token unavailable here. No end-to-end Agentplane thread
  was exercised.
- At 18:19 UTC a [Muse tool round trip](proxy-tools.jsonl) through public
  LiteLLM passed after the Qwen4 client checks. Muse was loaded again.
  GPU 0 had 30,842 MiB free and GPU 1 had 12,188 MiB free.
- Both trial downloads ran from NVMe. After verifying all 44 files at
  destination we parked them under `/mnt/tankshare/llm-models/` in
  `wyrm-dec25-muse-exl3` and `wyrm-dec25-muse-nvfp4`. The adjacent
  `.sha256` manifests cover targets and assistants. Copy back to SSD
  before a repeat. The games SSD returned to 116 GiB free and root to
  67 GiB after removal of the temporary images and their build layers.
