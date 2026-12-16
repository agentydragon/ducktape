# Results

Hand-maintained comparison of `wyrm2` inference configurations. This is the
current-numbers table the program in <PLAN.md> produces; it is not generated.

Each row cites where its number comes from and carries a **trust mark**:

- `ext` — external number (leaderboard / model card) at similar quant/config;
  no reason to doubt.
- `ext?` — external number, but our quant/runtime differs enough that it may
  not transfer; candidate for local deepening.
- `local` — measured here; the row links its `runs/<run-id>/` record.
- `local~` — quick local probe (e.g. needle checks standing in for a full
  long-context eval); indicative, not definitive.

Rules: don't edit an accepted run's numbers in place — add a new run directory
and repoint the row. Keep configurations that failed or underperformed in the
table; a known dead end is a result.

## Basalt GPU modes on Wyrm2

[Two agents growing toward 1M tokens](runs/2026-12-15_basalt_long_agents/README.md)
(`local~`) overturn the pool choice below. After two 880K conversations, pool decoded short
requests at 98–139 tok/s: its busy engine's evicted experts stayed on the CPU. One engine split
across both cards kept all 10,240 experts in VRAM, recovered to 561–584 tok/s, reached ~1,090
tok/s on eight short streams and left 7.3/5.5 GiB free. The 2 GiB host cache, adequate for short
prompts below, is what kept pool from refilling.

