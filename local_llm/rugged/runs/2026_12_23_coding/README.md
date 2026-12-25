# Rugged coding experiments, December 23–25, 2026

See the [December 25 results](#december-25), [December 24 results](#december-24),
[published coding evidence](#2046--published-coding-evidence) and
[experiment plan](PLAN.md).

Times below are local to Rugged (PST). The goal is to
choose a strong coding model that can finish verified edits over several
OpenCode turns. Rank by coding ability, usable context and throughput.
Measure response latency and prefix reuse at depth. Aim for 128k or
more usable context. Power is a test control and secondary observation.
See [Rugged local LLMs](../../README.md) for the installed
profiles and previous qualification runs.

## 15:32–15:40 · Installed baseline

The single-model llama.cpp router ran Qwen3.5 9B Q4_K_M on the Arc iGPU
with build b12977 (1579b02), one slot, 139,264 positions, flash attention,
Q4_0 K and V, batch and microbatch 256, reasoning off and no speculation.
The 9B artifact is pinned in the
[router manifest](../../../../nix/nixos/hosts/rugged/llama_router_artifacts.json).
The laptop was plugged in. I observed balanced mode at the start. Downloads,
a local model copy and the verifier build overlapped some of these runs.
Treat these as interactive observations. Profile sampling began later.

These are streaming chat requests with a loaded model. A fresh prompt has
zero reused tokens. Each follow-up includes the preceding answer, more
filler and a request to continue. Prompt and cache counts come from the
server. TTFT runs from request submission to the first nonempty content.
Decode speed is the server's reported rate. Rows with three runs show medians.

| Initial depth | Prompt | Reused | Newly processed | TTFT (s) | Decode (tok/s) | Runs |
| ------------- | -----: | -----: | --------------: | -------: | -------------: | ---: |
| 4k            |  4,081 |      0 |           4,081 |    13.70 |          13.39 |    3 |
| 4k            |  4,336 |  4,077 |             259 |     1.77 |          14.39 |    3 |
| 4k            |  4,975 |  4,332 |             643 |     3.07 |          15.52 |    3 |
| 4k            |  7,150 |  4,971 |           2,179 |     9.77 |          16.08 |    1 |
| 16k           | 16,370 |      0 |          16,370 |   105.12 |           9.83 |    1 |
| 16k           | 16,625 | 16,366 |             259 |     4.22 |           9.76 |    1 |
| 16k           | 17,264 | 16,621 |             643 |     9.88 |          11.38 |    1 |
| 16k           | 19,439 | 17,260 |           2,179 |    29.10 |           9.32 |    1 |

Fresh 4k TTFT ranged from 10.52 to 16.64 seconds. At both depths, the
server reused all but four tokens of the previous prompt. It also
reprocessed the generated answer. The 16k case illustrates why a tool
returning thousands of tokens can still make an agent feel slow.

## 15:40–15:43 · OpenCode 2.5.0

Two standalone sessions solved the same [frozen JSON Lines task](../../../tools/eval/fixtures/selected_task.json)
with the installed 9B model. Each read both files, wrote the implementation
and ran the requested tests. The
[Bazel-built verifier](../../../tools/eval/verify_generated_coding_task.py)
reran the four tests against a fresh copy of the fixtures in a separate
network namespace. The unchanged starter failed. Both solutions passed
and left the test file unchanged.

| Tool availability            | First prompt | Requests | Seconds to session exit | Verifier |
| ---------------------------- | -----------: | -------: | ----------------------: | -------- |
| Direct tools                 |        2,602 |        4 |                   91.87 | 4/4      |
| Direct tools plus JavaScript |        2,996 |        4 |                   81.33 | 4/4      |

Neither session called `execute`. Both used native tools. One run per
setting cannot establish a speed advantage or general coding quality.
These used temporary homes, the evaluation agent's tool permissions,
a 16-step cap, a fixed title, temperature 0.2, top-p 0.95 and seed 753.
Only the local chat endpoint was bridged into the sandbox. The daily
launcher also loads the user's ordinary configuration. These trials do
not measure that larger initial prompt.

## 15:43 onward · Screening

The installed router stayed up with its model unloaded. Temporary servers
run one at a time on loopback. The first comparison uses the exact same
9B GGUF and Mesa driver with the installed Nix binary and
[upstream b13676](https://github.com/ggml-org/llama.cpp/releases/tag/b13676)
(d5a02350c). The new build's first 4,081-token prompt took 8.09 s at
batch 256. The installed binary took 13.69 s in the next run. Power and
background load varied, so repeat under controlled profiles before
choosing a build.

- Compare batch size, K/V precision, context allocation, CPU threads,
  flash attention, prompt cache bounds and speculation. Screen Intel
  SYCL and OpenVINO on the same weights and check the actual device.
- Recheck Qwen3 4B Instruct 2507 beyond the launcher's 32k context.
  Test a forced JavaScript call and a second coding request that resumes
  the session. Score the changes independently.
- Compare newer coding models at laptop-sized quants. For sparse models,
  compare resident weights with the [llama.cpp expert cache](https://github.com/ggml-org/llama.cpp/blob/b13676/docs/moe-cache.md)
  and measure physical reads. [Wyrm2's fast Basalt run](../../../wyrm2/runs/2026_12_15_basalt_long_agents/README.md)
  kept the experts resident. Faster startup from SSD and steady-state
  expert reads answer different questions.
- Measure long-context retrieval and cached follow-ups on the finalists.
  Allocating a large context alone does not qualify it.

### Controls and interpretation

The first deliberate performance hold ran from 15:47:42 to 15:48:30.
The daemon returned to balanced. From 15:49 onward record platform
profile, CPU energy preferences, GPU throttle reasons, MSR and MMIO
power limits, temperature, AC, available memory, swap and memory pressure
every two seconds. At 15:49 the long-term limits were 27 W (MSR) and
19 W (MMIO). Profile changes and sustained power limits can both affect
throughput. Keep mixed-profile trials out of comparisons. RAPL PSYS
includes background activity and is not wall-socket energy.

Stop on loss of AC or less than 1.8 GiB available memory. Also stop
after six consecutive samples below 3 GiB available, at or above 97 °C,
or above 30% full memory pressure (10-second average). Retain failed and
censored runs separately from completed trials.

## 15:50–16:05 · Balanced power and paired Vulkan runs

**At 16k the new Vulkan build halved prompt processing time.** It
generated the answer at essentially the same speed. Both servers had
139,264 positions, Q4_0 K/V, batch and microbatch 512, one slot and
flash attention. Both offloaded 33 of 33 layers. The first run used the
upstream release binary with the Nix dynamic loader and the host Mesa
26.3.1 driver. The next used the installed Nix build. Run order and
build flags remain possible confounders.

| Request                                | Installed b12977 TTFT | b13676 TTFT | Installed decode | b13676 decode |
| -------------------------------------- | --------------------: | ----------: | ---------------: | ------------: |
| 4,081 tokens, no reuse (median of two) |               12.99 s |      9.52 s |      12.47 tok/s |   13.65 tok/s |
| 16,370 tokens, no reuse                |              100.29 s |     49.93 s |      12.75 tok/s |   12.77 tok/s |
| 16,625 tokens, 16,366 reused           |                3.34 s |      1.72 s |      12.96 tok/s |   13.21 tok/s |
| 17,264 tokens, 16,621 reused           |                8.26 s |      3.06 s |      11.50 tok/s |   13.10 tok/s |

Each 16k row is one matched pair. Both runs stayed on balanced at
19 W MMIO and 27 W MSR long-term limits. Average PSYS during the two
sequences was 28.9 W each. The 16,370-token request plus 128 generated
tokens used 3,181 J on b12977 and 1,751 J on b13676. The cache reused
the same number of tokens in each build. This is a prefill improvement
worth retesting in the opposite order and on a coding workload.

During a separate run the MMIO limit varied between 19 and 27 W while
the profile remained balanced. A 1024-batch performance hold earlier in
the sweep reached 15.69 tok/s at 4k, but it predates continuous profile
sampling. Compare sustained profile holds before recommending one.

### Screening decisions

- At a 2,033-token prompt, four P-cores took 39.65 s to first token
  and decoded at 6.36 tok/s. All eight CPU cores took 36.06 s and
  decoded at 6.25 tok/s. Keep the iGPU as the primary device.
- On b13676 with 65,536 positions and batch 512, F16 K/V took 10.80 s
  for a fresh 4k prompt, versus 9.78 s for Q4_0. Decode was 13.47 and
  14.30 tok/s, respectively. Both passed the file-read tool round trip.
  One short run says little about recall at depth.
- With 139,264 positions, batch 1024 and Q8_0 K/V, b13676 took 10.23 s
  at 4k and decoded at 14.46 tok/s. Keep Q8_0 in contention.
- The n-gram trial accepted three drafted tokens from 64 on the short
  synthetic workload. Check acceptance on real edits before using this
  for coding.

### Throughput probe recipe

Use chat completions with temperature zero, seed 753, streaming usage,
prompt caching and EOS ignored. Generate 128 tokens per turn in the
paired runs, 96 in the short GPU screen and 64 in the CPU screen.
For target depth N and zero-based repetition R, draw N − 64 words
with replacement via Python `random.Random(456 + N + R).choices` from
`blue green black brown red pink orange white gray gold blue light deep dark north south water open left right free small long main high big`.
Join with spaces. The first user message is
`Batch {N}-{R}. Ignore the following color list.\n{words}\nWrite out a numbered list of 300 detailed tips for debugging Python code. Begin immediately.`
Append the assistant text verbatim. Each subsequent user message is
`{words}\nContinue the numbered list with 200 more tips.` with K − 24
words drawn with seed K + i for one-based turn i and K in 128, 512,
then optionally 2,048. Use the actual API counts for comparisons.
The paired order was 4k, both follow-ups, 16k, both follow-ups, then
a second fresh 4k prompt and its first follow-up.

## 16:05–16:22 · Intel backends and coding checks

### Arc GPU backends

All four runs used upstream b13676, Qwen3.5 9B Q4_K_M, 65,536 positions
and flash attention. Device logs identified the Arc GPU in each case.
The OpenVINO build used 2026.5.1 with `GGML_OPENVINO_DEVICE=GPU`. The
SYCL FP16 build used Intel's 2026.3 runtime libraries with Level Zero.
Both used Intel Compute Runtime 26.40.40196.8. Each passed the two-request
file-read probe. These are individual screening samples using a 4,081-token
fresh prompt followed by 96 generated tokens.

| Runtime  | K/V  | Batch |   TTFT |      Decode | Lowest available RAM |
| -------- | ---- | ----: | -----: | ----------: | -------------------: |
| OpenVINO | F16  |   512 | 7.37 s |  8.01 tok/s |             7.61 GiB |
| OpenVINO | Q4_0 |   512 | 6.37 s |  6.82 tok/s |             7.72 GiB |
| SYCL     | Q4_0 |  1024 | 9.97 s | 13.79 tok/s |            14.94 GiB |
| SYCL     | Q8_0 |  1024 | 9.13 s | 13.69 tok/s |            14.24 GiB |

OpenVINO paid for its faster prefill in generation time and memory
pressure. The F16 trial pushed compressed swap above 10 GiB of logical
pages. Disk swap remained unused when checked. The monitor recorded
43 balanced profile samples and one unreadable sample in that run.
The other runs stayed balanced. The SYCL Q8_0 run saw a 19–27 W MMIO
limit, the Q4_0 run stayed at 19 W. Do not rank the two precisions by
the small TTFT difference. After the first OpenVINO trial the watchdog
also stops on a disk swap increase above 0.5 GiB during a run.

### Direct tools, JavaScript and resume

The Qwen3 4B Instruct 2507 GGUF reports 262,144 trained positions.
With b13676, 98,304 allocated positions, Q4_0 K/V and flash attention,
its fresh 4k prompt took 5.84 s and decode reached 23.88 tok/s. On the
installed build the same long allocation took 16.70 s and 19.47 tok/s.
For comparison, b12977 with the original 32k F16 allocation and flash
attention off took 8.71 s and 20.22 tok/s. None of these short prompts
establishes 96k recall.

The JavaScript check required OpenCode's `execute` tool. Sum the squares
of the integers from 1 through 200 divisible by 7 or 11, counting overlap
once. Require the executed program to produce 603530 and the agent to
return that integer alone. The 4B model passed in 9.75 s. The 9B model
on b13676 produced valid JavaScript but excluded both multiples of 77,
returning 573885. The same 9B weights on b12977 passed in 18.87 s.
Single generated programs can diverge across builds and settings.

For the resume check, run the JSON Lines task, then use `--continue`
in the same isolated home and directory to request a stdin CLI supporting
`--check`. The external verifier retests the original implementation and
checks the four combinations of valid or invalid input and normal or
check mode. Check exit status, stdout and line-number diagnostics on stderr.

- **9B, installed build and settings** passed both sets of four checks
  in one session, 11 chat requests and 129.43 s. On resume it reused
  2,582 of 4,303 tokens despite unchanged earlier messages. First token
  took 7.01 s. The next six requests each started in 0.45–1.46 s.
- **4B, b13676, 96k allocated** printed code without calling an edit
  tool, then reported adding a CLI it had never created. The workspace
  failed verification. A successful process exit does not count as a fix.
- **9B, b13676, batch 512** hit a harness bug. A third test invocation
  after intervening edits tripped the repetition guard. Exclude this
  attempt. The corrected guard requires consecutive identical calls and
  identical preceding tool output.

## 16:22–16:33 · Sustained profile comparison

Run the 4k recipe four times per server with both follow-ups, 128 generated
tokens per request and batch and microbatch 256. All four blocks used
Qwen3.5 9B, 139,264 positions, flash attention and Q4_0 K/V. The table
follows execution order. Each TTFT and decode entry is the median of four.
Time and RAPL PSYS energy sum the same 12 requests, including 1,536
generated tokens. They exclude loading and the idle time between requests.

| Vulkan | Profile     | Fresh TTFT (s) | Fresh tok/s | +259 TTFT (s) | +643 TTFT (s) | Total (s) | PSYS (J) |
| ------ | ----------- | -------------: | ----------: | ------------: | ------------: | --------: | -------: |
| b12977 | performance |          11.36 |       15.50 |          1.62 |          3.10 |     166.4 |    5,701 |
| b13676 | performance |           8.57 |       15.94 |          1.28 |          2.05 |     147.1 |    4,912 |
| b13676 | balanced    |           9.09 |       14.18 |          1.38 |          2.19 |     159.7 |    4,584 |
| b12977 | balanced    |          12.51 |       13.07 |          1.80 |          3.20 |     184.9 |    5,398 |

Both `powerprofilesctl launch --profile performance` holds released on
exit. Every sample matched its intended profile. The MSR limit stayed at
27 W throughout. The long-term MMIO limit varied between 19 and 27 W
during the holds and stayed at 19 W during both balanced blocks.
Temperature at the 95th percentile reached 83–85 °C during the holds and
79 °C on balanced. The downloads continued throughout.

**Use performance on AC for maximum throughput.** On b13676 the hold
raised median decode from 14.18 to 15.94 tok/s and saved 12.6 s (8%)
per block. The build change alone saved 25.2 s (14%) on balanced.
These four blocks do not separate the effects of changing power limits,
clock preferences and run order. Use the same profile for both sides
of each comparison and retest finalists under a performance hold.

## 16:33–16:36 · Why a new user request can lose the cache

The 9B GGUF wraps assistant messages from the current user turn in
`<think>` tags. With reasoning disabled these blocks are empty. When a
new user request arrives, the template omits the blocks from the previous
turn. OpenCode can send identical history and still lose cache reuse
starting at the first changed token. The hybrid model can also rewind to
a saved checkpoint before that token.

Replay requests 3–6 from the successful installed 9B session, preserving
the recorded tools and messages. Request 5 is the first after
`--continue`. Replay again with the same extra 12,288-word color list
(seed 159) inside an earlier test-file tool response. Limit generation
to eight tokens per request. Compare the embedded template and an edit
that keeps the blocks when thinking is explicitly off. Both runs used
b13676, batch 512, balanced, 19 W MMIO and 27 W MSR. Each cell represents
one replay of request 5.

| History  | Template | Prompt | Reused |    New |    TTFT |    PSYS |
| -------- | -------- | -----: | -----: | -----: | ------: | ------: |
| Original | Embedded |  4,303 |  2,354 |  1,949 |  6.86 s |   199 J |
| Original | Edited   |  4,319 |  4,002 |    317 |  1.76 s |    50 J |
| Longer   | Embedded | 16,597 |  2,354 | 14,243 | 45.90 s | 1,337 J |
| Longer   | Edited   | 16,613 | 16,296 |    317 |  2.21 s |    66 J |

In the embedded template, replace the condition
`loop.index0 > ns.last_query_index` with
`loop.index0 > ns.last_query_index or (enable_thinking is defined and not enable_thinking)`.
Use `--chat-template-file` for this model only. The first long input still
took 43–44 s with either template. The saving comes on the next user
request. The edited history costs 16 additional tokens here. Check live
tool calls and verified edits before adopting this change.

## 16:36–16:43 · Reversed Vulkan pair

Repeat the 15:50 paired recipe in the opposite order, installed build
first. Every sample again showed balanced with MMIO at 19 W and MSR at
27 W. The relative prefill gain survived the order reversal.

| Vulkan | Fresh 16,370 TTFT |      Decode | +259 TTFT | +643 TTFT | Eight requests |    PSYS |
| ------ | ----------------: | ----------: | --------: | --------: | -------------: | ------: |
| b12977 |          105.54 s | 13.40 tok/s |    3.53 s |    7.71 s |        225.8 s | 6,613 J |
| b13676 |           47.30 s | 13.42 tok/s |    1.67 s |    2.94 s |        150.1 s | 4,310 J |

Across both pairs, the first 16k token arrived in 47–50 s on b13676
and 100–106 s on b12977. The eight-request totals above include both
4k probes. On the fresh 16k request alone b13676 consumed 1,632 J
versus 3,413 J. Reuse counts matched the first pair exactly.

## 16:43–16:51 · SYCL at depth and a completed 9B retry

SYCL FP16 on the Arc GPU reached the first token in 33.54 s on the
16,370-token prompt, then 1.37 and 2.10 s on the two follow-ups. Decode
ran at 13.44, 13.66 and 13.54 tok/s. Power stayed balanced at 19 W MMIO
and 27 W MSR. This trial used 65,536 positions and batch 1024. The
preceding Vulkan runs used 139,264 positions and batch 512. Match
these settings before attributing the difference to the backend.

The corrected repetition guard allowed Qwen3.5 9B on Vulkan b13676
(batch 512) to finish both coding tasks. It passed all eight checks
but took 328 s and 23 requests. It repeatedly edited the CLI error
message and ran the same invalid input, ultimately making six edits
and 12 shell calls across the session. Faster prefill alone did little
for time to a correct change here. Prefer a model that can reach the
same result in fewer steps. Keep the 129 s installed result and this
one as individual outcomes, not an engine ranking.

## 16:51–17:03 · First challenger and thinking mode

[Ornith 1.5 9B Q4_K_M](https://huggingface.co/ornith-ai/Ornith-1.5-9B-GGUF/tree/abdd624b12ebf020b767fff532ff44fe552b28c3)
passed the direct file-read round trip on b13676 Vulkan. A fresh 4k
request took 9.96 s to start and decoded at 14.41 tok/s. The GGUF
already keeps the thinking delimiters in previous assistant turns.

I tried adding instructions to the 4B and 9B agents using the wrong
OpenCode field (`prompt`). The outgoing requests lacked those instructions.
The first 4B message history matched the earlier trial byte for byte
after JSON normalization. Treat both as repeats. The 4B again claimed
to have added a file without using the tools. The 9B passed after 23
requests in 357 s. The [agent system field](https://opencode.ai/config.json)
would be the relevant setting. The follow-up system instruction trials
were dropped. The 4B model is out of contention for coding.

With `--reasoning on --reasoning-budget 384` the original Qwen3.5 9B
passed the JavaScript check in 30.79 s and the two-turn change in
235.07 s and 13 requests. This also changed the provider to
`@opencode/ai/providers/openai-compatible` with
`compatibility.reasoningField = "reasoning_content"`, temperature 0.6,
top-p 0.95, top-k 20 and min-p zero. Captured requests confirmed
reasoning replay. The first request on resume reused only 2,580 tokens.
The earlier template edit applies only with thinking disabled.

### What the first 38 Qwen3.5 9B runs measured

Each row counts temporary server launches with the same Q4_K_M weights.
The initial installed-service baseline is separate. All 28 runtime runs
used direct requests to llama-server. The two replays sent saved OpenCode
requests directly. Only the eight agent attempts ran OpenCode itself.
A run can contain several requests. A test of 4k tokens in a 139,264
position allocation says little about performance or recall at 128k.

Defaults here are one slot, Arc GPU, flash attention, 139,264 positions,
Q4_0 K/V, reasoning off, no speculation and matching batch and microbatch.
“New” means b13676. “Installed” means b12977. The table groups related
conditions, including repeated measurements and unsuccessful attempts.

| Launches | Workload            | Conditions                                                                                                                  |
| -------: | ------------------- | --------------------------------------------------------------------------------------------------------------------------- |
|        6 | 4k                  | Installed and new Vulkan at batch 256, 512 and 1024                                                                         |
|        1 | 4k                  | New Vulkan at 1024 with performance hold                                                                                    |
|        2 | 4k                  | New Vulkan at 1024 with Q8_0/Q4_0 and Q8_0/Q8_0 K/V                                                                         |
|        2 | 4k                  | New Vulkan at 512, 65,536 positions, F16 vs Q4_0 K/V                                                                        |
|        1 | 4k                  | New Vulkan at 512 with `-t 1 -tb 4 --poll 0 --ctx-checkpoints 4 --cache-ram 0` together                                     |
|        1 | 4k                  | New Vulkan at 1024 with `--spec-type ngram-mod`                                                                             |
|        2 | 2k                  | New CPU only at 512, 65,536 positions, four P-cores vs eight cores, `--no-host`                                             |
|        2 | 4k                  | OpenVINO at 512, 65,536 positions, F16 vs Q4_0 K/V                                                                          |
|        2 | 4k                  | SYCL at 1024, 65,536 positions, Q4_0 vs Q8_0 K/V                                                                            |
|        4 | 4k and 16k          | Installed and new Vulkan at 512 in both orders                                                                              |
|        1 | 4k and 16k          | SYCL at 1024 with 65,536 positions                                                                                          |
|        4 | Sustained 4k        | Both Vulkan builds at 256 on balanced and performance                                                                       |
|        2 | Replayed resume     | New Vulkan at 512 with embedded and edited templates                                                                        |
|        3 | OpenCode JavaScript | Installed Vulkan at 256, new at 512 with thinking off and on                                                                |
|        5 | OpenCode coding     | Installed Vulkan at 256, new at 512 with an early termination, corrected retry, ineffective prompt override and thinking on |

Use published coding evaluations to decide which weights to try.
Use the local agent checks to detect broken tool use and score actual
changes, and the direct tests to understand runtime costs.

## 17:03–17:10 · Matched Arc settings

Both backends used b13676, 139,264 positions, batch and microbatch
1024, flash attention and Q4_0 K/V. Both logged 33/33 layers on the
Arc GPU. The two 4k probes are summarized by their median. Each 16k
probe is a single sample.

| Runtime | 4k TTFT | 4k tok/s | 16k TTFT | 16k tok/s | Eight requests |
| ------- | ------: | -------: | -------: | --------: | -------------: |
| Vulkan  |  9.17 s |    13.38 |  43.73 s |     12.52 |        147.0 s |
| SYCL    | 22.20 s |    14.92 | 102.80 s |     14.18 |        231.6 s |

Both profiles stayed balanced. The MMIO limit ranged from 19 to 27 W
during Vulkan and held at 19 W during SYCL. SYCL had higher decode
throughput, but processing the same history took much longer. Compared
with the 65,536-position SYCL run, the KV buffer grew from 576 to 1,224
MiB and the device compute buffer from 512 to 944 MiB. No layer fell
back to the CPU. The allocation sensitivity warrants investigation if
SYCL becomes competitive again. Use Vulkan for the long-context tests.

## 17:10 onward · Model selection

The December 23 shortlist uses provider-reported results to choose
weights for testing. Benchmarks differ in harness, prompting and
reasoning settings. No score in this table measures our GGUF with
OpenCode. In particular, Flint's published quantization experiment
simulates NVFP4, which tells us little about this IQ3 artifact.

| Model card                                                                               | Terminal-Bench 2.1 | SWE-bench Verified | Candidate GGUF                                                                                                           |    GB |
| ---------------------------------------------------------------------------------------- | -----------------: | -----------------: | ------------------------------------------------------------------------------------------------------------------------ | ----: |
| [Qwen3.5 9B in the Ornith comparison](https://huggingface.co/ornith-ai/Ornith-1.5-9B)    |               21.3 |               53.2 | Installed Q4_K_M                                                                                                         |  5.68 |
| [Ornith 1.5 9B](https://huggingface.co/ornith-ai/Ornith-1.5-9B)                          |               46.2 |               70.6 | [Q4_K_M](https://huggingface.co/ornith-ai/Ornith-1.5-9B-GGUF/tree/abdd624b12ebf020b767fff532ff44fe552b28c3)              |  5.78 |
| [MiniCPM5 15B-A2.5B](https://huggingface.co/openbmb/MiniCPM5-15B-A2.5B)                  |               50.2 |               68.4 | [Q4_K_M](https://huggingface.co/openbmb/MiniCPM5-15B-A2.5B-GGUF/tree/b88a7997e986940c7c55bb6f584ff73d2322ae66)           |  9.12 |
| [Flint 1.1](https://huggingface.co/RecursiveSI/flint-v1.1)                               |               64.5 |               76.6 | [UD-IQ3_XXS](https://huggingface.co/unsloth/flint-v1.1-GGUF/tree/3a53d35c54c9cc25c24d535df4d262e10ab04b33)               | 14.58 |
| [MiMo V2.6 Distill Qwen 9B](https://huggingface.co/XiaomiMiMo/MiMo-V2.6-Distill-Qwen-9B) |               37.1 |                  — | [Q4_K_M](https://huggingface.co/bartowski/MiMo-V2.6-Distill-Qwen-9B-GGUF/tree/4371da10c84fb26da3592d4cf312d24aa82b7b65)  |  5.84 |
| [Qwen4 35B-A3B](https://huggingface.co/Qwen/Qwen4-35B-A3B)                               |                  — |                  — | [UD-IQ3_XXS](https://huggingface.co/unsloth/Qwen4-35B-A3B-GGUF/tree/3260a77d6f04ad2a5b227b1915b6a1d148140fad/UD-IQ3_XXS) | 28.74 |

The first download queue favored models that could fit alongside the
desktop. The follow-up includes Qwen4. Its [second shard](https://huggingface.co/unsloth/Qwen4-35B-A3B-GGUF/blob/3260a77d6f04ad2a5b227b1915b6a1d148140fad/engram/README.md)
contains a sparse n-gram lookup table with 20.5B entries in IQ4_NL
(11.52 GB). Test CPU mapping with `-ot per_layer_token_embd=CPU` and
measure actual reads. This is separate from caching the routed experts
and from using an n-gram draft for speculative decoding.

## 17:10–17:33 · Ornith in OpenCode

Same 139,264 positions, Vulkan b13676, Q4_0 K/V, batch 512. The 9B
Ornith GGUF passed the JavaScript check and the two-turn change with
thinking off. The JavaScript program first failed twice on an undefined
`Range`, then computed the right sum. Reusing the earlier assistant
turns worked without a custom template. Request 8, the first on resume,
reused 4,778 of 4,907 tokens and had 0.77 s TTFT.

| Mode                                   | JavaScript                     | Edit and resume | Requests | Original checks | CLI checks |
| -------------------------------------- | ------------------------------ | --------------: | -------: | --------------: | ---------: |
| Thinking off                           | Correct after retries, 29.00 s |        130.28 s |       10 |             4/4 |        4/4 |
| 384-token reasoning budget per request | Wrong sum, 21.05 s             |      1,155.62 s |       24 |             4/4 |        0/4 |

The second row used the same reasoning replay and sampler as the
bounded Qwen trial. It omitted the common multiples in the JavaScript
probe. During the resumed change it confused `transform_jsonl` with
`jsonl_transform` and spent several turns investigating the import.
A broad search inside the isolated environment returned about 51 KB.
Request 17 processed 21,826 new tokens and took 99.33 s to start
reasoning and 132.44 s to the first visible output. The resulting CLI
exited 1 on all inputs. Publishing a success based on the OpenCode
process exit would have been wrong.

The search also exposed paths to earlier fixture results in read-only
Nix store copies of the repository. Treat this attempt separately.
Subsequent agent runs mount only the relevant Nix runtime closures.
A sandbox check found no existing copies of the target Python module.
The three proposed system-instruction retries were canceled before
launch. Continue with the stronger models and check the effect of
limiting large tool outputs.

## 17:33–17:35 · Bounded OpenCode tool output

Use the non-thinking Ornith setup above. Write 1,200 lines to a synthetic
build log, placing the only error and its incident ID on line 974.
Require `cat build.log` as the first shell call, allow a follow-up
search if truncated and require the exact ID. Both agents returned the
correct ID. In both runs the initial prompt had 2,419 tokens and the
second request reused 2,446 tokens.

| OpenCode tool output                                 | First tool bytes | First new tokens | Follow-up                    | Total new tokens after tools |
| ---------------------------------------------------- | ---------------: | ---------------: | ---------------------------- | ---------------------------: |
| `{"tool_output":{"max_bytes":8192,"max_lines":200}}` |            8,366 |            1,750 | Targeted grep, 30 new tokens |                        1,780 |
| Default                                              |           51,306 |           10,344 | None                         |                       10,344 |

The tool output includes truncation markers. The smaller limit saved
8,564 tokens (83%) at the cost of one additional tool call. Whole-session
times were 42.08 s and 41.53 s. Concurrent builds and memory pressure
affected the first run, which spent 19.35 s on initial prefill versus
9.00 s for the same input later. Treat this as a context saving.
The runtime queue now waits for competing memory pressure to subside
before starting new throughput or depth tests.

### Compaction budget

[OpenCode 2.5.0's ceiling calculation](https://github.com/anomalyco/opencode/blob/v2.5.0/packages/core/src/session/compaction.ts#L1225-L1233)
reserves the greater of 16,000 tokens and 15% rounded down for windows
of at least 32,000 tokens with no buffer override. Assuming the advertised
context is also the input window, these are the automatic ceilings before
accounting for the initial system instructions and tool schemas.

|  Window | Default ceiling |
| ------: | --------------: |
|  32,768 |          16,768 |
|  65,536 |          49,536 |
|  98,304 |          82,304 |
| 131,072 |         111,412 |
| 139,264 |         118,375 |
| 163,840 |         139,264 |

An advertised 128k profile can compact before a conversation reaches
128k. Try 163,840 positions for the dense finalist and verify the
server processes actual long inputs. Check the client separately.

## 17:35–17:45 · b13676 package and template check

Run the upstream Vulkan release from a temporary Nix derivation using
`autoPatchelfHook`, with the same Mesa host driver. This still uses the
upstream binaries. For Qwen3.5 9B use the
[pinned tokenizer template](https://huggingface.co/Qwen/Qwen3.5-9B/blob/c202236235762e1c871ad0ccb60c8ee5ba337b9a/chat_template.jinja)
with the history fix above. Use 139,264 positions, batch and microbatch
512, Q4_0 K/V and reasoning disabled.

- Fresh 16,370 input took 53.18 s to first token and decoded at 11.94 tok/s.
- In the separate 16k resume replay, requests 4–6 reused 16,106 of
  16,289, 16,296 of 16,613 and 16,620 of 16,851 tokens. TTFT was 1.26,
  2.38 and 1.83 s respectively.
- Both live OpenCode edits passed in 16 requests and 285 s. Concurrent
  builds drove memory pressure up to 16.4% full over 10 s during the
  session. Use the matched pairs above for speed comparisons.

The template change preserves the serialization of previous turns.
It does not add behavioral instructions. The source-built package
and the actual router path still need separate checks.

## 17:45–18:09 · Ornith at increasing depth

Run Ornith 1.5 9B Q4_K_M under a performance hold, with b13676
Vulkan from the temporary Nix derivation. Use 163,840 positions, Q4_0
K/V, batch and microbatch 512, one slot and thinking off. The server
allocated 1,440 MiB of KV. Use greedy sampling for the retrieval checks.

Start with a fixed sequence of randomly chosen words. Insert one
labeled record at the beginning and two more each time the input
grows. Ask for the codes belonging to three named components, including
the earliest record and one from the new segment. Count each requested
value returned. For example, at 64k the requested components were
`header`, `runner` and `fork`. The middle answer was the code for
`trace`. Each question has a different set of distractors. This is a
small check for retrieval failures, not an accuracy estimate.

After each answer, append two requests targeting 128 and 512 new
input tokens respectively, each with a 96-token answer. For the next
depth, extend the original records and reuse the previous common prefix.
Retrieval TTFT includes processing the new segment. All twelve completed
requests logged `truncated = 0`.

|  Input | Reused | Retrieval | Retrieval TTFT | Small TTFT | Small decode | Larger TTFT | Larger decode |
| -----: | -----: | --------: | -------------: | ---------: | -----------: | ----------: | ------------: |
| 15,993 |      0 |       3/3 |        48.80 s |     3.21 s |   7.52 tok/s |      3.24 s |    9.77 tok/s |
| 32,407 | 15,481 |       3/3 |        77.16 s |     1.74 s |  13.13 tok/s |      4.00 s |    7.64 tok/s |
| 63,668 | 31,895 |       2/3 |       316.61 s |     1.50 s |   8.33 tok/s |     13.78 s |    6.85 tok/s |
| 95,699 | 63,156 |       2/3 |       359.11 s |     1.99 s |   5.47 tok/s |      7.72 s |    8.78 tok/s |

The final request reached sampler initialization at **127,729** input
tokens with a 95,187-token checkpoint. Sustained memory pressure tripped
the guard before the answer finished. No recall or generation result at
128k. At shutdown 5.94 GiB was available, disk swap use was zero and
10-second full memory PSI was 31.35%. The power hold released as expected.

Concurrent builds were active. The profile stayed on performance while
the observed MMIO limit ranged from 22 to 27 W. Do not rank speed from
this run. The server did retain the prefix through 96k, but the model
missed requested records before hitting any context limit. Compare the
same records at Q8_0 and check a longer coding session separately.

## 18:13–18:15 · Client overhead

With an isolated OpenCode 2.5.0 home, root `AGENTS.md`, the installed
38 skills and no MCP servers, Qwen3.5 9B's template and tokenizer
counted 12,376 tokens for the first coding request. Denying only
`execute` exposed 29 tools instead of 12 and raised this to 16,246.
A direct-tool subset with eight tools, including no skill discovery,
used 6,531. Stop here on client configuration. Use the same isolated
agent for comparing actual coding behavior.

## 18:19–18:28 · MiniCPM5 and the Vulkan expert cache

MiniCPM5 15B-A2.5B Q4_K_M verified against the pinned
`658e7b698a9ad0a7bd061b9a676a48c5c6acc0cf8bb98e327d6b3c8b306cf523`
SHA-256. Use upstream b13676 on Arc, 65,536 positions, batch and
microbatch 512, Q4_0 K/V, reasoning off, performance hold and
`-cmoe --no-repack --moe-cache-mib 1536 -lm mmap --no-warmup`.
Force `LLAMA_MOE_CACHE_DIRECT_IO=1`. Record the host expert accesses
with `LLAMA_MOE_CACHE_TRACE`. Drop only the private GGUF's clean pages
with `POSIX_FADV_DONTNEED` before launch.

**First load interrupted.** The server read 9,156 MiB before the first
request. The direct I/O override applies to expert uploads. It does
not prevent [eager mapping at startup](https://github.com/ggml-org/llama.cpp/blob/b13676/src/llama-model.cpp#L2049-L2058).
Concurrent work was active. Host disk swap rose from zero to 1.86 GiB
within one sampling interval. The guard stopped the server. Subsequent
tests use a transient systemd scope with `MemorySwapMax=0`,
`OOMPolicy=kill` and an explicit job memory limit. A second host-wide
guard samples every 250 ms, independently of GPU and energy telemetry.
It stops on growth of over 128 MiB of disk swap or 1.5 GiB of total
swap, under 2.8 GiB available, full 10-second memory PSI at 24% or
higher, or loss of AC. These are stop triggers, not hard host limits.

**Retry in a 6 GiB scope.** The server confirmed 7,826.25 MiB of host
experts, a 1,534.50 MiB Vulkan cache and direct I/O using eight reader
threads. It made an exact `read_file` call and returned the marker from
the result. Disk swap decreased from 0.85 to 0.82 GiB. Keep this as a
capability check since a source build was running.

|    Load |        Input |  Generated |         Small-batch hits | Direct reads reported by llama.cpp |               Decode |
| ------: | -----------: | ---------: | -----------------------: | ---------------------------------: | -------------------: |
| 37.11 s | 235 then 293 | 32 then 16 | 11,650 / 20,336 (57.29%) |                         26,395 MiB | 2.63 then 3.49 tok/s |

The process read counter increased by 11,349 MiB during load and
11,896 MiB afterward. The host NVMe read counter rose by 25,924 MiB
over the sampled span, including unrelated work. These counters have
different scopes. The engine's total includes initialization and
prefill and cannot be divided by 48 to estimate steady decode I/O.

## 18:36–18:44 · Source build and router

[Runtime PR #27582](https://github.com/agentydragon/ducktape/pull/27582)
builds b13676 from source with nixpkgs' Vulkan flags. The first build
attempt tried to fetch Shaderc from CMake. Supply the four upstream
archives as fixed-output derivations, set `GGML_VULKAN_SHADERC_SOURCE_DIR`
and compare the manifest with the one in the source tree. The server
reports b13676 at `d5a02350c`. All 62 enabled upstream tests and the
Rugged provisioner test passed. Two pre-existing profile checks assumed
a different command-line format and an older set of artifacts. After
updating those assertions all nine expressions matched their expected
values. Evaluating the file alone prints both values even on mismatch.

A temporary router used the actual evaluated command with a different
loopback port, the installed preset and private copies of the 4B and
9B weights. It listed eight unloaded profiles, loaded the 4B by alias,
passed the tool call and result check and returned to zero loaded
models on request. The system service was left in place.

Two performance holds ended at the new host swap-growth trigger. In
both cases disk swap use did not increase. The source-built server
completed a 4,081-token Qwen3.5 9B request at 11.08 s TTFT and 14.99
tok/s before the interrupted 16k probe. The 3 GiB MiniCPM5 expert
cache with mmap stopped at startup. Neither qualifies as a matched
comparison. Wait for more headroom and try direct model loading to
avoid populating a second copy in the page cache.

## 18:48–19:09 · Runtime merge and startup I/O

[PR #27582](https://github.com/agentydragon/ducktape/pull/27582)
merged at `799cabbe37`. The running router still used the older package
when checked after merge. The experiments can run the new binary directly
without a NixOS switch. A 9B direct-load attempt stopped at 24.5% host
memory PSI (full, 10 s). A 3 GiB MiniCPM5 cache with direct expert reads
stopped at 1.52 GiB of extra host swap. Neither increased disk swap.
The queue now also checks the guard log after server shutdown in case the
client saw a connection error first.

There are three separate storage questions.

- [Basalt requires Blackwell and CUDA](https://github.com/jesdga95/basalt#requirements).
  On the [two 5090s](../../../wyrm2/runs/2026_12_15_basalt_long_agents/README.md#findings)
  split mode kept all 10,240 experts in VRAM. SSD access to Qwen4's
  separate n-gram lookup table saved RAM. Test that table separately on Arc.
- Opening a file can populate Linux's page cache before inference. b13676
  [decides whether to prefetch](https://github.com/ggml-org/llama.cpp/blob/b13676/src/llama-model.cpp#L2049-L2058)
  using total RAM and non-lazy weight bytes. A file can pass that check
  when other work or a cgroup leaves much less space. For the next two
  cache trials only, build the Nix package with the first argument of
  `ml.init_mappings` forced to false. All 62 enabled upstream tests passed.
  This experiment lives outside the merged package.
- During inference the expert cache can read misses from mapped pages or
  directly from disk. Compare these with resident inference. At each
  request sample the NVMe read counter before sending, at the first
  streamed output and at the end. Host counts include competing traffic.

## 19:09–19:11 · MiniCPM5 with a 3 GiB direct expert cache

One performance hold, Q4_K_M weights, 65,536 positions, Q4_0 KV, flash
attention and batch/microbatch 512. Use the build above with
`-cmoe --no-repack --moe-cache-mib 3072 -lm mmap --no-warmup` and
`LLAMA_MOE_CACHE_DIRECT_IO=1`. Advise Linux to discard cached pages
of this private GGUF before launch. The server opened the file with
direct I/O and used 8 reader threads. Its 3,071 MiB device cache covered
7,826 MiB of host experts. The scope peaked at 7,444 MiB under an 8 GiB
limit. Host memory PSI reached 15.69%. Startup took 12.82 s.

| Request   | Input / cached | Output |   TTFT | Decode tok/s | Server read MiB to first output | Server read MiB after first output |
| --------- | -------------: | -----: | -----: | -----------: | ------------------------------: | ---------------------------------: |
| Fresh     |        493 / 0 |     64 | 6.30 s |         4.43 |                           4,193 |                              6,710 |
| Follow-up |      686 / 556 |     64 | 1.69 s |        12.78 |                           1,837 |                              2,692 |
| Tool      |        235 / 2 |     32 | 1.94 s |        10.09 |                           2,074 |                              1,485 |
| Result    |      293 / 249 |     16 | 1.37 s |        10.14 |                             870 |                                683 |

The tool round trip passed. Values are deltas of the server's
`/proc/PID/io` read_bytes, rounded to MiB at sample time. The NVMe
device logged 6,965 and 2,770 MiB over the first two decode intervals.
Small batches hit 79.91% of their expert lookups. The engine reported
27,402 MiB uploaded. Replaying the 174 small-batch tokens with
[llama.cpp's cache simulator](https://github.com/ggml-org/llama.cpp/blob/b13676/scripts/moe-cache-tune.py)
and zero CPU share estimates 27,940 MiB uploaded with a 3 GiB cache and
10,973 MiB with 5 GiB. Physical
reads and throughput need separate measurements. Check resident weights before trading another
2 GiB for fewer misses.

## 19:11–19:28 · Shared GPU memory and admission checks

After the 3 GiB direct run exited, `/proc/meminfo` showed about 0.6 GiB
of GPUActive and 4.6 GiB of GPUReclaim. On Rugged's Linux 7.3.8,
[TTM returns pages to a reusable pool](https://github.com/torvalds/linux/blob/v7.3/drivers/gpu/drm/ttm/ttm_pool.c#L339-L376).
[MemAvailable](https://github.com/torvalds/linux/blob/v7.3/mm/show_mem.c#L32-L70)
does not include that pool. Track both counters. GPU memory can also
be absent from the job's cgroup usage. Host stops remain essential.

- At 19:24 the mapped-read comparison started with 12.61 GiB available
  and just 0.07 GiB in GPUReclaim. Same 3 GiB cache and startup change,
  but `LLAMA_MOE_CACHE_DIRECT_IO=0`. The process reported direct reads
  off. Host swap grew 1.54 GiB in 17 seconds and the guard stopped it
  before an answer. Cannot rank the two paths by throughput.
- At 19:27 an isolated b13676 router read the new Nix preset with
  Qwen3.5 9B, batch and microbatch 512 and the pinned history template.
  All ten Nix checks passed and the built template matched the replay
  file byte for byte. At launch 12.23 GiB was available with 2.32 GiB
  of GPUReclaim. The model loaded but the guard stopped the first tool
  request after 1.52 GiB of swap growth. In one sample the host showed
  7.60 GiB GPUActive and the test cgroup reported just 1,833 MiB.
  The user running the disposable router could read the two test models.
  Some untested artifacts owned by the system service failed its metadata
  probes. Do not infer that every profile loaded.

Disk swap use fell slightly during both attempts. With the compressed
swap device nearly full, wait for at least 1.55 GiB of space there
before the next router replay. Try direct model loading to reduce
page-cache traffic. The in-run stop thresholds still use raw
MemAvailable, swap growth and pressure.

## 20:06–20:11 · Qwen3.5 through the Nix router

After other builds released RAM, repeated the router test twice. Use
`load-mode = dio` with the private Qwen3.5 9B file to avoid filling the
page cache while reading model weights. Same template, 139,264 positions,
Q4_0 K/V, flash attention, one slot and thinking off. Both runs stayed
on balanced with the 19 W MMIO limit. The earlier failed run had less
headroom, so these runs cannot isolate the effect of direct loading.

| Batch and microbatch | Model load | First tool TTFT including load | 4k resume | 16k resume | Peak memory PSI |
| -------------------: | ---------: | -----------------------------: | --------: | ---------: | --------------: |
|                  512 |    29.06 s |                        33.26 s |    2.04 s |     3.15 s |          11.50% |
|                  256 |     6.82 s |                         9.22 s |    3.24 s |     3.01 s |           8.85% |

In each case the alias loaded one model, the tool round trip passed,
the router replay reused 4,002 of 4,319 tokens and 16,296 of 16,613
tokens on request 5, and all eight profiles were unloaded after the
explicit unload. The 16k resume processed 317 tokens. No consistent
batch advantage here. Keep 256. The cold load times varied too much
to rank startup performance by batch size.

[PR #27600](https://github.com/agentydragon/ducktape/pull/27600)
pins the Qwen3.5 9B template and enables direct loading for that profile.
The template built by Nix matched the tested file byte for byte. All ten
Nix checks passed and every rendered preset section matched the batch-256
replay after substituting the two private model paths. No system switch.

For further GPU trials allow at most half the idle GPUReclaim pool
(up to 3.5 GiB) toward the start threshold. The CPU test gets no credit.
Continue monitoring raw available memory, swap growth and pressure.

## 20:13–20:17 · MiniCPM5 resident on Arc

Use the merged Nix b13676 package with MiniCPM5 15B-A2.5B Q4_K_M,
flash attention, Q4_0 K/V, one slot, batch and microbatch 512, thinking
off, performance hold and `-lm dio`. All 29 layers offloaded. Vulkan
model buffers used 8,545 MiB and the host buffer used 143 MiB. No expert
cache. At 65,536 positions disable warmup as in the direct expert
comparison. The device KV allocation was 504 MiB. Load took 11.81 s.
The input counts matched the 3 GiB trial, including cache hits.

| Request    | Output | Resident TTFT | Resident decode | 3 GiB expert cache TTFT | 3 GiB expert cache decode |
| ---------- | -----: | ------------: | --------------: | ----------------------: | ------------------------: |
| 493 tokens |     64 |        0.68 s |     34.79 tok/s |                  6.30 s |                4.43 tok/s |
| 686 tokens |     64 |        0.34 s |     46.54 tok/s |                  1.69 s |               12.78 tok/s |
| Tool       |     32 |        0.41 s |     46.76 tok/s |                  1.94 s |               10.09 tok/s |
| Result     |     16 |        0.41 s |     46.70 tok/s |                  1.37 s |               10.14 tok/s |

The tool round trip passed. Server reads measured 9,349 MiB at load
and 9,350 MiB at shutdown. The host NVMe read counter rose by 10 MiB
during each of the first two decode intervals. The machine was under less memory pressure
during the resident run. Both trials had competing activity and the expert
cache run used the temporary startup modification above.

At **131,072 positions**, KV took 1,008 MiB. Load with warmup took
24.29 s. Host memory PSI reached 21% during startup. The tool round trip
passed. Each throughput response generated 96 tokens.

| Input | Reused |   TTFT |      Decode |
| ----: | -----: | -----: | ----------: |
|   493 |      2 | 0.62 s | 47.20 tok/s |
| 4,078 |      6 | 5.41 s | 42.81 tok/s |
| 4,303 |  4,173 | 0.41 s | 41.86 tok/s |
| 4,912 |  4,398 | 1.04 s | 42.89 tok/s |

The first run started with 6.23 GiB GPUReclaim. Two seconds later
GPUReclaim was zero and GPUActive had risen from 0.74 to 9.51 GiB.
For further resident MiniCPM5 runs allow half of that pool up to 5 GiB
toward startup. Check actual history and coding before recommending it.

## 20:19–20:33 · MiniCPM5 coding and retrieval

Reuse one resident server with the preceding 131,072-position settings.
When the previous allocation left at least 8 GiB GPUReclaim, allow up
to 60% of the pool, capped at 5.5 GiB, toward the startup threshold
only with 10 GiB available, 19 GiB combined and 3 GiB free compressed
swap. This run began with 10.58 GiB available and 9.59 GiB GPUReclaim.
It took 10.29 s to load. Performance mode throughout, MMIO 22–27 W.

- **JSON Lines and CLI** passed all eight checks in 44.04 s with 13
  requests. Both turns ran in the same isolated OpenCode session.
- **Fleet billing** started from a fresh seven-file checkout. The first
  request asks for a fix to interval totals including overlapping, nested
  and duplicate records, without enumerating minutes. The second asks
  for a keyword-only threshold, matching CLI flag and error handling.
  Preserve the tests and independently check the final files.
- With temperature 0.2, top-p 0.95 and seed 753, the model fixed the
  original calculation. Public checks and the hidden default, large
  integer and empty-input cases passed. It kept issuing identical
  successful writes to `fleet/windows.py`. The repetition guard stopped
  it in the first turn at 15 requests and 106.40 s. Score the session
  incomplete. It never received the second request.

Used the same direct retrieval recipe as Ornith, with the MiniCPM5
tokenizer. All nine completed requests reported zero truncation.
The small and larger follow-ups processed 131 and 516 new tokens.

|  Input | Reused | Retrieval | Retrieval TTFT | Small TTFT | Small decode | Larger TTFT | Larger decode |
| -----: | -----: | --------: | -------------: | ---------: | -----------: | ----------: | ------------: |
| 15,992 |      2 |       3/3 |        46.23 s |     0.95 s |  30.37 tok/s |      3.32 s |   31.89 tok/s |
| 32,403 | 15,962 |       3/3 |       105.23 s |     1.30 s |  26.91 tok/s |      4.15 s |   26.50 tok/s |
| 63,661 | 32,372 |       3/3 |       327.26 s |     2.14 s |  12.32 tok/s |      7.94 s |   17.22 tok/s |

The 96k request had processed about 8,192 new tokens when host memory
PSI reached 24.01%. The guard stopped the server. At that point 8.79 GiB
was available and disk swap had decreased. The 64k result establishes
retrieval on this probe. It does not show the model can reliably edit
code after that much history.

[PR #27600](https://github.com/agentydragon/ducktape/pull/27600) merged
at `6872a3daa5`. Verified both files on devel and confirmed the live
service still had the older runtime and preset at 20:18.

## 20:33–20:43 · Fleet billing on the dense models

Same task, independent verifier, isolated OpenCode 2.5.0, direct tools,
8 KiB / 200-line tool output limits, seed 753, temperature 0.2 and
top-p 0.95. Allow up to 16 steps per user turn and 24 model requests
across the session. Use the Nix b13676 package on Vulkan in performance
mode, Q4_K_M weights, Q4_0 K/V, batch and microbatch 512, one slot,
thinking off and `-lm dio`. Ornith used 163,840 positions with its
embedded template. Qwen3.5 used 139,264 with the stable history template.

| Model         | Wall time | Requests | Last verified state                                                                     |
| ------------- | --------: | -------: | --------------------------------------------------------------------------------------- |
| Ornith 1.5 9B |  308.69 s |       24 | Public checks failed. Only test integrity and empty input passed.                       |
| Qwen3.5 9B    |  229.37 s |       24 | Public checks and all CLI cases passed. The Python API accepted a positional threshold. |

Both received the second request. Both hit the request cap while still
making tool calls. Score the files actually present at the limit. Ornith
set the running end to at least the new interval's end before subtracting,
making every length zero. Qwen3.5 correctly merged intervals and rejected
negative values. Its signature was `totals(lines, minimum=0)` rather than
the requested `totals(lines, *, minimum=0)`. Neither passed the full task.
The earlier, simpler JSON Lines change did not expose this difference.

## 20:46 · Published coding evidence

Stop local agent trials. The MiniCPM5 retry with the publisher's
non-thinking sampler stopped after six completed requests and has no
score. The two local fixtures document concrete integration and failure
cases. A single observed success or failure cannot rank model ability.
Use matched external evaluations to choose candidates. Spend laptop
time on load, memory, I/O, tool format, prompt reuse and throughput at
depth. The following comparisons are separate because the harness,
benchmark generation and reasoning settings change the results.

### Independent coding evaluations

| Model                                                                                                                       | Terminal-Bench 4.1 | FrontierCode-AA 2.0 |
| --------------------------------------------------------------------------------------------------------------------------- | -----------------: | ------------------: |
| [Muse Glimmer 1.5 30B](https://artificialanalysis.ai/articles/meta-muse-glimmer-1-5)                                        |              34.8% |               26.2% |
| [Qwen4 35B-A3B](https://qianwen-res.oss-cn-beijing.aliyuncs.com/qwen4-35ba3b/score.png)                                     |              21.2% |               16.1% |
| [Inkling 2 Mini](https://qianwen-res.oss-cn-beijing.aliyuncs.com/qwen4-35ba3b/score.png)                                    |               5.6% |               15.1% |
| [MiniCPM5 15B-A2.5B](https://cdn.sanity.io/images/6vfeftx9/articles/0188cf4902dc597d2d15aed0af750984393a62d3-2432x3428.png) |                 0% |                  3% |

[Qwen credits Artificial Analysis for both scores](https://huggingface.co/Qwen/Qwen4-35B-A3B#benchmark-results).
The [MiniCPM5 article](https://artificialanalysis.ai/articles/openbmb-s-minicpm5-15b-a2-5b-scores-the-highest-of-any-open-weights-model-under-4b-active-parameters)
reports rounded scores. The December 24 review added Muse Glimmer 1.5.
[Meta's table](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B-GGUF#benchmarks)
gives 34.9% on Terminal-Bench. Use the evaluator's 34.8% above.
Meta also reports 74.1 vs 63.0 for Qwen4 on DeepSWE 1.1 with the
same mini-swe-agent v2 harness and xhigh setting.

Artificial Analysis reports 74.5k output tokens per Intelligence
Index task for [Muse](https://artificialanalysis.ai/models/muse-glimmer-1-5)
and 278k for [Qwen4](https://artificialanalysis.ai/models/qwen4-35b-a3b),
both at xhigh. MiniCPM5 averaged 84k at the time of its report.
These are multi-step totals across the index. They help explain why
a dense, slower model deserves a trial. They cannot predict time to
finish a particular edit or measure quality with local KV quantization,
3-bit weights or thinking disabled.

### Within each publisher's harness

- [OpenBMB](https://huggingface.co/openbmb/MiniCPM5-15B-A2.5B)
  tested MiniCPM5 and Qwen3.5 9B in thinking mode with mini-swe-agent
  2.4.6. MiniCPM5 led on Terminal-Bench 2.1 (50.2 vs 29.2),
  SWE-bench Verified (68.4 vs 59.8) and SWE-bench Pro Verified
  (52.2 vs 35.2). Qwen3.5 led on LongBench v2 128K (56.1 vs 51.1).
  The speed advantage measured on Rugged makes MiniCPM5 interesting
  even if Qwen4 and Flint prove too large.
- [Ornith](https://huggingface.co/ornith-ai/Ornith-1.5-9B) reports
  46.2 vs 21.3 for Qwen3.5 9B on Terminal-Bench 2.1 and 70.6 vs 53.2
  on SWE-bench Verified. The different Qwen3.5 baselines illustrate
  why sorting all models by a single column above is unreliable.
- [Recursive](https://huggingface.co/RecursiveSI/flint-v1.1) reports
  pass@1 averaged over five attempts for Flint 1.1, with Terminus 2 on
  Terminal-Bench 2.1 (64.5) and mini-swe-agent on SWE-bench Verified
  (76.6). On 200 coding tasks in each of six harnesses it reports
  91.0–93.5% solved. Keep Flint a priority. The simulated NVFP4 result
  cannot establish how the downloaded UD-IQ3_XXS performs.

### Evidence closer to the quantized laptop setup

[SLM Gauntlet](https://github.com/TysAIs/slm-gauntlet/blob/42ad9cae4bbcadb3e9e4bae9f8549e8a66471758/SCOREBOARD.md)
compares both dense 9B models at Q4_K_M. On the 320-task screen with
32,768 positions and Q4_0 KV, Qwen3.5 scored 86.2 and Ornith 83.9.
With Q8_0 KV they scored 84.5 and 83.1. On a separate 25-task battery
with roughly 92k-token prompts, they passed 16 and 15 respectively.
The [method](https://github.com/TysAIs/slm-gauntlet/blob/42ad9cae4bbcadb3e9e4bae9f8549e8a66471758/README.md)
disables thinking. Only ten tasks in the short screen are specifically
coding. These small differences give little reason to switch the
installed dense model for non-thinking use. KV precision and benchmark
quality do not have a simple monotonic relationship here.

[Superbash](https://www.superbash.ai/benchmarks/qwen-4-35b-a3b-local-ud-iq3-xxs/)
tried Qwen4's exact quant family on a MacBook. The small set of browser
app examples cannot establish retention of coding benchmark performance.

## 20:48–20:50 · MiniCPM5 with Q8_0 KV

Repeat the 131,072-position MiniCPM5 direct server screen with both K
and V at Q8_0. Under a performance hold, the device KV buffer grew
from 1,008 to 1,904 MiB. The 4,078-token input took 5.64 s to first
token at 41.29 tokens/s decode. After 15,992 tokens, the next 131 and
516 input tokens took 0.80 and 2.56 s, at 34.06 and 33.22 tokens/s
decode. A host memory pressure reading of 25.44% stopped the 32k
request. The higher precision costs 896 MiB and has no demonstrated
speed benefit. Keep Q4_0 for the next depth measurements.

## 20:51–20:59 · Nix server and MiniCPM5 batch sizes

Use b13676 from Nix with `-lm dio`, all layers on Vulkan, one slot,
flash attention, Q4_0 K/V and 128 generated tokens per request.
Send 4k, 16k and 4k prompts with cached extensions at each depth.
Restart the server between rows.

| Model      | Positions | Batch and microbatch | Profile     | First and last 4k TTFT | 16k TTFT | 16k decode | Cached TTFT at 16k | Cached decode at 16k |
| ---------- | --------: | -------------------: | ----------- | ---------------------- | -------: | ---------: | ------------------ | -------------------- |
| Qwen3.5 9B |   139,264 |                  512 | balanced    | 11.77 / 10.60 s        |  61.67 s |      12.78 | 1.78 / 3.78 s      | 10.03 / 11.29        |
| MiniCPM5   |   163,840 |                 1024 | performance | 6.25 / 7.38 s          |  44.74 s |      30.86 | 0.90 / 2.64 s      | 28.16 / 28.86        |
| MiniCPM5   |   163,840 |                  512 | performance | 8.20 / 6.18 s          |  43.09 s |      30.02 | 0.96 / 2.20 s      | 31.65 / 31.79        |

Decode rates are tokens/s. The tokenizer and chat template change the
follow-up lengths. Qwen processed 259 and 643 new tokens, MiniCPM5
130 and 514. The 16k inputs were 16,370 and 16,366 tokens.
The balanced run stayed at a 19 W MMIO limit. The performance runs
spanned 19–24 and 19–27 W respectively. Maximum observed memory
pressure was 18.01%, 17.44% and 5.66%. Competing work included Nix
evaluation. Do not infer a package regression or a precise model speed
ratio from these rows. There is no consistent case for batch 1024.
Keep 512 for MiniCPM5.

## 20:59–21:00 · MiniCPM5 through the Nix router

[PR #27609](https://github.com/agentydragon/ducktape/pull/27609)
keeps all layers resident, uses direct I/O
on load, and allocates 1,260 MiB of KV. Use the generated preset with
only the path to the digest-verified GGUF substituted. A separate router
on loopback reported all nine entries unloaded. Requesting the new
alias loaded only MiniCPM5. The first call took 23.04 s to start,
including load. The tool result passed. With a performance hold, a
4,078-token prompt started in 6.79 s at 35.64 tokens/s decode. The
next request reused 4,173 of 4,303 tokens and started in 0.595 s at
34.34 tokens/s. Unloading restored the initial state.

All 11 Nix profile checks and the provisioner test passed. The old
preset is a byte-for-byte prefix of the new one. Both launchers built.
Home Manager exposes the new selector only with the router enabled.
The selector is opt-in. Applying the change provisions a new 9.12 GB
model even if it is never selected.

## 21:01 · Qwen4 quantization evidence

[Bartowski's Qwen4 sweep](https://huggingface.co/bartowski/Qwen4-35B-A3B-GGUF/blob/main/perplexity.md)
compares 100 chunks of wiki.test.raw against BF16 with b12969. Mean KL
divergence was 0.0586 for Q4_K_M, 0.1291 for Q3_K_M and 0.1705 for
IQ3_XXS. This is a reason to consider a larger quant if memory permits.
It measures next-token distributions on text. It cannot predict how many
coding tasks Unsloth's different UD-IQ3_XXS will solve.

## 21:01–21:16 · Growing a cached conversation

Use the MiniCPM5 160k settings above directly on b13676. Hold
performance mode. Append about 16k of deterministic color names per
stage, ask for a numbered list and generate 96 tokens at temperature
zero with EOS ignored. Append another 132 then 516 input tokens and
generate 96 tokens each. Measure the actual prompt and cache counts
from the API. This tests the cost of processing history, with no scoring
of the generated text.

| Occupied prompt | Cached before extension | TTFT for extension | +132 TTFT | +132 tok/s | +516 TTFT | +516 tok/s |
| --------------: | ----------------------: | -----------------: | --------: | ---------: | --------: | ---------: |
|          16,386 |                       0 |            38.68 s |    0.88 s |      33.26 |    2.60 s |      33.41 |
|          32,771 |                  17,319 |            82.53 s |    1.26 s |      25.91 |    3.69 s |      26.27 |
|          49,155 |                  33,704 |           133.26 s |    1.71 s |      20.45 |    5.71 s |      21.93 |
|          65,539 |                  50,088 |           175.45 s |    2.15 s |      19.75 |    7.18 s |      19.89 |
|          81,923 |                  66,472 |           227.11 s |    2.78 s |      16.50 |    8.77 s |      17.32 |

Save the slot with the llama.cpp server API after each stage. The
host pressure guard stopped two extensions at 26.90% and 25.35%.
Restart once pressure subsides. The first restart loaded 50,088 tokens
from 405 MB in 183 ms after server startup. This preserved the entire
cached prefix for the next request. The client must send a matching
prefix to benefit. The daily router does not save these files.

## 21:07–21:16 · MiniCPM5 merged and cached

[PR #27609](https://github.com/agentydragon/ducktape/pull/27609)
merged as `f9f3c08d5d40`. Verified all four files on devel. The
running router still used the old configuration at 21:08. The new
blob was absent. Created a copy-on-write clone as the service user,
verified its full SHA-256 against the manifest and published the
9,115,883,936-byte file without replacing existing objects. The
provisioner can use its offline cache path on the next activation.

## 21:17–21:49 · MiniCPM5 past 96k

Resume with the same model, slot and performance settings. The 98,307
token request reused 82,856 tokens. Processing that 15,451-token
extension took 272.96 s to first token. The next 132 and 516 token
extensions took 3.19 and 10.78 s, with 14.74 and 14.80 tokens/s
decode. A later request reached 102,403 occupied tokens. It reused
99,240 and took 64.98 s to start, with 13.12 tokens/s decode.

The 24% host memory pressure cutoff interrupted all five attempts in
this interval. It fired even with over 11 GiB available. Reduce the
step from 16k to 4k after 98,307 tokens, save checkpoints separately
from request timing, and allow time for pressure to fall between runs.
The last restart restored 102,498 cached tokens. Pause here to measure
the host without the test server. After settling, peak full memory PSI
was 0.08% in 318 samples over roughly ten minutes, with no new swap-out
pages or direct reclaim scans. Downloads continued. This does not isolate
which process caused each earlier stall.

## 21:50 onward · MiniCPM5 speculative decoding

Run Nix b13676 on Arc, 32,768 positions, batch and microbatch 512,
Q4_0 K/V, Q4_K_M weights, thinking off, `-lm dio` and performance mode.
At 4k and again at 16k, generate 192 tokens of a numbered list, 256
tokens of Python and 256 tokens rewriting the previous Python with
lowercase docstrings. Greedy generation, ignore EOS. Results are
server decode rates. Nothing is executed or scored. Generated text
can differ across configurations.

Use the [OpenBMB draft](https://huggingface.co/openbmb/MiniCPM5-15B-A2.5B-DSpark-GGUF/tree/fbb7871fae0a29ca526185497e6aafe15e024e99)
(862,445,472 bytes, SHA-256
`13841d58795d722acfe260b30f8ef2bcd7dfa83709309287d399bb7ecd46df9e`).
Add `-md draft.gguf --spec-type draft-dspark --spec-draft-p-min 0 --spec-draft-ngl 99`
and `--spec-draft-n-max` 7 or 3. The 32k allocation screens the
extra cost of speculation. It does not change the 160k profile.

| Method         | 4k list | 4k code | 4k rewrite | 16k list | 16k code | 16k rewrite |
| -------------- | ------: | ------: | ---------: | -------: | -------: | ----------: |
| No draft       |   40.70 |   43.62 |      43.48 |    29.84 |    35.82 |       35.65 |
| DSpark 7       |   13.86 |   24.57 |      63.77 |    13.39 |    15.25 |       40.35 |
| DSpark 3       |   26.56 |   34.09 |      56.65 |    17.01 |    24.19 |       39.62 |
| ngram-simple   |   21.66 |   23.49 |      38.74 |    32.06 |    32.55 |       19.05 |
| No draft again |   40.24 |   43.01 |      42.88 |    22.74 |    28.58 |       32.27 |

Through 22:01, keep speculation off. The seven-token draft accepted
37.0% on fresh code and 94.4% on the rewrite at 4k. At 16k the
fractions were 18.4% and 71.4%. Three-token drafting raised acceptance
to 54.9% and 99.5% at 4k and 39.4% and 86.8% at 16k. Both settings
lost to both controls on new code. The 16k rewrite processed 211 new
input tokens under DSpark and 39 in the other configurations. Compare
decode separately from TTFT. The first control and seven-token draft had
the same 27 W MMIO limit for the first pair. It varied from 19 to
27 W across the later runs.

With `--spec-type ngram-simple`, only rewrites generated draft tokens.
The server accepted 138/223 at 4k and 249/249 at 16k. Neither rewrite
outpaced its controls. Throughput also varied substantially on inputs
with no draft tokens, so the precise cost of enabling lookup is
uncertain.

## 22:03–22:16 · MiniCPM5 through 120k

Continue the 160k conversation with 4k steps and a checkpoint every
8k. All seven completed requests reported zero truncation in the
server log. Performance mode stayed active.

|   Input |  Cached |   New |    TTFT | Decode tok/s |
| ------: | ------: | ----: | ------: | -----------: |
| 106,499 | 102,498 | 4,001 | 84.25 s |        13.77 |
| 110,595 | 106,594 | 4,001 | 85.90 s |        13.88 |
| 114,691 | 110,690 | 4,001 | 89.67 s |        13.48 |
| 114,918 | 114,786 |   132 |  3.48 s |        13.34 |
| 115,529 | 115,013 |   516 | 12.49 s |        13.32 |
| 118,787 | 115,624 | 3,163 | 74.16 s |        12.95 |
| 122,883 | 118,882 | 4,001 | 96.04 s |        13.09 |

The memory pressure guard interrupted the next extension twice at
27.78% and 24.22%. Between attempts the server restored the 122,978
token slot from 994 MB in 433 ms. The GPU had about 11 GiB active
and the host reported over 11 GiB available at both stops. This
establishes how much history the server processed. It leaves headroom
under desktop load, reliable recall and sustained use at 160k open.

## 22:18 · Evidence for the downloaded quant families

- [MoScale's Qwen4 comparison](https://huggingface.co/unsloth/Qwen4-35B-A3B-GGUF/discussions/65)
  uses a 17.2 GB Unsloth UD-IQ3_XXS trunk, IQ4_NL embedding table and
  Q4_0 KV on llama.cpp b13005. At high thinking effort the community
  report gives 90.2% on HumanEval+ (164 problems) for both this
  configuration and BF16. The long-context scores on 16 documents of
  99–111k tokens were 98.8 vs 100. The model revision differs from
  ours. The later agent comparison used a different IQ3 quantizer and
  one problem. Keep the 17.2 GB trunk as the first Qwen4 candidate.
- [AtomicChat's Flint 1.1 measurements](https://huggingface.co/AtomicChat/Flint-v1.1-GGUF#low-bit-iq-builds)
  cover 16 blocks of 4,096 code tokens. Unsloth IQ3_XXS at 14.58 GB
  matched BF16's most likely next token 60.59% of the time. The
  18.54 GB Q3_K_XL matched 65.19% with lower mean KL divergence
  (1.237 vs 1.855). This favors trying the larger file if the smaller
  one has 4 GB to spare. These are distribution comparisons within
  one report. They cannot establish a coding pass rate or rank Flint
  against Qwen4.

## 22:17–22:22 · MiniCPM5 batch and microbatch

Separate the logical batch from the physical microbatch in the same Nix
160k server. Use performance mode and generate 64 tokens per response.
The 4,078 and 16,366 token prompts reused 0 and 6 tokens, respectively.
The cached 16k results add 130 then 514 new tokens.

| Batch | Microbatch | GPU compute | 4k TTFT | 16k TTFT | 16k tok/s | Cached TTFT at 16k | Peak memory PSI |
| ----: | ---------: | ----------: | ------: | -------: | --------: | -----------------: | --------------: |
|  2048 |        512 |     249 MiB |  5.61 s |  42.65 s |     30.03 |      0.93 / 2.59 s |           9.10% |
|  2048 |        256 |     124 MiB |  6.23 s |  47.73 s |     33.95 |      0.84 / 2.46 s |          15.34% |
|   512 |        512 |     249 MiB |  7.14 s |  45.11 s |     30.29 |      0.98 / 2.52 s |          11.87% |

The first run started with more power headroom. MMIO PL1 varied from
22–27 W in that run and 19–27 W in the other two. The apparent 2.46 s
16k prefill gain falls within the variation seen across previous runs
at 512. The 256 microbatch saves 125 MiB. Keep 512/512 for now.

## 22:35–22:39 · Flint 1.1 on Arc and SSD

Verified Unsloth UD-IQ3_XXS at the revision in the candidate table,
14,584,710,912 bytes, SHA-256
`ed3bd0d02b69dcb4a9bef0b5dc523ce29287c3ecf3797b2186761e576c34915d`.
The file has 12.03 GiB of routed experts. Six of 256 experts per sparse
layer are active. Use b13676 on Vulkan in performance mode, 65,536
positions, one slot, flash attention, Q4_0 K/V, batch and microbatch
512, `--no-warmup --cache-ram 0 --ctx-checkpoints 4 --fit off`.

- With SSD streaming, use the same scratch build as the MiniCPM5
  [expert cache experiment](#19091911--minicpm5-with-a-3-gib-direct-expert-cache) to suppress eager file population,
  `-cmoe --no-repack --moe-cache-mib 5120 -lm mmap` and
  `LLAMA_MOE_CACHE_DIRECT_IO=1`. The server allocated 5,119 MiB for
  uploaded experts. Small batches of up to eight tokens hit the cache
  76.85% of the time. Peak GPU active memory was 7.89 GiB.
- With all 50 layers on the GPU, use the unmodified Nix build and
  `-lm dio` with the expert cache disabled. Peak GPU active memory was
  15.04 GiB. Both runs allocated 504 MiB for full attention and
  24.61 MiB for sliding attention in the KV cache.

| Placement          |    Load | 481 input TTFT | Decode tok/s | 598 input TTFT | Decode tok/s | First visible tool call | First visible answer |
| ------------------ | ------: | -------------: | -----------: | -------------: | -----------: | ----------------------: | -------------------: |
| 5 GiB expert cache | 16.59 s |         4.94 s |         9.30 |         3.12 s |        11.98 |                  8.31 s |               3.70 s |
| Resident           | 21.61 s |         1.58 s |        29.47 |         1.01 s |        30.45 |                  2.54 s |               1.27 s |

Each of the first two requests generated 64 tokens, all reasoning
despite `--reasoning off`. The second reused 476 tokens. A separate
read-file call and tool result both parsed correctly. Those two requests
had 150 and 175 input tokens, with 145 cached for the result. The host
MMIO limit held at 27 W during the SSD run and fell to 22 W during the
resident run. Peak full memory pressure was 14.55% and 11.82%.

The SSD server reported 36,290 MiB of direct expert reads through
shutdown. Its process read counter increased by 19,662 MiB after
startup across the four requests, including 2,470 MiB from first token
to last in the first decode. The resident process read 1 MiB across
all four. Treat logical direct reads and physical disk traffic
separately. Keep the experts resident when memory allows.

## 22:39–22:49 · Flint with a 160k allocation

Wait for 21.5 GiB combined available memory and reclaimable GPU pool,
with low pressure and at least 3 GiB free in zram. These are launch
checks. Retain the swap, memory, temperature and AC stops during the
run. The first 64k load had reused 7.11 GiB from the GPU pool, which
Linux counts separately from available memory. Here the launch check
took about seven minutes to pass.

Repeat the resident configuration at 163,840 positions with
`--reasoning auto` and preserve `reasoning_content` on each follow-up
as recommended by [Recursive](https://huggingface.co/RecursiveSI/flint-v1.1).
Generate 128 tokens per request. All were reasoning tokens. TTFT is
time to first reasoning token. A separate visible answer would take
longer. The server reused every token in the slot on all five
follow-ups. No request was truncated.

| Fresh input |    TTFT | Decode tok/s | +119 TTFT | +119 tok/s | +503 TTFT | +503 tok/s |
| ----------: | ------: | -----------: | --------: | ---------: | --------: | ---------: |
|       4,066 |  8.82 s |        27.62 |    0.77 s |      28.48 |    1.42 s |      28.33 |
|      16,354 | 41.04 s |        25.54 |    0.90 s |      25.36 |    1.92 s |      25.61 |
|       4,066 |  8.45 s |        28.42 |    0.80 s |      28.69 |         — |          — |

The 28.12 s startup is excluded. MMIO PL1 varied from 22 to 27 W
during the performance hold. KV occupied 1,260 + 24.61 MiB on Arc.
Active GPU memory peaked at 16.06 GiB, including the desktop. Available
memory dipped to 6.79 GiB, aggregate swap grew from 3.53 to 4.55 GiB
and peak full memory pressure reached 23.59% against a 24% cutoff.
A usable preset needs room for the rest of the desktop.

## 22:50 · Paused on battery

The last completed run was the [Flint 160k allocation](#22392249--flint-with-a-160k-allocation).
The AC check stopped the next depth run before server launch. Power
monitoring and all download workers have exited. The platform is back
on balanced. The existing router remains active with its original eight
profiles unloaded. No NixOS activation was performed.

These are unverified partial downloads. The byte counts include
in-flight range fragments. Resume from the [pinned revisions](#1710-onward--model-selection)
and check the complete file sizes and SHA-256 values before loading.

| File                             |  Bytes present | Required bytes | Expected SHA-256                                                   |
| -------------------------------- | -------------: | -------------: | ------------------------------------------------------------------ |
| Qwen4 UD-IQ3_XXS shard 1         | 15,919,476,736 | 17,214,963,808 | `baf836c679dd4613b4a91948a70e9aa7ca7ce4f5195083f9e46b60b6c0cd9f30` |
| Qwen4 UD-IQ3_XXS shard 2         |  4,977,516,544 | 11,520,258,240 | `419b93856e79a6f2338160d98d3b6b75042c57786af92c3010405b7b808dc4b4` |
| MiMo V2.6 Distill Qwen 9B Q4_K_M |    759,902,208 |  5,841,049,120 | `4bca6f18c73f72270c7a20c2ea2bea581de8246e318714277120369d34048c81` |

Neither model has local timing results yet. The scratch downloads
are disposable. If they have been cleaned up, fetch the same pinned
files again. The PR contains the measurements and recipes needed to
continue without the local logs.

## December 24

### 01:19 · Download verification and power controls

The background downloader verified all three files against the byte
counts and SHA-256 values in the [checkpoint](#2250--paused-on-battery).
Qwen4 shard 1 finished at 23:24:43, MiMo at 00:26:00 and Qwen4 shard 2
at 00:38:09 PST. All three are local scratch files.

Resume direct server measurements on battery at about 93% combined
charge. Keep temporary performance holds, record power supply and
actual profile every two seconds and stop battery trials at 50%
combined charge. Keep the memory pressure, swap and thermal cutoffs.
Separate plugged-in and battery results. The original eight-profile
router is idle. No further OpenCode tests.

### 01:19–01:23 · Qwen4 startup and AC transition

The first Qwen4 run reached server readiness on battery. Its first
prompt tripped the 1.5 GiB system swap growth guard. Disk swap use
stayed flat. At the stop the GPU had 7.78 GiB active and full memory
pressure was 17.45%. In the second attempt the model completed the
structured read-file call and tool result. The first AC sample in
that run was at 01:22:22, during decode. Exclude both runs from
throughput comparisons. Re-enable the AC requirement for all further runs.

### 01:23–01:25 · Qwen4 resident experts and lazy embeddings

**Keep the experts on Arc.** The 28.74 GB file pair works without
putting its 11.52 GB embedding table in GPU memory. The stock Nix
b13676 build can open the model with direct I/O and still map the
embedding table on demand. The [model loader](https://github.com/ggml-org/llama.cpp/blob/b13676/src/llama-model-loader.cpp)
initializes mappings when any tensor requires lazy reads.

Use the verified Unsloth Qwen4 35B-A3B UD-IQ3_XXS files together. Pass
shard 1 as the model and leave the matching numbered second shard
beside it. Both servers used the same AC performance hold (27 W MMIO
PL1), Arc, one slot and these arguments.

```sh
llama-server -m Qwen4-35B-A3B-UD-IQ3_XXS-00001-of-00002.gguf \
  -c 65536 -b 512 -ub 512 -np 1 --jinja -ctk q4_0 -ctv q4_0 \
  --fit off --offline -ngl 999 -fa on --reasoning off --spec-type none \
  -lzm on -ot per_layer_token_embd=CPU --no-warmup --cache-ram 0 \
  --ctx-checkpoints 4 -lm dio
```

This is the resident configuration. For the SSD arm, replace `-lm dio`
with `-lm mmap -cmoe --no-repack --moe-cache-mib 5120` and use the
[experimental build](#19091911--minicpm5-with-a-3-gib-direct-expert-cache)
with eager mapping disabled and `LLAMA_MOE_CACHE_DIRECT_IO=1`. Advise
Linux to discard cached pages from both private files before each run.
The two arms compare whole loading strategies. Each row is one
measurement and startup excludes any wait for memory headroom.

| Placement          |    Load | Peak GPU active | Peak full memory PSI | 507 input TTFT | Decode tok/s | +130 TTFT | Decode tok/s | Tool TTFT | Result TTFT |
| ------------------ | ------: | --------------: | -------------------: | -------------: | -----------: | --------: | -----------: | --------: | ----------: |
| 5 GiB expert cache |  9.57 s |        8.87 GiB |               16.24% |        12.29 s |         8.06 |    5.15 s |        13.13 |    6.87 s |      1.12 s |
| Resident           | 13.08 s |       17.09 GiB |               11.53% |         2.23 s |        21.82 |    1.03 s |        23.56 |    1.35 s |      0.35 s |

Both 64-token requests were followed by a separate structured tool
round trip. Both servers parsed the call and used the tool result.
The second prompt reused 570 of 700 tokens. The tool result reused
219 of 244. The resident run had no truncation and 5.43 GiB minimum
available memory.

The 5,117 MiB expert cache covered part of the 13,520 MiB expert set.
Hit rates were 89.21% for batches of eight or fewer and 55.36% above
eight. The server reported 27,725 MiB of direct expert reads through
shutdown. After startup, process read counters grew 20,340 MiB across
the four requests with the cache and just 58 MiB resident. During
the first decode alone the readings were 3,172 and 4 MiB.

The resident server reported 15,670 MiB of model weights on Arc,
360 MiB of KV, 90 MiB of indexer KV and 63 MiB of recurrent state.
The log explicitly flagged lazy reads for the 10,986 MiB
`per_layer_token_embd.weight`. A `fincore` snapshot after shutdown
showed 54,906,880 bytes of the second file in page cache. That snapshot
measures residency at one instant and cannot count all reads.

### 01:25–01:32 · Headroom and MiMo V2.6 Distill Qwen 9B

Deferred the 139,264-position resident Qwen4 screen after five minutes
without the requested 22 GiB of combined available memory and reclaimable
GPU pool. No server launched in this interval. This limit comes from the test harness.
The actual minimum remains unknown.

MiMo Q4_K_M ran on Nix b13676, 139,264 positions, AC performance
mode, 27 W MMIO PL1, one slot and all 33 layers on Vulkan. Use
`-lm dio --no-warmup --cache-ram 0 --ctx-checkpoints 4`, flash
attention, Q4_0 K/V, 512/512 batching, no speculation and thinking
off. Startup took 6.04 s. The separate tool call parsed and the
result was consumed. Each timing request generated 96 tokens.
No request was truncated.

| Input | Cached |    TTFT | Decode tok/s |
| ----: | -----: | ------: | -----------: |
|   493 |      0 |  2.46 s |        17.17 |
| 4,078 |      0 | 21.42 s |        16.72 |
| 4,301 |  4,173 |  1.73 s |        16.86 |
| 4,908 |  4,396 |  3.06 s |        16.74 |

Peak GPU active memory was 8.16 GiB including the desktop, KV took
1,224 MiB and recurrent state took 50.25 MiB. Peak host full memory
pressure reached 2.56%. The first 4k prompt took longer than the 20 s
working target.

### 01:32–01:36 · Qwen4 with a larger expert cache and at 16k

The 9 GiB cache trial kept the earlier 65,536 positions and 64-token
decodes. At 27 W on AC, load took 14.33 s and GPU active peaked at
13.06 GiB. First token latency improved to 4.53 s on 507 tokens and
2.43 s on the cached +130. Generation ran at 6.08 and 14.97 tokens/s.
Process reads grew by 4,228 and 1,912 MiB across these requests,
including 1,600 and 594 MiB during generation. The host swap growth
guard stopped the subsequent tool check. Disk swap was steady.
This partial run gives no reason to favor the larger cache over
resident experts for speed.

For the next run, allow a 17.5 GiB working set plus 4 GiB spare
based on the earlier resident measurement. Keep the runtime pressure
limits. Use the same resident flags as above with 139,264 positions,
765 MiB KV, 191.25 MiB indexer KV and 63.09 MiB recurrent state.
Startup took 13.59 s. Active GPU memory peaked at 18.08 GiB including
the desktop. Minimum available RAM was 3.47 GiB. Peak full memory
PSI was 12.22%. Each request generated 128 tokens with thinking off.

|  Input | Cached |    TTFT | Decode tok/s | MMIO PL1 |
| -----: | -----: | ------: | -----------: | -------: |
|  4,092 |      0 | 15.20 s |        20.68 |     27 W |
|  4,349 |  4,219 |  1.26 s |        22.32 |     27 W |
|  4,990 |  4,476 |  2.43 s |        22.16 |     27 W |
| 16,381 |      0 | 64.49 s |        20.86 |  22–27 W |
| 16,638 | 16,508 |  1.27 s |        20.86 |     22 W |
| 17,279 | 16,765 |  3.13 s |        21.16 |     22 W |
|  4,092 |      0 | 11.98 s |        11.58 |     22 W |
|  4,349 |  4,219 |  1.03 s |        21.44 |     22 W |

The profile held at performance on AC throughout. The firmware power
limit changed during the 16k prompt. The repeat at 4k shows a decode
slowdown coinciding with renewed host memory pressure. Both recovered
on the follow-up. These observations cannot isolate a single cause.

### 01:37 onward · Flint with a growing prompt

Use the 163,840-position resident configuration with reasoning on.
Append synthetic history to the prior conversation until roughly
each multiple of 16,384 tokens, then add a small and a larger turn.
Each request generates 96 tokens. Replay reasoning content and record
first streamed output, including reasoning. Save the synthetic slot
locally after each complete group. These tests used a temporary API
key and a performance hold on AC.
Set aside 16.5 GiB plus 4 GiB spare based on the 16k measurement.

|  Input | Cached |    New | First token | Decode tok/s |
| -----: | -----: | -----: | ----------: | -----------: |
| 16,374 |      0 | 16,374 |     41.85 s |        25.89 |
| 16,589 | 16,469 |    120 |      1.02 s |        25.97 |
| 17,188 | 16,684 |    504 |      2.01 s |        25.71 |
| 32,759 | 17,283 | 15,476 |     65.60 s |        20.03 |
| 32,974 | 32,854 |    120 |      1.53 s |        21.65 |
| 33,573 | 33,069 |    504 |      2.83 s |        21.33 |

These six decodes contained only reasoning. At 01:40 the full memory
PSI guard stopped the next extension at 27.26% with 6.30 GiB available.
The first server took 13.09 s to load and reached 16.27 GiB GPU active.
The next server took 18.34 s to load and restored 33,668 tokens in
153 ms. A background download overlapped the second run.

The following measurements used the restored slot. The firmware
settled at 22 W for these requests. Each extension to the next
milestone added 15,475 fresh tokens. All completions hit the 96-token
limit inside reasoning.

|  Input | Cached |    New | First token | Decode tok/s |
| -----: | -----: | -----: | ----------: | -----------: |
| 49,143 | 33,668 | 15,475 |     87.04 s |        14.69 |
| 49,358 | 49,238 |    120 |      1.43 s |        19.58 |
| 49,957 | 49,453 |    504 |      3.60 s |        20.14 |
| 65,527 | 50,052 | 15,475 |    111.13 s |        18.85 |
| 65,742 | 65,622 |    120 |      1.64 s |        16.80 |
| 66,341 | 65,837 |    504 |      4.28 s |        18.49 |
| 81,911 | 66,436 | 15,475 |    140.18 s |        14.78 |
| 82,126 | 82,006 |    120 |      2.02 s |        15.48 |
| 82,725 | 82,221 |    504 |      5.07 s |         7.58 |

The second server used up to 16.52 GiB active GPU memory. Full PSI rose
from 0.01 to 11.68% during the last completed follow-up. At 01:49:40
the guard stopped the next extension at 25.31%, despite 6.22 GiB
available. Host PSI covers all workloads. The 82,820-token checkpoint
can be replayed. A 160k allocation alone cannot establish sustained
speed at 128k or reliable use alongside other applications.

### 01:40 · Muse Glimmer 1.5

Add [Meta's INT4 release](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B-GGUF/tree/916bf4e6737f6e99751310a7d4c569f21da516aa)
to the candidate set after checking the [matched coding evaluations](#independent-coding-evaluations).
The dense 30B model has 13 global layers and 39 with a sliding
window of 2,048 tokens. Choose the publisher's quantization-aware
INT4 checkpoint and paired DFlash-2 over a third-party conversion.
Meta estimates a 2% average accuracy loss with INT4. That estimate
does not cover this specific llama.cpp build or KV cache.

| GGUF                                         |          Bytes | SHA-256                                                            |
| -------------------------------------------- | -------------: | ------------------------------------------------------------------ |
| `Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf`        | 15,686,273,440 | `ded20b3bb3e98b9872a53e6e4c59b4b2e4c77d793c9559ac5c534d415addeb91` |
| `dflash-Muse-Glimmer-1.5-30B-INT4-Q4_K.gguf` |  1,883,980,192 | `f60ab6dee1087d830cea161e8b9aa0190fe4e1dd857a78caa892aa2664f461d2` |

### 01:50–01:52 · Qwen4 with reasoning

Use the resident 139,264-position configuration and switch to
`--reasoning auto`. Preserve the reasoning field as recommended by
[Qwen](https://huggingface.co/Qwen/Qwen4-35B-A3B#thinking-control).
Startup took 14.57 s. In the direct tool check the first 192 tokens
of input yielded reasoning at 2.70 s and tool output at 4.93 s. The
result request reused 237 of 261 tokens, with reasoning at 0.95 s
and visible output at 2.69 s. The structured call and result parsed.

This run overlapped the Muse download. The server processed 16,395
prompt tokens but the pressure guard stopped it before a complete
decode. Full PSI reached 25.67%, with 4.86 GiB available. Keep the
earlier 16k throughput measurements labeled thinking off.

### 01:53–01:54 · Flint router check

[PR #27688](https://github.com/agentydragon/ducktape/pull/27688) added
the `flint11-40b-160k` selector.
Keep it experimental. The allocation includes a 32,768-token output
budget. The effective compaction threshold may be lower. The
server defaults follow [Recursive's sampling guidance](https://huggingface.co/RecursiveSI/flint-v1.1#recommended-generation-settings).
The temperature-zero timing requests override the server defaults.
All twelve Nix profile checks passed. Built the preset, provisioner
test and both launchers. Checked router-only visibility, model IDs,
reasoning replay field, budgets and previous default.

Start the exact Nix b13676 command on an isolated port with the new
blob path pointed at the verified file. The previous nine preset
sections remained byte-identical. All ten models started unloaded.
Loading by alias produced reasoning at 20.64 s, the first tool call
at 21.61 s and the expected response to the synthetic result. Only
Flint was loaded. The fresh 4,066-token prompt took 16.44 s to first
output at 20.55 tokens/s. The next request reused 4,161 of 4,280
tokens and took 1.89 s at 10.41 tokens/s. Peak GPU active was
16.09 GiB and full PSI reached 17.41%. This slower sample overlapped
the background download. Verified all models unloaded after the
check. The system service was left alone.

### 01:54–02:03 · Profile selection and power transition

Deferred the second Qwen4 attempt after five minutes below the
headroom target. MiniCPM5 restored 122,978 cached tokens in 565 ms
before AC disconnected at 02:01 PST. The power guard stopped the
extension before any completed timing. The performance hold released.
The live service still had eight profiles, all unloaded.

[Flint #27688](https://github.com/agentydragon/ducktape/pull/27688) and
[OpenCode cleanup #27691](https://github.com/agentydragon/ducktape/pull/27691)
merged. The first adds an experimental option. The second removes
Qwen2.5-Coder 7B and Qwen3 8B from the picker and daily and evaluation
launchers. Both had tool use disabled with only 32k allocated. Kept the
router API and blobs. Checked that both removed selectors exit 2 before
starting OpenCode and that the default and remaining aliases survive.
The merged Flint weight was copied into the router cache with a reflink,
verified by size and SHA-256, then linked without replacing an existing
file. No NixOS activation was made.

### 02:05 · Paused until AC

Only Qwen2.5-Coder 7B completed the battery comparison. Use the
nine-profile Nix b13676 preset with local copies of the pinned files on
a separate router. Load took 5.28 s. At performance and 27 W MMIO PL1
the 512-token request took 2.57 s to start and generated 14.00 tokens/s.
The next request reused 26 of 4,097 tokens and took 22.48 s at 12.87
tokens/s. The follow-up reused 4,192 of 4,320 tokens and took 2.23 s
at 12.92 tokens/s. Moving the worktree to merged source exposed an
extra artifact before the E4B start. Pinned the comparison to its
original manifest. Stopped E4B at the pause with no submitted requests.
No other model completed this comparison. Keep this sample separate
from AC timings.

Confirmed balanced mode, no test listener, the original router alone
with all eight profiles unloaded, and no queued inference. The low
priority Muse transfer remains independent. Check both file lengths
and digests before inference. Resume only on AC.

### 04:04 onward · Qwen4 with reasoning at depth

Use the [resident recipe](#01230125--qwen4-resident-experts-and-lazy-embeddings)
with `-c 139264 --reasoning auto`. Keep the direct tool check separate
from the synthetic history. Append the assistant message with
`reasoning_content` intact. Request 96 tokens at temperature 0 with
seed 753, prompt caching and EOS ignored. Save the slot after each
completed stage. The first stage uses a fresh 8k prompt. Later stages
extend the same prefix. At each multiple of 16k, append two short
follow-ups before saving. The server counts include template tokens.

A battery attempt stopped at load on the full memory PSI guard
(24.17% over 10 s). AC came online before the next start. The first AC
load also stopped on pressure (26.51%). Both had over 6 GiB available
at the sampled minimum. Available memory alone did not predict
whether loading would succeed.

At 04:07 on AC the server started in 11.07 s. It used the performance
profile and a 27 W MMIO PL1. The structured tool call parsed, with
reasoning at 1.90 s and the first tool delta at 3.21 s. The result
request reused 237 of 261 tokens and took 1.56 s to reasoning and
3.58 s to visible text.

At 512/512 batch and microbatch, the pressure guard stopped the
extension to 32k with 5.32 GiB available and 25.75% full memory PSI.
The server had saved 17,311 tokens. Restoring those took 0.26 s.
A shorter extension toward 24k also stopped, at 5.54 GiB available
and 24.08% full PSI. Linux counted 708 memory compaction stalls,
including 543 failed attempts, from 04:16:11 to 04:16:32 across the
whole host. This motivated reducing the batch sizes while keeping
the weights, KV types, context allocation and pressure thresholds fixed.

At 128/128 the GPU compute buffer shrank from 222.78 to 125.16 MiB,
but the 24k extension still stopped at 24.09% full PSI. No new
generation completed. At 04:18, return to 512/512 and set `-ngl 37`.
The server reported 36 repeating layers plus the output layer on
Arc. The Vulkan0 weight buffer fell from 15,670 to 13,887 MiB, but
Vulkan_Host grew from 273 to 2,056 MiB. Both use shared memory.
The server loaded in 12.82 s and restored the same 17,311 tokens.

First token includes reasoning. First visible measures time until
the server returns content or a tool call. Decode counts both kinds
of output. These are individual requests with synthetic filler from
a small vocabulary. They measure cache reuse and speed. They do
not measure long-context accuracy or the cost of paging in a larger
set of embeddings for real code.

| GPU layers |  Input | Cached |   New | First token | First visible | Decode tok/s |
| ---------: | -----: | -----: | ----: | ----------: | ------------: | -----------: |
|         42 |  8,203 |      0 | 8,203 |     30.63 s |       32.26 s |        21.20 |
|         42 | 16,384 |  8,298 | 8,086 |     44.45 s |       46.92 s |        20.77 |
|         42 | 16,608 | 16,479 |   129 |      1.24 s |        3.91 s |        20.88 |
|         42 | 17,216 | 16,703 |   513 |      3.04 s |        7.00 s |        21.04 |
|         37 | 24,576 | 17,311 | 7,265 |     39.89 s |       46.91 s |        11.63 |
|         37 | 32,768 | 24,671 | 8,097 |     55.64 s |       61.28 s |        14.58 |
|         37 | 32,992 | 32,863 |   129 |      1.51 s |        7.13 s |        14.59 |
|         37 | 33,600 | 33,087 |   513 |      4.21 s |        9.71 s |        14.88 |
|         37 | 40,960 | 33,695 | 7,265 |     56.00 s |       61.84 s |        14.14 |
|         37 | 49,152 | 41,055 | 8,097 |     72.12 s |       77.77 s |        14.54 |
|         37 | 49,376 | 49,247 |   129 |      1.77 s |        9.09 s |        11.53 |
|         37 | 49,984 | 49,471 |   513 |      5.06 s |       10.50 s |        15.01 |
|         37 | 57,344 | 50,079 | 7,265 |     71.30 s |       76.89 s |        14.62 |
|         37 | 65,536 | 57,439 | 8,097 |     88.74 s |       94.60 s |        13.82 |
|         37 | 65,760 | 65,631 |   129 |      2.04 s |        7.82 s |        14.25 |
|         37 | 66,368 | 65,855 |   513 |      6.54 s |       12.14 s |        14.63 |
|         37 | 73,728 | 66,463 | 7,265 |     89.84 s |       95.65 s |        14.14 |
|         37 | 81,920 | 73,823 | 8,097 |    109.85 s |      115.69 s |        13.96 |
|         37 | 82,144 | 82,015 |   129 |      2.33 s |        8.07 s |        14.17 |
|         37 | 82,752 | 82,239 |   513 |      7.37 s |       13.07 s |        14.29 |
|         37 | 90,112 | 82,847 | 7,265 |    108.11 s |      114.26 s |        13.21 |
|         37 | 98,304 | 90,207 | 8,097 |    124.48 s |      130.49 s |        13.63 |
|         37 | 98,528 | 98,399 |   129 |      2.54 s |        8.53 s |        13.58 |
|         37 | 99,136 | 98,623 |   513 |      8.41 s |       14.28 s |        13.88 |

With 37 layers on Arc, both follow-ups completed through 96k.
A 129-token addition took 2.04 s at 64k and 2.54 s at 96k to start
generating. Adding 8,097 tokens took 88.74 and 124.48 s respectively.
This matters for agents that read large files or tool results. The
96k slot saved 99,231 tokens. During the next extension the pressure
guard tripped at 27.16% full memory PSI with 5.51 GiB available.
The highest completed input with 37 layers on Arc was 99,136 tokens.

The 37-layer run held the performance profile on AC. MMIO PL1 varied
between 22 and 27 W. Peak active GPU memory including the desktop
was 18.42 GiB and available RAM bottomed at 4.68 GiB. Lowering the
offload count did not materially reduce peak GPU memory. The two
placements ran under different host conditions. The longer run
alone does not establish that moving layers to the CPU avoids stalls.

### 04:36–04:40 · Matched Qwen4 layer placement

**Prefer all 42 layers on Arc for warm use.** At 96k, full offload
generated 19.7 tokens/s against 13.8–14.0 for 37 layers. The first
request after loading went the other way for decode speed and visible
latency. It coincided with full memory PSI reaching 20.28% in the
42-layer run. Repeat starts under matched host load
before attributing the difference to placement.

Restore the same saved slot before **each** row. The slots came from
the 37-layer run. Use the same user input on both servers, with the
same 96-token cap and 512/512 batches. Run all rows in order on
`-ngl 999` first and then on `-ngl 37`. Both ran on AC with performance
and 27 W MMIO PL1 throughout. Exclude start (16.83 / 12.57 s) and
slot restore (0.39–0.54 s) from request latency. The final row
appends the [Rugged OpenCode Nix module](https://github.com/agentydragon/ducktape/blob/32d9ba10ca102d7ed62085bfa7581fa4601110ba/nix/home/hosts/rugged-opencode.nix)
plus the same short instruction instead of a list of words.
This times file input without running OpenCode. A dash means reasoning
used the entire sample with no visible text.

|  Input | Cached |   New | First token, 42 / 37 | Visible, 42 / 37 | Decode tok/s, 42 / 37 |
| -----: | -----: | ----: | -------------------: | ---------------: | --------------------: |
| 66,592 | 66,463 |   129 |      2.63 s / 2.93 s | 13.10 s / 8.66 s |          8.55 / 14.38 |
| 66,976 | 66,463 |   513 |      3.38 s / 6.42 s | 7.41 s / 12.04 s |         20.33 / 14.65 |
| 99,360 | 99,231 |   129 |      1.32 s / 2.53 s |            — / — |         19.69 / 13.96 |
| 99,744 | 99,231 |   513 |      5.96 s / 8.80 s |            — / — |         19.75 / 13.75 |
| 70,358 | 66,463 | 3,895 |    20.26 s / 47.76 s |            — / — |         20.78 / 14.20 |

The file request processed 192.4 versus 81.6 new tokens/s. This is a
short code addition to synthetic history. It does not measure a fresh
64k code prompt. Active GPU memory peaked at 18.07 / 18.33 GiB and
the minimum available RAM was 6.27 / 5.81 GiB.

### 04:40–04:46 · Qwen4 at 128k after restores

Return to full offload with 512/512 batches. Starting from 99,231
saved tokens, the server passed 112k and saved 115,615 tokens.
The next extension hit 25.29% full memory PSI with 6.44 GiB
available. Restarting from that slot let the run finish. The two
servers loaded in 11.56 and 14.82 s. Peak GPU active was 18.12 and
18.13 GiB. Both ran on AC with performance active. MMIO PL1 varied
between 22 and 27 W and was 22 W for both sets of follow-ups.

| GPU layers |   Input |  Cached |   New | First token | First visible | Decode tok/s |
| ---------: | ------: | ------: | ----: | ----------: | ------------: | -----------: |
|         42 | 106,496 |  99,231 | 7,265 |     47.84 s |       52.23 s |        18.81 |
|         42 | 114,688 | 106,591 | 8,097 |     53.51 s |       57.97 s |        18.35 |
|         42 | 114,912 | 114,783 |   129 |      1.47 s |        5.79 s |        19.05 |
|         42 | 115,520 | 115,007 |   513 |      3.72 s |        7.94 s |        19.45 |
|         42 | 122,880 | 115,615 | 7,265 |     50.59 s |       55.11 s |        18.25 |
|         42 | 131,072 | 122,975 | 8,097 |     56.23 s |       60.93 s |        17.55 |
|         42 | 131,296 | 131,167 |   129 |      1.53 s |        6.00 s |        18.36 |
|         42 | 131,904 | 131,391 |   513 |      3.94 s |        8.27 s |        18.93 |

At the deepest request the server reused 131,391 tokens and processed
513 new ones. The full request left 7,360 positions for generation
in the 139,264-position slot. These results establish cache reuse at
depth across restarts. The long growth test needed multiple restores.
The automatic memory stops still matter on a busy desktop.

### 04:47–04:53 · Fresh source prefill and pause

The [next day's run](#04020416--fresh-128k-code-after-clearing-the-slot)
completed this test. For the December 24 attempts, use the same
139,264-position full-offload server with no restored slot. Take the
first 131,072 tokens of the [b13676 source](https://github.com/ggml-org/llama.cpp/tree/b13676/src),
joining `llama-model.cpp`, `llama-context.cpp`, `llama-kv-cache.cpp`,
`llama-model-loader.cpp` and `llama-graph.cpp` with newlines in that
order. This covers 4,221 distinct token IDs. The short instruction
and chat template brought the request to 131,115 tokens. Use the AC
performance profile. Wait for full memory PSI to fall below 2%
after loading, up to 45 seconds.

- First attempt loaded in 13.32 s. The last reported progress was
  52,749 tokens in 261.05 s (202.07 prompt tokens/s). The pressure
  guard stopped it at 26.98% full PSI with 6.60 GiB available.
  This attempt overlapped a log commit and push.
- The repeat loaded in 13.06 s. At the requested pause it had
  processed 9,229 tokens in 34.28 s. Full PSI was 0.06% when stopped.
  Neither attempt reached generation. The partial prefill rates cover
  different depths and cannot predict full request latency.

Stopped the temporary server and sampler. Verified balanced mode,
no test listener, the original router active with all eight profiles
unloaded and no inference queued. The last saved synthetic slot
contains 122,975 tokens. A fresh code run starts from zero.

## December 25

### Neutrino-2 feasibility on Arc

[Fermion's Neutrino-2](https://huggingface.co/FermionResearch/Neutrino-2) compresses Inkling 2 Mini
to 4.8 GB. The reported 98.8% retention averages nine benchmarks with
a 30,000-token thinking budget. The [coding scores](#independent-coding-evaluations)
above are for the parent model. I found no matched Terminal-Bench 4.1
or FrontierCode-AA 2.0 result for Neutrino-2 itself.

Fermion's Linux engine requires NVIDIA. The [independent Vulkan port](https://github.com/danslo/neutrino2-vulkan/tree/b2f73316b31148bb974b6c102c0ff1600ea58b9e)
converts the server weights to a 5.2 GB packed GGUF. Its default 64k
configuration uses about 9 GB on a Radeon 8060S. Fermion's 6.3 GB at
131k used Fermion-KV on a Mac. Arc memory and speed remain open.

| Input to the converter                                                       |         Bytes | SHA-256                                                            |
| ---------------------------------------------------------------------------- | ------------: | ------------------------------------------------------------------ |
| [Server weights](https://huggingface.co/FermionResearch/Neutrino-2)          | 4,795,427,584 | `6829da9862772172c0b299a882e1529d4fbdf615f32700a428912c63bdeac7be` |
| [Server draft head](https://huggingface.co/FermionResearch/Neutrino-2-Draft) |   136,455,910 | `944a3108b1f71405c511f8b38433926332d243b5d76780ad9b2b55e0db810718` |

Checked the 12 patch blobs against the pinned Git tree. The first
patch fails `git apply --check` on b13676, including the GGML and
Vulkan headers. Use the port's llama.cpp 1.1.1 pin in isolation.
On Rugged, `vulkaninfo` reported Mesa 26.3.1, a 32-lane subgroup
and accelerated signed packed 4×8-bit dot products. The expert shader
uses `dotPacked4x8EXT`. This was a source and capability check only.
No build, weight transfer or inference ran for this check.

### 03:41–04:02 PST · Qwen4 startup pressure and fresh 16k code

Repeat the [fresh code test](#04470453--fresh-source-prefill-and-pause)
on AC with the performance profile, reasoning enabled, all 42 layers on
Arc and the same 139,264 positions. Keep the 19 GiB cgroup memory
limit, zero swap allowance for that cgroup and the host pressure
guards. The GPU shares memory with the desktop.

- 03:41. Host swap use increased from 2.35 to 3.91 GiB during startup.
  The 1.5 GiB growth guard stopped the server. Disk swap stayed around
  35 MiB. The increase was in zram.
- 03:42. Load took 23.60 s. The last reported progress was 96,781 of
  131,115 tokens in 514.20 s (188.22 prompt tokens/s). Full memory
  PSI reached 24.38% over 10 s with 4.97 GiB available. In the last
  24 s of sampling, 123 of 136 host memory compaction attempts failed.
- 03:53. The next load stopped at 24.10% full PSI. The server's
  control group reached 4,688 MiB of file memory in two-second samples.
  Both shards opened with direct I/O. After shutdown, `fincore`
  still found 3.44 GiB of shard 1 in the page cache.

For the next two starts, issue `POSIX_FADV_DONTNEED` on the entire
private first shard about every 300 ms during loading. Stop advising
at readiness. Keep the second shard available for lazy embedding reads.
As before, discard cached pages from both files once before startup.
This is a temporary experiment. The starting GPU pools differed.

- 03:54. Load took 12.59 s. Sampled file memory in the server group
  peaked at 904 MiB during load and full host PSI peaked at 5.91%.
  The first shard had zero cached bytes at readiness. A later pressure
  spike stopped prefill at 25.51% with 6.01 GiB available. The last
  progress report was 49,677 tokens in 232.71 s. In the final 16 s
  sampled, the host recorded 3.76 s of full memory stalls and the
  server group recorded 0.013 s. These counters cannot identify the
  process that triggered the stalls.
- 04:00. Load took 20.34 s with 521 MiB peak sampled file memory
  and 17.87% peak sampled full PSI. Waited 24.05 s for pressure to settle.
  Use the first 16,384 source tokens (1,191 distinct IDs) and the
  [OpenCode Nix module](#04360440--matched-qwen4-layer-placement)
  for two short additions. Request 96 tokens each. A dash means all
  96 tokens went to reasoning.

|  Input | Cached |    New | First token | First visible | Prefill tok/s | Decode tok/s |
| -----: | -----: | -----: | ----------: | ------------: | ------------: | -----------: |
| 16,427 |      0 | 16,427 |     73.26 s |             — |        224.27 |        20.93 |
| 16,652 | 16,522 |    130 |      1.12 s |             — |        116.89 |        22.27 |
| 17,261 | 16,747 |    514 |      2.84 s |        6.48 s |        181.65 |        21.94 |

### 04:02–04:16 · Fresh 128k code after clearing the slot

Cleared all 17,356 tokens from the temporary slot. The next request
started with 131,115 input tokens and zero cached. The server was
warm and the first 16k of code had already been read. No prompt
state was restored or reused.

|   Input |  Cached |     New | First token | First visible | Prefill tok/s | Decode tok/s |
| ------: | ------: | ------: | ----------: | ------------: | ------------: | -----------: |
| 131,115 |       0 | 131,115 |    774.82 s |             — |        169.23 |        17.41 |
| 131,340 | 131,210 |     130 |      1.49 s |        5.57 s |         89.78 |        18.17 |
| 131,948 | 131,435 |     513 |      3.90 s |        7.16 s |        132.48 |        18.65 |

**Preserve the prefix.** Rebuilding 128k took almost 13 minutes to
first reasoning. The first 96 generated tokens were all reasoning.
The server processed the first 65,549 tokens in 346.26 s. The last
request left 7,316 positions for output. These timings establish fit
and reuse for one uninterrupted session. Long-context recall and
coding ability still need separate evidence.

AC and the performance profile held. MMIO PL1 varied from 27 to
22 W. During the 128k sequence the two-second samples showed at least
4.46 GiB available, up to 18.28 GiB active GPU memory across the host
and peak full PSI of 18.40%. The server reported 15,669 MiB for the
Vulkan model, 1,024 MiB for context and 222 MiB for compute. The
`read_bytes` counter increased by 2,518 MiB on the fresh request and
24 MiB across the two additions. The temporary server and samplers
stopped. Verified balanced mode and all eight router profiles unloaded.

### Qwen4 compared with Wyrm2

The [Wyrm2 service](../../../../cluster/cdk8s/inference/README.md#basalt) runs
the same [35B-A3B main model](https://huggingface.co/Qwen/Qwen4-35B-A3B)
in NVFP4 with MTP on two RTX 5090s. Rugged used UD-IQ3_XXS with
speculation off. The difference in file size includes quantization
and the auxiliary models in the [Basalt pack](https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt).

For a single long request, the closest [December 15 samples](../../../wyrm2/runs/2026_12_15_qwen4_engines/samples.csv)
used **one** RTX 5090 with Basalt and no answer reserve. The
`basalt-zero` cold request processed 150,873 tokens, took 4.127 s to
first delta and decoded at 489.0 tokens/s. The repeat decoded at
472.9 tokens/s and reused zero tokens. That is roughly 25–28 times
Rugged's generation rate at 131k. The [two-card split runs](../../../wyrm2/runs/2026_12_15_basalt_long_agents/README.md#results)
reached median rates of 561 and 584 tokens/s on short solo requests
after two long conversations. Prompts, output caps, drafting and
hardware differ. Use these as scale comparisons only.

### Smaller Qwen4 candidate

[Qwen's official collection](https://huggingface.co/collections/Qwen/qwen4)
lists only 35B-A3B and its FP8 variant as of December 25. The community
[REAP192 IQ3_XXS](https://huggingface.co/ivanessalingren/Qwen4-35B-A3B-REAP192-MTP-GGUF/tree/435fe9cc17454d5155668e3c6b1b49e2bd711eda/IQ3_XXS)
removes 64 of 256 routed experts per layer. Its [model card](https://huggingface.co/ivanessalingren/Qwen4-35B-A3B-REAP192-MTP-GGUF)
reports unchanged top-eight routing, an intact n-gram table and MTP
layer, and 117/164 HumanEval tasks passed with one sample per task.
No matched agentic coding score found. Quantization also differs from
the unpruned Unsloth file, so a comparison measures the complete packs.

| Shard |          Bytes | SHA-256                                                            |
| ----- | -------------: | ------------------------------------------------------------------ |
| 1     | 12,022,073,952 | `da4fd0bfd32d9c55b2118db511c705d97b996ae9653fd199e0b3bcff9d399034` |
| 2     | 11,520,258,240 | `419b93856e79a6f2338160d98d3b6b75042c57786af92c3010405b7b808dc4b4` |

Shard 1 is 5.19 GB smaller than the unpruned first shard. Shard 2
matches the verified local embedding file by size and SHA-256. Only
metadata was fetched. See the [experiment plan](PLAN.md#december-25-priorities).

### 04:52–05:01 PST · Qwen4 single-token MTP

The local Qwen4 GGUF includes a multi-token prediction head. Nix
b13676 used it with `--spec-type draft-mtp`, `--spec-draft-n-max 1`,
`--spec-draft-n-min 1` and `--spec-draft-p-min 0`. Keep the main model on
Arc, 512/512 batches, Q4_0 K/V, lazy CPU embeddings, direct loading,
startup cache advice and the same memory stops as the
[fresh 128k run](#04020416--fresh-128k-code-after-clearing-the-slot).
For this first screen allocate 32,768 positions. All samples were
on AC, performance, 27 W MMIO PL1. Run one-token MTP first, then
`--spec-type none`, then three-token MTP.

Use direct streaming requests with thinking enabled, temperature zero
and seed 753. Each server passed the file-read tool check. A 506-token
prompt generated 128 tokens at 29.60, 23.68 and 28.02 tokens/s in
run order. The three-token trial accepted 79 of 143 draft tokens
on this prompt, then stopped at 24.94% full host memory PSI during
the next prefill. The one-token trial accepted 57 of 69.

For the next three requests, take 4,096 tokens of `llama-model.cpp`,
then append 96 and 480 tokens of the OpenCode Nix module. Ask for
binary search in Python with type annotations and tests on each turn.
Replay the preceding assistant output, including reasoning. Each sample
used all 160 tokens for reasoning. Report the first reasoning token
and total wall time separately. Load time is excluded.

| New tokens | First token, off / MTP | Total, off / MTP | Decode tok/s, off / MTP | Accepted / drafted |
| ---------: | ---------------------: | ---------------: | ----------------------: | -----------------: |
|      4,123 |        15.37 / 19.60 s |  24.51 / 25.14 s |           17.39 / 28.70 |            71 / 88 |
|  127 / 126 |          1.05 / 1.59 s |    8.10 / 7.26 s |           22.52 / 28.06 |            68 / 90 |
|  510 / 511 |          2.59 / 2.56 s |    9.60 / 7.81 s |           22.66 / 30.30 |            75 / 84 |

The first code request reused 13 tokens in both runs. The two
follow-ups kept at least 4,295 tokens. One-token MTP improved cached
decode by 25% and 34%. Slower prefill erased the gain on the first
code request. Sampled GPU active memory including the desktop peaked
at 17.74 GiB with MTP and 16.83 GiB without. These are single runs
under varying host pressure. The short output caps leave time to a
complete code answer unmeasured.

At 139,264 positions with one-token MTP, the draft KV and indexer
buffers were 272 and 68 MiB. The last reported progress was 10,253
of 16,427 input tokens before the host guard stopped the run at 25.17%
full PSI and 5.33 GiB available. Sampled peak GPU active was 18.93 GiB.

### 05:01–05:20 · Neutrino-2 build preparation

Verified the port's flake and 12 patch blobs against the
[pinned Git tree](https://github.com/danslo/neutrino2-vulkan/tree/b2f73316b31148bb974b6c102c0ff1600ea58b9e).
Applied the shader changes in flake order. All 13 compute shaders
compiled with `glslc --target-env=vulkan1.3 -O` and passed
`spirv-val --target-env vulkan1.3`. This checks the shader binaries.
Device execution and comparison against the CPU reference are separate.

The local Nix store has the 1.1.1 binary and build dependencies.
The isolated headless build needs the 26.5 MiB source archive.
The first Nix fetch timed out. A resumable transfer made progress.
Two short tests against the Muse GGUF reached redirects without
returning model bytes. A separate 16-second Cloudflare check
received 54,800 bytes. Defer multi-gigabyte transfers.

### 05:25–05:34 · Qwen4 drafting at 16k

Repeat the [16k code workload](#03410402-pst--qwen4-startup-pressure-and-fresh-16k-code)
with 139,264 positions and the [MTP settings](#04520501-pst--qwen4-single-token-mtp)
above. Set `--spec-draft-type-k q4_0` and `--spec-draft-type-v q4_0`.
The two draft buffers shrank from 272 + 68 to 76.50 + 19.12 MiB.
Run one-token drafts, three-token drafts and drafting off in that
order. Use the same user inputs and replay each run's own replies.
All three runs completed on AC at performance, 27 W MMIO PL1.
Each request generated 96 tokens. First measures time to first
reasoning token. A dash under Visible means reasoning used the
whole budget.

| MTP limit |  Input | Cached |    New | First (s) | Visible (s) | Total (s) | Prefill tok/s | Decode tok/s | Accepted / drafted |
| --------- | -----: | -----: | -----: | --------: | ----------: | --------: | ------------: | -----------: | -----------------: |
| Off       | 16,427 |      0 | 16,427 |     68.84 |           — |     73.36 |        238.67 |        21.01 |                  — |
| Off       | 16,652 | 16,522 |    130 |      1.15 |           — |      9.44 |        113.41 |        11.46 |                  — |
| Off       | 17,261 | 16,747 |    514 |      2.92 |        6.68 |      7.39 |        176.66 |        21.22 |                  — |
| 1         | 16,427 |      0 | 16,427 |     75.37 |           — |     78.99 |        217.99 |        26.20 |            44 / 51 |
| 1         | 16,652 | 16,522 |    130 |      1.21 |           — |      4.74 |        107.53 |        26.96 |            44 / 50 |
| 1         | 17,261 | 16,747 |    514 |      2.87 |        6.17 |      6.35 |        179.19 |        27.31 |            41 / 53 |
| 3         | 16,427 |      0 | 16,427 |     79.63 |           — |     86.32 |        206.33 |        14.20 |            61 / 99 |
| 3         | 16,652 | 16,522 |    130 |      1.21 |        3.43 |      4.37 |        107.99 |        30.11 |            64 / 90 |
| 3         | 17,260 | 16,747 |    513 |      2.90 |           — |      5.97 |        177.19 |        30.99 |            63 / 95 |

Three-token drafts gave the fastest cached decode. Compared with
the [earlier control](#03410402-pst--qwen4-startup-pressure-and-fresh-16k-code)
at 22.27 and 21.94 tokens/s, that is a 35% and 41% gain.
The first short addition in the new control ran unusually slowly.
Fresh requests favored drafting off. Peak GPU active memory including
the desktop was 18.54 GiB with one-token drafts, 18.55 GiB with three
and 17.89 GiB with drafting off. The different reasoning lengths
and variable host load limit comparisons of visible latency.

### 06:28–06:34 · Qwen4 64k attempt and pause

With three-token drafts and the same allocation, a fresh request
using 65,493 source tokens plus instructions and template reached
50,701 tokens in the last progress report. The host guard stopped
prefill at 26.84% full memory PSI with 5.53 GiB available. Peak GPU
active memory was 18.75 GiB. No decode result or matched control
at this depth. Retry with a smaller allocation before committing
to a long-context MTP preset.

The Neutrino-2 build source transfer stopped at 18,742,576 of
27,819,849 compressed bytes. Resume from the Nix cache and verify
the source against the pinned llama.cpp 1.1.1 hash before building.
No new model weights were downloaded in this wave.

### 06:56 PST · Qwen4 drafting at 64k with a smaller allocation

Repeat the [64k attempt](#06280634--qwen4-64k-attempt-and-pause)
with a 98,304-position slot. The request uses 65,493 source tokens
and 43 tokens of instructions and template. Keep b13676, all layers
on Arc, lazy CPU embeddings, 512/512 batches, Q4_0 K/V and reasoning.
Use the [same cache advice](#03410402-pst--qwen4-startup-pressure-and-fresh-16k-code)
during startup. The server group has a 19 GiB limit and no swap.
The fast guard checks every 250 ms. It stops on AC loss, less than
2.8 GiB available, at least 24% full memory PSI over 10 s, more than
1.5 GiB of swap growth or more than 128 MiB of disk swap growth.

Run three-token MTP with Q4_0 draft K/V first. The comparison starts
a separate server with drafting off. Each run replays its own assistant
messages including reasoning. Request 96 tokens of debugging tips
after the initial prompt and each of two additions from the same Nix
file. Then ask for Python binary search with annotations and tests,
allowing up to 512 tokens. This measures generation speed, with no
scoring of the generated code.

First and Visible are seconds to first streamed output and to visible
text. A dash under Visible means the entire budget went to reasoning.
Total is wall time for the request. It excludes server load.

| MTP limit |  Input | Cached |    New | Output | First (s) | Visible (s) | Total (s) | Prefill tok/s | Decode tok/s | Accepted / drafted |
| --------- | -----: | -----: | -----: | -----: | --------: | ----------: | --------: | ------------: | -----------: | -----------------: |
| 3         | 65,536 |      0 | 65,536 |     96 |    370.66 |           — |    375.72 |        176.83 |        18.75 |           58 / 110 |
| 3         | 65,761 | 65,631 |    130 |     96 |      1.55 |        2.50 |      5.75 |         85.30 |        22.58 |           58 / 108 |
| 3         | 66,369 | 65,856 |    513 |     96 |      3.73 |           — |      6.65 |        138.31 |        32.49 |            66 / 87 |
| 3         | 66,591 | 66,464 |    127 |    512 |      1.37 |           — |     18.55 |         94.06 |        29.73 |          340 / 510 |
| Off       | 65,536 |      0 | 65,536 |     96 |    316.78 |      320.42 |    321.71 |        206.90 |        19.29 |                  — |
| Off       | 65,760 | 65,631 |    129 |     96 |      1.64 |           — |      6.31 |         79.21 |        20.34 |                  — |
| Off       | 66,369 | 65,855 |    514 |     96 |      3.24 |        6.36 |      7.88 |        159.54 |        20.47 |                  — |
| Off       | 66,590 | 66,464 |    126 |    512 |      1.32 |           — |     26.13 |         96.47 |        20.60 |                  — |

**Drafting saved 9.37 s on the three cached turns but cost 54.01 s on
the first request.** Summing unrounded request times gives 406.68 s
with drafting versus 362.04 s without for the same 800 output tokens.
The cached turns took 30.96 s versus 40.33 s. The final decode was
44% faster with drafting. Both final requests spent all 512 tokens on
reasoning. Neither produced visible code.

Both runs held AC, performance and 27 W MMIO PL1. Main KV buffers
used 540 + 135 MiB. Drafting added 54 + 13.5 MiB of KV buffers.
The server reported 17,056 versus 16,585 MiB total Vulkan memory.
The following host measurements include the desktop.

| MTP limit |    Load | Wait for pressure to settle | Peak GPU active | Minimum available RAM | Peak full PSI |
| --------- | ------: | --------------------------: | --------------: | --------------------: | ------------: |
| 3         | 15.07 s |                     12.03 s |       18.38 GiB |              5.25 GiB |        21.70% |
| Off       | 17.58 s |                     18.03 s |       17.57 GiB |              6.60 GiB |        15.94% |

This pair alone cannot establish how much the smaller allocation helped.
Memory pressure varied between runs.

### 07:11–07:15 · Sustained decode after restoring 64k

Use the existing [MiniCPM5](#22032216--minicpm5-through-120k) and
[Flint](#0137-onward--flint-with-a-growing-prompt) slots saved at the
65,536-token milestone. Replay the first 24 messages of each original
conversation. The histories contain synthetic text and each model's
own responses. They differ from Qwen4's fresh code prompts.

Keep b13676, 163,840 positions, Q4_0 K/V, batches of 512, resident
experts and no drafting. Keep reasoning off for MiniCPM5 and on for
Flint as in the saved sessions. Append the same three user turns to
both histories. Each adds 96 filler words and asks for a numbered list
of Python debugging tips. Force 512 generated tokens per turn, including
reasoning, and replay each response. Check for reuse within 16 tokens
of the prior history and fewer than 250 new input tokens per turn.

| Model    | Turn |  Input | Cached | New | First (s) | Total (s) | Decode tok/s |
| -------- | ---: | -----: | -----: | --: | --------: | --------: | -----------: |
| MiniCPM5 |    1 | 66,609 | 66,472 | 137 |      3.83 |     30.72 |        19.00 |
| MiniCPM5 |    2 | 67,257 | 67,120 | 137 |      2.21 |     27.77 |        19.99 |
| MiniCPM5 |    3 | 67,905 | 67,768 | 137 |      2.22 |     27.80 |        19.97 |
| Flint    |    1 | 66,561 | 66,436 | 125 |      2.29 |     28.80 |        19.15 |
| Flint    |    2 | 67,197 | 67,072 | 125 |      1.62 |     28.32 |        19.10 |

**Flint's third turn failed the reuse check.** The 67,832-token prompt
reused 67,576 tokens, 133 short of the previous prompt plus output.
The server confirmed 256 prompt tokens evaluated in 3.11 s. It streamed
all 512 tokens at 19.02 tokens/s before the harness rejected the row.
The logs do not establish why the prefix differed.

MiniCPM5 showed text on every turn. Flint spent all three budgets on
reasoning. The servers loaded in 7.29 and 13.31 s and restored their
slots in 197 and 246 ms respectively. On AC at performance and 27 W
MMIO PL1, peak GPU active memory including the desktop was 11.11 and
16.26 GiB. Minimum available RAM was 9.56 and 8.60 GiB. These are
throughput measurements with different templates and reasoning modes.

### 07:16–07:18 · Qwen4 reverse order, first attempt

Start with drafting off at the [same allocation](#0656-pst--qwen4-drafting-at-64k-with-a-smaller-allocation).
Raise the cap on the final coding turn to 2,048 tokens. During the
first prefill, the last progress report showed 16,397 of 65,536
tokens. The guard stopped the run at 26.29% full memory PSI with
6.60 GiB available. The MTP half did not start. A smaller allocation
alone cannot guarantee that a run will finish.

### 07:19–07:32 · Qwen4 reverse order and AC loss

Retry [the reverse pair](#07160718--qwen4-reverse-order-first-attempt)
after full memory PSI returned to zero. Keep the same pressure limits.
Drafting off completed on AC in performance mode. MMIO PL1 ranged
from 22.38 to 27 W. Peak GPU active memory was 17.68 GiB including
the desktop. Available RAM stayed above 6.3 GiB and full memory PSI
peaked at 14.80%. Startup took 19.09 s plus 22.02 s for pressure to
settle. Request times exclude both.

|  Input | Cached |    New | Output | First (s) | Visible (s) | Total (s) | Prefill tok/s | Decode tok/s |
| -----: | -----: | -----: | -----: | --------: | ----------: | --------: | ------------: | -----------: |
| 65,536 |      0 | 65,536 |     96 |    318.16 |      321.92 |    323.19 |        206.00 |        18.91 |
| 65,760 | 65,631 |    129 |     96 |      2.02 |           — |      6.65 |         64.52 |        20.54 |
| 66,369 | 65,855 |    514 |     96 |      3.21 |        6.33 |      7.83 |        160.86 |        20.57 |
| 66,590 | 66,464 |    126 |  2,048 |      1.37 |           — |     99.44 |         93.07 |        20.87 |

The coding request used all 2,048 tokens for reasoning. It produced
no visible text in 99.44 s. The server reported no input truncation.
Three-token MTP started next. Its last progress report showed 42,509
of 65,536 input tokens before the AC guard stopped it at 07:31:59.
There is no matched 2,048-token result. The benchmark server exited
and the installed router remained idle.

### Neutrino-2 headless build

Use the [same 12 patches](#05010520--neutrino-2-build-preparation)
in flake order on top of `llama-cpp-vulkan` 1.1.1 from Ducktape's
[nixpkgs-unstable pin](https://github.com/NixOS/nixpkgs/tree/a349d4b3ce421fa2a68b233bf13609665ebf0884).
Disable `LLAMA_BUILD_UI` and `LLAMA_USE_PREBUILT_UI`, unset `npmDeps`,
remove `npmConfigHook` and `nodejs_latest` from native build inputs
and clear the UI preparation in `preConfigure`. Keep the package's
test suite enabled.

On Wyrm2 the first build passed all 59 enabled tests but failed Nix's
RPATH check. Copying `bin/test-backend-ops` directly left references
to the temporary build directory. Append
`install(TARGETS test-backend-ops RUNTIME)` to `tests/CMakeLists.txt`
in `postPatch` so CMake installs the binary with the package library
paths.

The corrected package built on Wyrm2 with all 59 enabled tests passing.
Rugged independently verified the complete 27,819,849-byte Nix source
archive and the uncompressed NAR against their pinned hashes at 07:27.
The offline dry run on Rugged selected the same package derivation as
Wyrm2. AC loss prevented the first queued build from starting.

### 08:15 · Qwen4 after reconnecting AC

The same 98,304-position MTP configuration from the [reverse pair](#07190732--qwen4-reverse-order-and-ac-loss)
loaded in 11.55 s. The last progress report showed 21,005 of 65,536
input tokens. At 08:15:28 the fast guard stopped the server with full
memory PSI at 26.28%, 6.2 GiB available and 17.97 GiB of active GPU
memory. The build and model transfer below started after this stop.

### 08:16–08:23 · Neutrino-2 on Intel Arc

Rugged built the [headless package](#neutrino-2-headless-build)
offline with five cores. All 59 enabled CTest cases passed. Select
Intel Mesa explicitly and run only the port's custom operations
against the CPU reference from the same package.

```bash
VK_DRIVER_FILES=/run/opengl-driver/share/vulkan/icd.d/intel_icd.x86_64.json \
  test-backend-ops test -b Vulkan0 -j 1 -o 'INKLING2_.*,MUL_MAT_ID_TB'
```

Vulkan0 identified itself as Intel(R) Graphics (LNL). All **338/338**
comparisons passed on Rugged at 08:23:24, including 306 `INKLING2_*`
cases and 32 `MUL_MAT_ID_TB` cases. The backend filter skipped running
CPU as a second device under test. These checks exercise the kernels
without weights. Model fit, generation speed and tool parsing remain
unmeasured.

### 08:30 · Muse Glimmer 1.5 on Arc

On AC and hotel Wi-Fi, the pinned [INT4 model](#0140--muse-glimmer-15)
returned the last 4 MiB in 0.56 s. Reuse the partial file and cached
chunks, bind the remaining requests to Wi-Fi, check each byte range
and cap the transfer at 6 MiB/s. The resumed download ran from 08:16:53
to 08:30:05. The 96 ranges delivered 4,732,488,706 bytes in 792 s
(5.98 MB/s including disk writes). At 08:30:17 all 15,686,273,440 bytes matched
the pinned SHA-256. The DFlash-2 drafter was left out.

On Rugged, run b13676 with 32,768 positions, Q4_0 K/V, flash attention,
batch and microbatch 512, one slot, direct I/O, no warmup,
`--reasoning auto` and `--spec-type none`. Keep the same AC, router,
memory pressure, 19 GiB cgroup and zero cgroup swap guards. All 53
layers offloaded to Vulkan. The model buffers used 14,225.66 MiB
on Vulkan0 and 721.43 MiB on Vulkan_Host. The two Vulkan0 KV buffers
totaled 144.42 MiB. Startup took 24.12 s, plus 28.03 s for pressure
to settle. Neither delay is included in request times.

The direct tool test passed. The model requested the expected path
and reported the marker from the simulated file. The tool result
reused 681 of the preceding 789 input and output tokens. The short
synthetic request used all 128 tokens without visible text. The
remaining requests used a C++ prefix and two Nix fragments. Preserve
reasoning across turns and ignore EOS for the fixed-length speed tests.

| Request         | Input | Cached |   New | Output | First (s) | Visible (s) | Total (s) | Prefill tok/s | Decode tok/s |
| --------------- | ----: | -----: | ----: | -----: | --------: | ----------: | --------: | ------------: | -----------: |
| Tool call       |   686 |      0 |   686 |    103 |      5.23 |       10.91 |     20.58 |        145.46 |         6.43 |
| Tool result     |   818 |    681 |   137 |     40 |      1.82 |        6.07 |      7.46 |        101.81 |         6.39 |
| Short           |   631 |      0 |   631 |    128 |      4.56 |           — |     23.67 |        154.04 |         6.49 |
| C++             | 4,266 |    145 | 4,121 |    160 |     22.68 |           — |     51.28 |        185.62 |         5.47 |
| First addition  | 4,547 |  4,425 |   122 |    160 |      2.05 |           — |     26.53 |         77.87 |         6.37 |
| Second addition | 5,212 |  4,706 |   506 |    160 |      3.65 |           — |     36.56 |        160.48 |         4.76 |

The C++ request reused 145 tokens. Both additions reused all but one
token of the previous input plus output. All three code requests spent
the 160-token limit on reasoning with no visible code. No input was
truncated. The 32k allocation and 5,212-token maximum input here
do not establish speed at 32k occupancy.

All 107 samples were on AC in performance mode with MMIO PL1 at 27 W.
GPU active memory peaked at 15.98 GiB including the desktop. Available
RAM fell to 7.82 GiB and full memory PSI reached 21.62% against the
24% stop threshold. The run finished at 08:34:15. Only the installed
router remained, with no loaded model.

### 08:38 · Qwen4 with a higher pressure cutoff

Another attempt with the [same MTP settings](#0656-pst--qwen4-drafting-at-64k-with-a-smaller-allocation)
started with 24.31 GiB available in the first samples. The 24% full
memory PSI guard stopped prefill at 08:39:39. The last report showed
4,109 of 65,536 input tokens. Full PSI reached 24.85% with 6.75 GiB
still available.

For the next run, raise the immediate and sustained full PSI cutoffs
to 50% in an isolated copy of the harness. Keep the [other guards](#0656-pst--qwen4-drafting-at-64k-with-a-smaller-allocation),
including the available RAM, swap, AC and temperature checks. The
[Linux PSI](https://docs.kernel.org/accounting/psi.html) field
`full avg10` in `/proc/pressure/memory` estimates the recent fraction
of time that all non-idle tasks stalled simultaneously on memory.
A higher limit allows longer desktop stalls.

The 08:44:25 run also performed a short tool round trip before the
64k request, because the isolated directory lacked the saved history
marker. The Neutrino download overlapped the run and paused for
pressure. Account for those differences when comparing prefill with
the earlier drafting-off run.

The tool check passed. Loading took 25.16 s followed by 18.02 s
for pressure to settle. Request times exclude both and the tool check.

|  Input | Cached |    New | Output | First (s) | Visible (s) | Total (s) | Prefill tok/s | Decode tok/s | Accepted / drafted |
| -----: | -----: | -----: | -----: | --------: | ----------: | --------: | ------------: | -----------: | -----------------: |
| 65,536 |      0 | 65,536 |     96 |    382.08 |           — |    386.66 |        171.53 |        20.76 |           58 / 110 |
| 65,761 | 65,631 |    130 |     96 |      1.41 |        2.33 |      5.17 |         93.20 |        25.29 |           58 / 108 |
| 66,369 | 65,856 |    513 |     96 |      3.73 |           — |      6.69 |        138.29 |        32.06 |            66 / 87 |
| 66,591 | 66,464 |    127 |  2,048 |      1.37 |           — |     74.52 |         94.39 |        27.99 |      1,385 / 1,983 |

Each follow-up reused all but one prior token. No input was truncated.
Compared with the [earlier run without drafting](#07190732--qwen4-reverse-order-and-ac-loss),
the last turn took 74.52 s versus 99.44 s. Both used all 2,048 tokens
for reasoning without showing code. The fresh request took 386.66 s
versus 323.19 s. Across all four requests, drafting took about 36 s
longer despite the faster cached turns.

All 245 samples were on AC in performance mode. MMIO PL1 ranged from
22 to 27 W. GPU active memory peaked at 18.44 GiB including the
desktop, available RAM fell to 5.07 GiB, and full memory PSI reached
38.04%. The run completed at 08:53:10. Keep the higher cutoff confined
to this experiment.

### 08:55 · Neutrino-2 inference on Arc

Rugged finished downloading the [server weights and draft head](#neutrino-2-feasibility-on-arc)
at 08:55:36 over hotel Wi-Fi. Both byte counts and SHA-256 values
matched. The [server](https://huggingface.co/FermionResearch/Neutrino-2/tree/8b242b071c7ff77d34a57c42deb4450d36ce7c27)
and [draft](https://huggingface.co/FermionResearch/Neutrino-2-Draft/tree/3fe722ca90d186221731f2a438c72f28e44756d3)
revisions are pinned separately. The download used 48 MiB ranges,
bound to the Wi-Fi interface with a 6 MiB/s cap.

Use the [port's converter](https://github.com/danslo/neutrino2-vulkan/blob/b2f73316b31148bb974b6c102c0ff1600ea58b9e/convert_neutrino2_to_gguf.py)
with three jobs, Fermion 0.3.26 and the patched llama.cpp package's
`gguf-py`. The packed model finished at 08:56:16. Full memory PSI
was then 9.01%, above the converter's 3% startup limit. Wait for
pressure to settle and recheck both inputs before converting the
draft head.

| Local GGUF      |         Bytes | SHA-256                                                            |
| --------------- | ------------: | ------------------------------------------------------------------ |
| Packed model    | 5,230,669,216 | `a32f4c73330097b03594ae6def004945e364fb3cb3b359a89084df1488abe1fc` |
| Q4_0 draft head |   244,742,592 | `788b0bf140d314421aa28bb0f952abc6970b81345c79dab6a2ff2314241c9c51` |

Run the [headless build](#neutrino-2-headless-build) on Intel Arc
with 65,536 positions, F16 K/V, flash attention and 512-token batches
and microbatches. Use one slot, direct I/O, no startup warmup and
no RAM prompt cache outside the slot. Set reasoning to auto with a
4,096-token reasoning budget. Individual requests have smaller output
limits. Use temperature 0 and seed 753. Compare speculation off,
`draft-dspark`, and `ngram-mod,draft-dspark` with the same 3-token
draft limit and 128-token draft microbatch for both drafting modes.

Repeat the [Muse workload](#0830--muse-glimmer-15-on-arc). Ask for a
`read_file` call, supply a synthetic marker if the call is correct
and check the reply. Follow with a short prompt and three requests for
Python binary search and tests using C++ and Nix input. Keep earlier
reasoning in the message history. Use the actual prompt counts for
each request because tokenization and the chat template can differ.

With drafting off, llama.cpp put all 49 layers on Vulkan0. It
reported 4,509.85 MiB for the model, K/V buffers of 2,048 and
240 MiB, a 3.66 MiB recurrent buffer and a 318.07 MiB compute
buffer. The model loaded in 3.28 s. Across 34 samples, GPU active
memory peaked at 8.68 GiB including the desktop. Available RAM stayed
at or above 14.01 GiB and full memory PSI peaked at 6.70%.

With `draft-dspark` alone, all four draft layers also ran on Vulkan0.
Loading took 4.77 s followed by 16.02 s for pressure to settle. Across
37 samples, GPU active memory peaked at 9.20 GiB, available RAM fell to
13.63 GiB and full memory PSI peaked at 7.00%.

With both methods enabled, loading took 3.27 s. Across 29 samples,
GPU active memory peaked at 9.19 GiB, available RAM fell to 13.68 GiB
and full memory PSI peaked at 0.54%. All three runs were on AC in
performance mode at 27 W MMIO PL1. Request timings exclude loading
and settling.

| Mode  | Request | Input | Cached |   New | Output | First (s) | Visible (s) | Total (s) | Prefill tok/s | Decode tok/s | Accepted / drafted |
| ----- | ------- | ----: | -----: | ----: | -----: | --------: | ----------: | --------: | ------------: | -----------: | -----------------: |
| Off   | Call    |   147 |      0 |   147 |     67 |      1.66 |        3.38 |      4.24 |        101.01 |        23.73 |                  — |
| Off   | Result  |   229 |    213 |    16 |     89 |      0.39 |        3.57 |      3.97 |         52.83 |        23.99 |                  — |
| Off   | Short   |   515 |      0 |   515 |    128 |      3.72 |           — |     10.82 |        195.26 |        15.53 |                  — |
| Off   | C++     | 4,149 |     31 | 4,118 |    160 |     18.98 |           — |     26.42 |        218.24 |        21.07 |                  — |
| Off   | Add 1   | 4,429 |  4,308 |   121 |    160 |      1.15 |           — |      8.48 |        116.22 |        21.40 |                  — |
| Off   | Add 2   | 5,093 |  4,588 |   505 |    160 |      2.89 |           — |     10.33 |        181.34 |        21.10 |                  — |
| Draft | Call    |   147 |      0 |   147 |     67 |      1.39 |        2.34 |      2.75 |        113.62 |        45.39 |            49 / 54 |
| Draft | Result  |   229 |    214 |    15 |     49 |      0.39 |        1.52 |      1.67 |         49.43 |        35.22 |            31 / 51 |
| Draft | Short   |   515 |      0 |   515 |    128 |      2.43 |           — |      6.35 |        220.13 |        31.67 |           79 / 140 |
| Draft | C++     | 4,149 |     31 | 4,118 |    160 |     18.83 |           — |     24.71 |        219.90 |        26.61 |           97 / 185 |
| Draft | Add 1   | 4,429 |  4,308 |   121 |    160 |      1.18 |           — |      7.34 |        112.69 |        25.41 |           94 / 194 |
| Draft | Add 2   | 5,093 |  4,588 |   505 |    160 |      2.93 |           — |      9.39 |        178.91 |        24.25 |           93 / 197 |
| Both  | Call    |   147 |      0 |   147 |     67 |      1.14 |        2.09 |      2.49 |        140.35 |        45.68 |            49 / 54 |
| Both  | Result  |   229 |    214 |    15 |     49 |      0.39 |        1.52 |      1.68 |         50.11 |        34.80 |            31 / 51 |
| Both  | Short   |   515 |      0 |   515 |    128 |      2.48 |           — |      6.45 |        215.56 |        31.28 |           79 / 140 |
| Both  | C++     | 4,149 |     31 | 4,118 |    160 |     19.05 |           — |     24.95 |        217.44 |        26.49 |           97 / 185 |
| Both  | Add 1   | 4,429 |  4,308 |   121 |    160 |      1.27 |           — |      7.68 |        104.52 |        24.42 |           94 / 194 |
| Both  | Add 2   | 5,093 |  4,588 |   505 |    160 |      3.04 |           — |      9.54 |        172.47 |        24.09 |           93 / 197 |

All three tool checks passed. Each code follow-up reused all but one
prior token. No input was truncated. The three code requests took
45.23 s without drafting, 41.44 s with the draft head alone and 42.16 s
with both methods. With both enabled, `ngram-mod` proposed zero tokens
across the six requests. The draft head supplied all 821 proposals,
of which the model accepted 443. Each mode ran once. The small timing
difference between drafting modes does not establish a winner.

All nine code replies used the entire 160-token budget for reasoning.
This measures throughput and cache reuse at **4,149–5,093** input
tokens. Coding quality and draft behavior beyond 32k remain open.
The benchmark server exited and the installed router was idle.
