# Rugged local coding experiment plan

Use this file to decide what to run next. Record measurements, including
unsuccessful attempts, in the [running log](README.md). The
[Rugged guide](../../README.md) describes the installed system.
A candidate is experimental until its Nix configuration and live behavior
have both been checked.

## Status on December 25 at 09:40 PST

The [fresh Qwen4 code run](README.md#04020416--fresh-128k-code-after-clearing-the-slot)
completed with both cached follow-ups. [Three-token drafting](README.md#05250534--qwen4-drafting-at-16k)
led on cached 16k turns. Memory pressure stopped the
[64k attempt](README.md#06280634--qwen4-64k-attempt-and-pause).
[Both 64k runs](README.md#0656-pst--qwen4-drafting-at-64k-with-a-smaller-allocation)
completed at 98,304 positions. MTP saved 9.37 s across three cached
turns. Drafting off saved about 45 s across the full sequence.
In the [reverse pair](README.md#07190732--qwen4-reverse-order-and-ac-loss),
drafting off produced no visible code in 2,048 tokens. AC loss
stopped MTP during prefill. [Memory pressure](README.md#0815--qwen4-after-reconnecting-ac)
stopped the next attempt on AC.

[Qwen4 with reasoning](README.md#0404-onward--qwen4-with-reasoning-at-depth)
passed the tool check. [Matched requests at 96k](README.md#04360440--matched-qwen4-layer-placement)
favor full offload over 37 layers for warm use. The [growth test](README.md#04400446--qwen4-at-128k-after-restores)
reached 131,904 input tokens across restores. Pressure stopped both
layer placements on some extensions. Flint and the two OpenCode
selector removals merged in #27688 and #27691. The MiniCPM5 and Flint
blobs are cached. The installed launcher and running b13676 router
now include both presets. No generation was requested on battery.

[Restored 64k histories](README.md#07110715--sustained-decode-after-restoring-64k)
ran at about 19–20 tokens/s for both models. MiniCPM5 returned visible
text on all three turns. Flint used the full budgets for reasoning
and missed the cache reuse target on its third turn.

## December 25 priorities

Keep model downloads paused on limited bandwidth. Check AC,
profile and available RAM. Keep the pressure guards and use the direct
server for timings. Rank coding ability by [external evaluations](README.md#independent-coding-evaluations).

1. **Use Qwen4 as the baseline.** The 131,115-token prefill took
   774.82 s to first reasoning. The two cached additions reached
   visible text in 5.57 and 7.16 s at 18.17 and 18.65 tokens/s.
   [Three-token MTP at 64k](README.md#0838--qwen4-with-a-higher-pressure-cutoff)
   cut the cached 2,048-token turn from 99.44 to 74.52 s. Neither
   mode showed code within that budget. To measure time
   to visible code, test a bounded reasoning budget separately and
   compare both modes under that same limit.
   Keep the pressure guard and record actual context occupancy.
2. **Evaluate [Muse Glimmer 1.5 INT4](README.md#0830--muse-glimmer-15-on-arc).**
   The verified model is cached and all 53 layers fit on Arc at 32k.
   The tool check passed. Code requests ran at 4.76–6.37 tokens/s.
   Keep Qwen4 as the speed baseline. Give the 1.88 GB DFlash-2
   drafter a separate guarded trial if there is enough memory.
   The base run already reached 21.62% full memory PSI.
3. **Test [Neutrino-2](README.md#december-25) for speed and memory headroom.**
   [Shader validation](README.md#05010520--neutrino-2-build-preparation) passed.
   Rugged built the [headless port](README.md#neutrino-2-headless-build)
   and passed [338 checks on Intel Arc](README.md#08160823--neutrino-2-on-intel-arc).
   The [packed model and draft head](README.md#0855--neutrino-2-inference-on-arc)
   fit on Arc with 64k allocated. The tool check and the 4–5k cache
   reuse checks passed. Repeat with more than 32k tokens of actual input.
   Record accepted tokens and actual drafting above 32k.
   Fermion's own [draft head](https://huggingface.co/FermionResearch/Neutrino-2-Draft) steps aside
   there. The port may behave differently.
4. **Try [Qwen4 REAP192 IQ3_XXS](README.md#smaller-qwen4-candidate)
   for RAM headroom.** On a good connection, fetch and verify only
   shard 1 (12.02 GB). Link the identical local shard 2 under the
   matching REAP192 filename. Repeat the [16k code test](README.md#03410402-pst--qwen4-startup-pressure-and-fresh-16k-code)
   with all layers on Arc, lazy CPU embeddings, Q4_0 KV, 139,264
   positions and drafting off. Keep the same startup cache advice
   and pressure limits. Check tool parsing, peak GPU memory, minimum
   available RAM and latency. If it frees useful memory, repeat the
   fresh 128k and cached requests and test MTP separately. Check for
   published coding evidence before recommending a switch.
5. Compare fresh code prompts at 65,536 and up to 114,688 input tokens
   including template overhead. Neutrino's 131,072 total leaves 16,384
   for generation at the latter depth. Measure cached +128 and +512
   turns, time to first reasoning and visible tokens, prefill, sustained
   decode and memory pressure. Check actual token counts and truncation.
   Track the [Wyrm2 comparison](../../../wyrm2/TODO.md#how-does-neutrino-2-compare-to-qwen4-on-one-rtx-5090)
   separately.

After the finalists, check both new selectors through the installed
router on AC and repeat short b13676 requests across all ten presets. Continue
Flint from the 82,820-token slot and MiniCPM5 from 122,978 cached tokens
if needed. Defer MiMo given its 4k latency and published results.
Keep local agent trials closed.

## What to optimize

Choose a model that can make a correct change, handle tools and continue
the task after a large amount of history. Give priority to coding ability,
usable context and sustained generation speed. Use [published evaluations](README.md#2046--published-coding-evidence)
with matched benchmark versions and harnesses to compare coding ability.
Use this laptop to measure inference. Keep a faster option and a stronger option if they serve
different needs. Power consumption is secondary.

| Measure        | Working target                                            | How to check                                                                                                                  |
| -------------- | --------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| Coding         | Correct files and behavior across turns                   | Compare published results within each harness. Flag reasoning modes, quant differences and missing evidence.                  |
| Usable history | At least 64k, preferably 128k or more                     | Subtract OpenCode's effective compaction reserve. Check actual processed tokens, truncation, recall and a follow-up at depth. |
| Decode         | At least 15 tokens/s sustained                            | Record server decode rate by occupied context depth, including cached requests.                                               |
| Response       | Fresh 4k under 20 s, small cached follow-up under 5 s     | Report load separately. Time to first reasoning token, visible text or tool call can differ.                                  |
| Agent          | No compaction on a short task and no unbounded retry loop | Review completed integration checks only. Local examples carry no weight in model rankings.                                   |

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

| Original window | Work                                               | Progress at 22:50 PST                                                                                                                                                             |
| --------------- | -------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Hours 0–1       | Baseline, isolation, verifier and pinned downloads | Done. The installed model passed the frozen task and a failing control established that the verifier detects an unchanged starter.                                                |
| Hours 1–3       | Compare runtimes with identical Qwen3.5 9B weights | Initial comparison done. Vulkan b13676 leads at the large allocation. Source build and router passed. #27582 merged. 9B history reuse verified through the router. #27600 merged. |
| Hours 3–5       | Screen coding models                               | Compare matched external coding evaluations. Flint reaches 29.5 tok/s with all experts on Arc. Measure depth before recommending it. Qwen4 download paused.                       |
| Hours 5–8       | Tune finalists                                     | MiniCPM5 #27609 merged and weights cached. Measured 122,883 input tokens. Resident experts and no draft lead.                                                                     |
| Hours 8–11      | Qualify long history and actual OpenCode behavior  | OpenCode checks closed. Continue direct server measurements at depth. Separate configured and occupied context.                                                                   |
| Hours 11–12     | Repeat finalists and prepare the recommendation    | Pending. Repeat important pairs in reverse order, include a sustained performance hold, check desktop impact and validate the selected configuration.                             |

## Model coverage

Use the [pinned candidate table and published results](README.md#1710-onward--model-selection)
to distinguish original checkpoints from their local quantizations. The
first wave should answer a different question with each model.

- **Installed Qwen3.5 9B Q4_K_M** is the reference for runtime comparisons
  and a usable fallback. Verified that a template change fixes live
  resume without breaking tool parsing.
- **Qwen3 4B Instruct 2507** tests the fastest installed option at 96k.
  Keep as a speed control. Two observed false completion reports
  are integration incidents. Stop work on per-model instructions.
- **Ornith 1.5 9B Q4_K_M** has similar memory costs and mixed
  evidence across thinking modes. Keep the existing depth results.
- **MiniCPM5 15B-A2.5B Q4_K_M** is the smaller sparse candidate. Check
  its tool format, long-context cost and resident vs streamed experts.
- **Flint 1.1 UD-IQ3_XXS** has strong published coding results at
  higher precision. Resident decode was over twice as fast as with a
  5 GiB expert cache at short depth. Check reasoning replay and memory
  headroom at the larger context.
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
fixture requests to isolate formatting changes. Change one variable at a time in
the final comparisons. Label exploratory combinations.

| Axis                   | Covered                                                                                                                                                                                                                                                 | Remaining decision                                                                                                                                                                                                                                                                                                                               |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Engine and device      | Installed and upstream Vulkan, SYCL FP16, OpenVINO GPU, CPU on four P-cores and all eight cores                                                                                                                                                         | [Source build](https://github.com/agentydragon/ducktape/pull/27582) passed. Verify the matched 16k result. Revisit SYCL if short allocation speed survives at useful context. Defer the NPU given the [Lunar Lake limitation](https://github.com/ggml-org/llama.cpp/blob/b13676/docs/backend/OPENVINO.md) and low priority of battery operation. |
| Workload               | Load time, 512, 4k and 16k inputs, small and large tool results, cached follow-ups targeting 128, 512 and 2,048 new tokens                                                                                                                              | Measured MiniCPM5 through 120k with cached extensions. Prefer direct timing at depth for the large sparse candidates.                                                                                                                                                                                                                            |
| Weights and KV         | 4-bit dense weights. F16, Q8_0, Q8_0 K with Q4_0 V, and Q4_0 KV at short depth                                                                                                                                                                          | Close local quality comparisons. MiniCPM5 Q8_0 KV has no clear speed advantage. Consider Q5_K_M or IQ4 against a finalist's smaller quant. Include model, recurrent state, checkpoints and compute buffers in sizing.                                                                                                                            |
| Batching and attention | Equal batch and microbatch 256, 512, 1024. Flash attention on, installed 4B control off                                                                                                                                                                 | Batch 2048 with microbatch 256 and 512 measured. Keep 512/512 for MiniCPM5. Only compare flash attention off on supported types.                                                                                                                                                                                                                 |
| CPU and cache          | Automatic scheduling, explicit thread counts, one combined polling, checkpoint and RAM-cache trial                                                                                                                                                      | Isolate any useful settings. Measure prefix retention after tool output, a new user request, restart and a model switch.                                                                                                                                                                                                                         |
| Sparse inference       | Confirmed MiniCPM5 direct I/O under a 6 GiB limit with the upstream [expert cache](https://github.com/ggml-org/llama.cpp/blob/b13676/docs/moe-cache.md) and checked the [Basalt reference](../../../wyrm2/runs/2026_12_15_basalt_long_agents/README.md) | Resident MiniCPM5 leads the 3 GiB direct cache. Mapped reads stopped on pressure. Check CPU or hybrid placement. Distinguish cold startup, prefill and steady decode. Check server placement, cache hits, actual physical reads, memory pressure and throughput.                                                                                 |
| Speculation            | Low n-gram acceptance on synthetic text                                                                                                                                                                                                                 | [DSpark and n-gram comparisons](README.md#2150-onward--minicpm5-speculative-decoding) complete. Keep speculation off for MiniCPM5.                                                                                                                                                                                                               |
| Reasoning and sampling | Disabled and bounded reasoning, recorded reasoning replay                                                                                                                                                                                               | Record the mode used for published scores. Measure token costs with direct requests. No more local coding trials.                                                                                                                                                                                                                                |

## OpenCode and coding checks

Closed at 20:46. The [existing evaluation infrastructure](../../../tools/eval/README.md)
and isolated fixtures covered two-turn file edits, CLI behavior, JavaScript
execution, direct tools, request limits, resume and tool-output size.
The billing retry was cancelled after six requests. Keep the failure
examples and observed costs in the log. Do not infer success rates from
individual attempts. No further agent runs, prompt changes or client
tuning are planned. Preserve the existing model selector for rollback.

## Controls and handoff

Match power source and profile within comparisons. Sample actual profile, power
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
