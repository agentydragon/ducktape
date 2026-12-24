# Rugged local coding experiment plan

Use this file to decide what to run next. Record measurements, including
unsuccessful attempts, in the [running log](README.md). The
[Rugged guide](../../rugged_local_llm.md) describes the installed system.
A candidate is experimental until its Nix configuration and live behavior
have both been checked.

## What to optimize

Choose a model that can make a correct change, handle tools and continue
the task after a large amount of history. Give priority to coding ability,
usable context and sustained generation speed. For configurations that
solve the same task, compare time to the independently verified result,
including retries. Keep a faster option and a stronger option if they serve
different needs. Power consumption is secondary.

| Measure        | Working target                                            | How to check                                                                                                                                                    |
| -------------- | --------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Coding         | Correct files and behavior across turns                   | Use published coding evaluations to shortlist. Score generated files in isolation with untouched fixtures and tests. Count retries and false completion claims. |
| Usable history | At least 64k, preferably 128k or more                     | Subtract OpenCode's effective compaction reserve. Check actual processed tokens, truncation, recall and a follow-up at depth.                                   |
| Decode         | At least 15 tokens/s sustained                            | Record server decode rate by occupied context depth, including cached requests.                                                                                 |
| Response       | Fresh 4k under 20 s, small cached follow-up under 5 s     | Report load separately. Time to first reasoning token, visible text or tool call can differ.                                                                    |
| Agent          | No compaction on a short task and no unbounded retry loop | Check OpenCode session events, repeated actions and tool results. Apply a step cap and an independent request limit during tests.                               |

These are targets for comparing tradeoffs. A fast model that fails to
edit the workspace cannot qualify on speed. The installed 32k profile
can reach compaction with very little room for work after the initial
instructions, tools and client reserve. The 0.8B model has a long
allocation but has repeated invalid JavaScript calls. The single-model
router also makes accidental model switches costly.

## Schedule and decision points

The initial budget is about 12 hours from 15:31 PST on December 23.
Overlap weight downloads with the following stages. Run one inference
server at a time. Move tests earlier when weights become available and
stop spending time on combinations that have lost on both speed and
quality.

| Original window | Work                                               | Progress at 19:28 PST                                                                                                                                                                        |
| --------------- | -------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Hours 0–1       | Baseline, isolation, verifier and pinned downloads | Done. The installed model passed the frozen task and a failing control established that the verifier detects an unchanged starter.                                                           |
| Hours 1–3       | Compare runtimes with identical Qwen3.5 9B weights | Initial comparison done. Vulkan b13676 leads at the large allocation. Source build and router passed. #27582 merged. Verify 9B history reuse through the router after the interrupted trial. |
| Hours 3–5       | Screen coding models                               | Started early. Ornith passed a two-turn task. MiniCPM5 passed the tool check with 1.5 and 3 GiB expert caches. Qwen4 and Flint are downloading. MiMo is queued.                              |
| Hours 5–8       | Tune finalists                                     | In progress. Prefix reuse, KV, batch and power screens are in the log. Sparse placement and alternate weight quants remain open.                                                             |
| Hours 8–11      | Qualify long history and actual OpenCode behavior  | Small resumed edits done. Bounded tool output checked. Ornith retrieved 2/3 at both 64k and 96k. The guard interrupted 128k. Focus remaining agent time on multi-file coding.                |
| Hours 11–12     | Repeat finalists and prepare the recommendation    | Pending. Repeat important pairs in reverse order, include a sustained performance hold, check desktop impact and validate the selected configuration.                                        |

## Model coverage