[Peer versus pool on Qwen4 NVFP4](runs/2026-12-15_basalt_peer/README.md)
(`local~`). Across two starts, pool delivered 1,853–1,892 tok/s vs
1,328–1,491 with peer across eight short streams. Solo rankings reversed
between starts. On three fresh prompts near 1M, peer reached the first
delta in a median 27.17 s vs 44.14 s with pool. The
[host cache sweep](runs/2026-12-15_basalt_peer/README.md#does-a-larger-host-cache-help-pool)
found little latency benefit above 2 GiB per engine. On the
[longer sequence](runs/2026-12-15_basalt_peer/README.md#repeated-prompts-and-concurrency),
even the 2 GiB pool reached its 52 GiB cgroup limit without an OOM.

## Qwen4 serving on two RTX 5090s

[Basalt concurrency and tool turns](runs/2026-12-15_basalt_slots/README.md)
(`local~`). Across 84 unrelated requests, 2×6 split each burst evenly
without a single cached input token. Eight requests reached 1,817–1,881
tok/s in aggregate and sixteen reached 1,963–2,006. Only 2×6 ran this
control. With eight 60K tool histories, all two-engine layouts reused
over 59K tokens on every follow-up. One engine with four slots did so once.

[Engine trials and tool cutoffs](runs/2026-12-15_qwen4_engines/README.md)
(`local~`). On a short coding prompt, the TabbyAPI fork with MTP reached
211 tok/s, upstream 208 and the fork with DFlash2 163. Basalt on **one**
card reached 463 tok/s with the answer reserve disabled and reused 151,031
of 151,053 tokens on a tool-result turn. With its default reserve it
retrieved three values from 1,004,870 tokens in 44.85 s. QEngine reached
478 tok/s on two cards but presented a cutoff midway through a JavaScript
string as a complete tool call. Each rate is the median of three draws.

[Basalt with four slots per GPU](runs/2026-12-15_basalt_pool/README.md)
(`local~`) delivered 6,144 reasoning tokens in 5.64 s across eight streams.
All 16 synthetic tool calls had exact arguments and 14 follow-ups echoed
the exact value. A 1,004,870-token retrieval succeeded, but four short
calls waited over 18 s for their first token during prefill.

## December Agentplane sampling and Qwen4

On a 155,727-token prefix selected for prior reasoning failure, stock
2.68 bpw Flash-Next produced sustained word salad on 3/4 unrestricted
draws and 0/4 draws with top-k 20 and top-p 0.95 (`local~`). I also
saw the failure with MTP disabled and no cached input. Two shorter
prefixes did not trigger the same multilingual text detector.
[Replay, controls and sample counts](runs/2026-12-14_qwen_sampling/README.md).

On the same conversation, deployed Qwen4-35B-A3B EXL3 5.13 bpw produced
43 distinct continuations in 120 s with top-k 20 and top-p 0.95.
The detector flagged **0/42 nonempty reasoning blocks**. It missed three
manually identified failures in the Flash-Next controls. Across all 43
draws, 42 returned parseable tool calls and one hit the output limit
(`local~`). [Live replay and limitations](runs/2026-12-14_qwen_sampling/README.md#live-qwen4-exl3-replay).

In a separate [TabbyAPI retrieval check](runs/2026-12-14_qwen_sampling/README.md#switching-between-qwen4-and-flash-next-in-tabbyapi),
the same EXL3 checkpoint retrieved all three values in order from
**1,004,870 uncached input tokens**. Prefill took 97.44 s and generation
ran at 85.9 tok/s (`local~`).

On the same cards, Qwen4-35B-A3B UD-Q5_K_XL with llama.cpp retrieved
three marked values in order at both **422,103 and 1,004,870 uncached
input tokens**. Prefill took 62.8 and 204.5 s respectively (`local~`).
Its chat template rejected medium reasoning effort. Two high-effort
continuations of the Agentplane prefix decoded at 170 tok/s.
[Qwen4 setup, tool and retrieval checks](runs/2026-12-14_qwen_sampling/README.md#separate-qwen4-35b-a3b-trial).

## December cluster TabbyAPI quant comparison

At 261K input tokens with zero cached tokens, 3.18 bpw generated 512 tokens
at **136.6 tok/s**. November’s 2.68 bpw cluster runs generated 1,024 tokens
each at **128.0 and 144.8 tok/s** on different prompts at the same depth.
All three use native decode timing (`local~`).
[November measurements](runs/2026-11-18_dual_5090_exl3/README.md#live-256k-check-after-rebalancing-the-gpus).

December’s matched-prompt 2.68 samples were unusually slow (35–96 tok/s at
261K). The cause remains open, which limits what the comparison tells us
about the effect of changing quants. [December samples and method](runs/2026-12-04_tabby_318/README.md).

## November cluster Ollama refresh

The 256K alias decoded at 29.59 tok/s on the first short request and 40.47
tok/s on a warm repeat (`local~`). The 128K alias measured 35.66 and 48.01
tok/s on the same prompt. All four requests generated 1,024 tokens. See the
[November run](runs/2026-11-18_ollama_refresh/README.md) for load times,
external candidate comparisons, and live SSD headroom. The
[matched SSD comparison](runs/2026-11-18_dual_5090_exl3/README.md) measured
166–167 tok/s warm decode with EXL3 at 128–240K, compared with 33–38 tok/s
with August IQ4_XS on current llama.cpp. At 240K the cold-prompt TTFT was
40 vs 442 seconds (`local~`, one request per arm).

## November cluster TabbyAPI baseline

Stock EXL3 2.68 bpw on two RTX 5090s, one slot, with a 262,144-token sequence
limit. Two fresh LiteLLM Responses requests reached 262,062 and 262,142 total
tokens, took 37.42 and 36.12 s to first visible text, and decoded at 128.0 and
144.8 tok/s (`local~`). Both retrieved the marker. With the desktop active,
minimum free VRAM was 6,491 MiB on GPU 0 and 4,785 MiB on GPU 1.
[Near-limit live check](runs/2026-11-18_dual_5090_exl3/README.md#live-256k-check-after-rebalancing-the-gpus).

With both prefix-cache tiers active, a 211,024-token replay returned first
text in 1.52 s from RAM after GPU eviction (37.52 s in the GPU-only control).
NVMe reuse after switching back to stock took 37.41 s including a 30.1 s
model reload (78.96 s in the control). A replay once the replacement pod was
ready reused 210,944 tokens and took 5.55 s to first text (`local~`).
[Cache trial and restart replay](runs/2026-11-19_tabby_prefix_cache/README.md).

## September agentic task completion

| Model and configuration                                          | Task / agent                                           | Outcome                              | Agent time | Compactions | Trust |
| ---------------------------------------------------------------- | ------------------------------------------------------ | ------------------------------------ | ---------: | ----------: | ----- |
| Qwen3.8 Flash Next UD-Q4_K_XL, SSD, two GPUs, 128K, Q8 KV, xhigh | Terminal-Bench 4.0 `interleaved-vigenere` / Terminus-2 | Reward 1.0; 6/6 verifier tests       | 7h 39m 40s |           2 | local |
| Qwen3.8 Flash Next UD-IQ4_XS, SSD, two GPUs, 128K, Q8 KV, xhigh  | Terminal-Bench 4.0 `interleaved-vigenere` / Terminus-2 | Reward 1.0; 6/6 tests; agent timeout |         8h |           3 | local |

One predetermined task, one attempt; not a suite score. The
[result record](runs/2026-09-26_qwen38_q4_terminus_result/README.md) includes committed
verifier evidence, full-run token/timing totals, two compaction boundaries, download
overlap and a wrapper guard failure after the passing result was already saved.
The [IQ4 result](runs/2026-09-26_qwen38_iq4_terminus_result/README.md) passed the same
verifier after three compactions, but reached the eight-hour agent deadline while
still testing. Its wrapper exited cleanly. Decode averaged 40.79 versus Q4's 24.74
tokens/s; different memory caps, trajectories and download overlap confound causal
attribution. These are two attempts on one shared task, not two distinct tasks.

## September resident control (initial screen)

Qwen3.8-27B Q8, CUDA llama.cpp build 11151, Q8 KV, one slot. These are one-sample
server token timings; coding quality is not scored. Filled context contains unrelated
source text, not a retrieval test. Full inputs, caveats and artifacts are in the
[SSD run](runs/2026-09-24_qwen38_ssd/README.md).

| Placement             | Configured context | Actual input tokens | Prefill tokens/s | Decode tokens/s | Trust  |
| --------------------- | -----------------: | ------------------: | ---------------: | --------------: | ------ |
| GPU1                  |               8192 |                 102 |           826.21 |           51.09 | local~ |
| Two GPUs, layer split |               8192 |                 102 |           733.12 |           50.00 | local~ |
| GPU1                  |              32768 |               24132 |          3363.97 |           47.74 | local~ |
| Two GPUs, layer split |              32768 |               24132 |          5013.31 |           46.18 | local~ |

Tensor splitting initially failed with the base image's NCCL 2.25.1. Replacing only
that container library with pinned NCCL 2.27.7 yielded 71.85 tokens/s on the short
input and 68.23 at 24,132 input tokens, with 32K configured context (`local~`).
Output lengths changed, so this is not a matched-output task-speed comparison.
See the same run for the build recipe, failure logs and measurements.

The GPU1 reasoning-enabled synthetic tool roundtrip passed. Real coding-task
screening remains pending. See PLAN for limitations of historical measurements below;
their numbers are not directly comparable with this screen.

## September larger-model feasibility

Flash-Next Q4 runs on both GPUs with CPU offload and lazy mmap embeddings under a
38 GiB container cap. At 8K configured context and 102 input tokens, a 1,776-token
coding generation decoded at 32.73 tokens/s (`local~`). Coding correctness is unscored.
At 32K configured context with 24,132 actual input tokens, prefill took 126.703 s
and decode was 30.72 tokens/s (1,697 output tokens, normal stop, zero cached input).
This is not a 128K measurement. Its first synthetic tool-result answer invented file content; two seeded repeats
returned grounded answers. This is a retained failure, not a passed agent-quality
gate. [Exact inputs, responses, launch and limits](runs/2026-09-24_qwen38_ssd/README.md).

## September cluster Ollama serving screen

Qwen3.8-Flash-Next UD-IQ4_XS, Ollama 0.34.4 / llama-server 0.4.1-dev, Q8 K/V,
one slot, two RTX 5090s. Short throughput requests used 51 prompt tokens and generated
1,024 tokens; values are one cold and one warm sample, not a repeated benchmark suite.
The measured configuration was served from the SSD-backed PV with fit targets shown
below.

| Fit targets | Configured context | Actual input/history  |  Decode tok/s | Result                                                | Trust  |
| ----------- | -----------------: | --------------------- | ------------: | ----------------------------------------------------- | ------ |
| 2/0 GiB     |               128K | 51 tokens             | 55.74 / 71.89 | Short requests pass                                   | local~ |
| 2/0 GiB     |               256K | 51 tokens             | 49.66 / 60.82 | Short requests pass; 145K prefill later OOMed         | local~ |
| 4/2 GiB     |               128K | 51 tokens             | 50.21 / 60.01 | Short requests pass                                   | local~ |
| 4/2 GiB     |               256K | 51 tokens             | 44.39 / 49.48 | Short requests pass                                   | local~ |
| 4/2 GiB     |               256K | 145,110-token history |         29.07 | 1,024-token continuation passes; 145K marker recalled | local~ |

Paired rates are the first / warm-repeat samples; 29.07 is one continuation sample.

The 145,048-token marker-recall request took 190.765 seconds of prefill (760.35
tokens/s) and returned the exact marker. Its ten output tokens are too few for a stable
decode estimate. The 1,024-token continuation reused that history, processed 53 fresh
prompt tokens, and decoded in 35.22 seconds. At the 2/0 GiB target, the same long
request instead failed during prefill with a CUDA allocation error; the 4/2 GiB target
passed it.

Across the 128K and 256K LiteLLM routes, the matrix passed 24/24 text and structured
tool-call shape checks across Chat Completions, streamed Responses, and Anthropic
Messages. These are adapter checks, not an agent-quality score. The run proves recall
at 145K under a 256K setting; a full 256K input, parallel slots, and coding quality
remain untested. The rates cannot establish a speedup over the September 24 host
llama.cpp run because quant, runtime, context, cache state, prompt, and placement differ.
[Full run record and raw counters](runs/2026-09-27_ollama_ssd/README.md).

## Historical coding-agent configurations

| Config                       | Runtime          | Quant                        | Allocated ctx | Effective ctx       | Decode tok/s @128K           | Peak VRAM              | Coding quality          | Tool calls                         | Run                                                           |
| ---------------------------- | ---------------- | ---------------------------- | ------------- | ------------------- | ---------------------------- | ---------------------- | ----------------------- | ---------------------------------- | ------------------------------------------------------------- |
| Qwen3-Coder-30B-A3B          | vLLM 0.25.1 TP2  | AWQ 4-bit + FP8 KV           | 262K `local`  | 262K `local~`       | 199 `local`                  | 30.7/29.9 GB `local`   | leaderboard `ext`       | pass `local`                       | [E1](runs/2026-07-17_e1_qwen3coder_awq/README.md)             |
| gpt-oss-20b                  | vLLM 0.25.1 TP1  | native MXFP4                 | 128K `local`  | 128K `ext?`         | ~1000–1500 `local`           | 15 GB `local`          | HumanEval sat. `local`  | single/multi ✓, parallel ✗ `local` | [E2](runs/2026-07-17_e2_gptoss_vllm_vs_ollama/README.md)      |
| gpt-oss-20b                  | Ollama (GGUF)    | MXFP4→bf16 compute           | 128K `local`  | 128K `ext?`         | ~600–1150 `local`            | 15 GB `local`          | HumanEval sat. `local`  | single/multi ✓, parallel ✗ `local` | [E2](runs/2026-07-17_e2_gptoss_vllm_vs_ollama/README.md)      |
| Qwen3.5-35B-A3B (VL, GDN)    | vLLM 0.25.1 TP2  | FP8 + FP8 KV                 | 262K `local`  | unverified `local~` | ~210 `local`                 | 29.0/27.0 GB `local`   | verbose reasoner `ext?` | ✗ hermes parser `local`            | [E4](runs/2026-07-17_e4_qwen35_35b/README.md)                 |
| Qwen3.6-35B-A3B (GDN)        | vLLM 0.25.1 TP2  | FP8 + FP8 KV                 | 262K `local`  | 262K `local~`       | ~209 `local`                 | 29.5/27.2 GB `local`   | SWE 73.4 `ext?`         | ✗ reasoning+hermes `local`         | [E6](runs/2026-07-17_e6_qwen36_35b/README.md)                 |
| Devstral-Small-2-24B (dense) | vLLM 0.25.1 TP2  | FP8 + FP8 KV                 | 128K `local`  | 128K `local~`       | ~90 `local`                  | 30.7/28.7 GB `local`   | SWE-bench strong `ext`  | single/parallel/multi ✓ `local`    | [E5](runs/2026-07-17_e5_devstral_24b/README.md)               |
| gpt-oss-120b (offload)       | vLLM 0.25.1 TP2  | MXFP4 + 12GB/GPU CPU offload | 16K `local`   | 16K `local~`        | ~12 (@8K) `local`            | 29.9/27.9 GB `local`   | SWE 62.4 `ext`          | single/multi ✓, parallel ✗ `local` | [E7](runs/2026-07-17_e7_gptoss120b/README.md)                 |
| DeepSeek-V4-Flash (offload)  | llama.cpp master | IQ2_XXS GGUF (2.06 bpw)      | 1M `ext`      | — (E9 wip)          | 2.9 Vulkan / 1.1 CPU `local` | attn on 2×5090 `local` | SWE 79.0 `ext`          | untested (E9 wip)                  | [E9](runs/2026-07-18_e9_deepseek_v4_flash_llamacpp/README.md) |

## Long-context attempts

| Config                  | Runtime         | Advertised ctx | Allocated ctx | Effective ctx | Notes                                                                                                                                                                                                                          | Run                                                  |
| ----------------------- | --------------- | -------------- | ------------- | ------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------------------------------------------- |
| Qwen2.5-7B-Instruct-1M  | vLLM 0.25.1 TP2 | 1,010,000      | **blocked**   | —             | dual-chunk attention needs flash-attn (no sm_120 kernel; FlashInfer errors on `layer_idx`). Memory fits (~28 GB KV); kernel doesn't. `local`                                                                                   | [E3](runs/2026-07-17_e3_qwen25_7b_1m/README.md)      |
| DeepSeek-V4-Flash W4A16 | vLLM 0.25.1 TP2 | 1,000,000      | **won't fit** | —             | CSA arch **runs** on sm_120 (Marlin W4A16 + fp8_ds_mla + Lightning Indexer init) — kernel not the blocker (cf. Qwen2.5-1M). But 80 GB caught between GPU OOM (needs more offload) and host OOM (load-time pinned ~2×). `local` | [E8](runs/2026-07-17_e8_deepseek_v4_flash/README.md) |
| _ceiling today_         | vLLM 0.25.1     | —              | ~256K         | 262K (E1)     | standard attention tops out ~256K; true 1M awaits newer vLLM/flash-attn-sm120 or SGLang                                                                                                                                        | [E1](runs/2026-07-17_e1_qwen3coder_awq/README.md)    |

## Historical (pre-program)

Numbers from before this program are in <benchmarks.md> and the dated
`runs/` records. They predate the current conventions and are not directly
comparable; treat them as `local~`/historical context, not baseline rows here.
