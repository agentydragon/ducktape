# Rugged coding experiments, December 23, 2026

**Running log.** Times below are local to Rugged (PST). The goal is to
minimize time to a working, independently checked change across several
OpenCode turns. Start with at least 64k usable context, aim for 128k,
and measure how much of the previous turn the server actually reuses.
See [Rugged local LLMs](../../rugged_local_llm.md) for the installed
profiles and previous qualification runs.

## 15:32–15:40 · Installed baseline

The single-model llama.cpp router ran Qwen3.5 9B Q4_K_M on the Arc iGPU
with build b12977 (1579b02), one slot, 139,264 positions, flash attention,
Q4_0 K and V, batch and microbatch 256, reasoning off and no speculation.
The 9B artifact is pinned in the
[router manifest](../../../../../nix/nixos/hosts/rugged/llama_router_artifacts.json).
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

Two standalone sessions solved the same [frozen JSON Lines task](../2026-10-13_rugged_coding/smoke_7910/selected_task.json)
with the installed 9B model. Each read both files, wrote the implementation
and ran the requested tests. The
[Bazel-built verifier](../../../../../x/local_llm/eval/verify_generated_coding_task.py)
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
  and measure physical reads. [Wyrm2's fast Basalt run](../2026-12-15_basalt_long_agents/README.md)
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