Use the [pinned candidate table and published results](README.md#1710-onward--model-selection)
to distinguish original checkpoints from their local quantizations. The
first wave should answer a different question with each model.

- **Installed Qwen3.5 9B Q4_K_M** is the reference for runtime comparisons
  and a usable fallback. Check whether a template change fixes live
  resume without breaking tool parsing.
- **Qwen3 4B Instruct 2507** tests the fastest installed option at 96k.
  **Eliminated for coding.** Twice it reported a change without touching
  the files. Do not spend further runs on model-specific instructions
  to compensate for basic failures to act.
- **Ornith 1.5 9B Q4_K_M** tests whether further training improves agent
  behavior at the same memory cost. Prioritize a long-context run, then
  increase KV or weight precision if quality warrants it.
- **MiniCPM5 15B-A2.5B Q4_K_M** is the smaller sparse candidate. Check
  its tool format, long-context cost and resident vs streamed experts.
- **Flint 1.1 UD-IQ3_XXS** tests whether stronger published coding
  results survive a small quant. Check reasoning replay, actual memory
  headroom and the cost of expert misses before increasing context.
- **Qwen4 35B-A3B UD-IQ3_XXS** was deferred in the original plan because
  of memory pressure. The SSD experiment brings it into this wave. Check
  sparse access to the separate 11.52 GB embedding table as well as expert
  placement. Verify the backend supports its attention and tool format.
- **MiMo V2.6 Distill Qwen 9B Q4_K_M** offers a second reasoning-focused
  alternative at a similar size to the installed model.

Keep Qwen3.6 35B-A3B, Gemma 4 12B and K2 Horizon 7B as reserves if the
first wave exposes a gap. Check recent publisher releases, native context,
actual GGUF shard sizes, model support and tool templates before adding
another large download. Record any exclusion that changes the shortlist.
An advertised context window or a publisher's full-precision benchmark
does not qualify a local setup.

## Runtime experiments

Use direct streaming requests for inference measurements. Replay captured
fixture requests to isolate formatting changes. Reserve live OpenCode
sessions for client and agent behavior. Change one variable at a time in
the final comparisons. Label exploratory combinations.

| Axis                   | Covered                                                                                                                                                                                                                                | Remaining decision                                                                                                                                                                                                                                                                                                                               |
| ---------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Engine and device      | Installed and upstream Vulkan, SYCL FP16, OpenVINO GPU, CPU on four P-cores and all eight cores                                                                                                                                        | [Source build](https://github.com/agentydragon/ducktape/pull/27582) passed. Verify the matched 16k result. Revisit SYCL if short allocation speed survives at useful context. Defer the NPU given the [Lunar Lake limitation](https://github.com/ggml-org/llama.cpp/blob/b13676/docs/backend/OPENVINO.md) and low priority of battery operation. |
| Workload               | Load time, 512, 4k and 16k inputs, small and large tool results, cached follow-ups targeting 128, 512 and 2,048 new tokens                                                                                                             | Add fresh 32k and progressive 16k, 32k, 64k, 96k, 128k retrieval. Measure actual new and reused tokens at each step. Test beyond 128k only if it helps a finalist.                                                                                                                                                                               |
| Weights and KV         | 4-bit dense weights. F16, Q8_0, Q8_0 K with Q4_0 V, and Q4_0 KV at short depth                                                                                                                                                         | Repeat the Ornith retrieval check at Q8 through 64k. Consider Q5_K_M or IQ4 against a finalist's smaller quant. Include model, recurrent state, checkpoints and compute buffers in sizing.                                                                                                                                                       |
| Batching and attention | Equal batch and microbatch 256, 512, 1024. Flash attention on, installed 4B control off                                                                                                                                                | Separate batch 2048 from microbatch 128–1024. Only compare flash attention off on supported types.                                                                                                                                                                                                                                               |
| CPU and cache          | Automatic scheduling, explicit thread counts, one combined polling, checkpoint and RAM-cache trial                                                                                                                                     | Isolate any useful settings. Measure prefix retention after tool output, a new user request, restart and a model switch.                                                                                                                                                                                                                         |
| Sparse inference       | Confirmed MiniCPM5 direct I/O under a 6 GiB limit with the upstream [expert cache](https://github.com/ggml-org/llama.cpp/blob/b13676/docs/moe-cache.md) and checked the [Basalt reference](../2026-12-15_basalt_long_agents/README.md) | Compare resident GPU, CPU or hybrid, mmap and forced direct I/O. Distinguish cold startup, prefill and steady decode. Check server placement, cache hits, actual physical reads, memory pressure and throughput.                                                                                                                                 |
| Speculation            | Low n-gram acceptance on synthetic text                                                                                                                                                                                                | Check edited code with repeated spans. Try compatible MTP or draft weights when available and memory permits. Require measured acceptance and a net speed gain.                                                                                                                                                                                  |
| Reasoning and sampling | Disabled and bounded reasoning, recorded reasoning replay                                                                                                                                                                              | Test publisher settings and controlled alternatives. Include thinking time, actual tool calls, output limits and correctness.                                                                                                                                                                                                                    |

## OpenCode and coding checks

Use the [existing evaluation infrastructure](../../../../../x/local_llm/eval/README.md)
and an isolated work directory with no external network or credentials.
Keep the daily launcher's normal permissions separate from the evaluation
agent's permissions. Do not copy private sessions into the PR.

- **Done** — run the frozen failing JSON Lines starter, implement the
  transformation, resume in the same home and add a CLI in a second
  module. Check file contents, unchanged tests, exit status, stdout and
  line-number diagnostics outside the agent.
- **Done in small sessions** — compare direct tools and JavaScript
  availability. Require actual execution for the JavaScript probe. Track
  recovery from invalid calls and repeated unchanged tool output.
- **Controls checked** — diagnose a failing interval billing calculation, locate the relevant
  code and make coordinated edits. Continue after substantial history
  and verify earlier requirements still hold.
- **Closed** — tool output limits and first-request overhead measured.
  Stop tuning the client. Use a fixed harness to verify the coding
  finalists. Keep an explicit selector for the previous model.

## Controls and handoff

Keep the laptop on AC for comparisons. Sample actual profile, power
limits, temperature, GPU activity, available memory, swap and pressure.
Use temporary performance holds for finalists and let them release on
exit. Apply the [stop conditions](README.md#controls-and-interpretation)
and preserve failed attempts separately. Do not evict the system page
cache or overwrite provisioned model blobs.

Publish results here as runs finish. Keep the final recommendation in
the Rugged guide. Distinguish the existing service, an experiment, a
reviewed Nix change and a live activation. Check configuration evaluation,
model pins, router loading, the selected client and a rollback path before
recommending the change. Leave the router available, stop temporary
servers and restore the original power settings after testing.
