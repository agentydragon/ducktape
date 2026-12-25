# Inference TODO — prioritized by information gain

Each item is phrased as "what we'd learn." Higher items deliver more
signal toward the goal in <README.md#goal> per unit of effort. Re-rank
freely as we run things and learn what surprises us.

> **Note:** this is the older signal-ranked backlog. The initial E1–E5
> resident-runtime screen is complete. <PLAN.md> owns the current capability-first
> queue and September model refresh; this backlog does not set execution order.
> Keep measurements in <results.md> and source-linked run records.

## Wyrm2 serving follow-up

### Can clients get a useful response through LiteLLM?

TODO: Monitor end-to-end inference health on Wyrm2. Gatus checks LiteLLM
liveness and Basalt's model list, but neither check exercises generation.
Detect stalled or failing requests without evicting the resident model.
Account for intentional serving pauses. If a probe needs credentials,
grant access only to the route it checks.

### Can a returning Muse session avoid a cold read on the other GPU?

In the next approved Wyrm2 window, replay three overlapping synthetic
sessions with stable IDs and 60K–120K histories. Fill both slots on the
worker with the warm prefix, then resume that session while its peer has
room. Compare [Basalt's immediate spillover](https://github.com/jesdga95/basalt/blob/v0.11.0/serve/router.py#L763-L769)
with three slots per GPU. Also evaluate a bounded wait for the warm worker
(e.g. up to two seconds before spilling) if upstream adds it or in an
isolated scheduler experiment. Basalt 0.11.0 has no such setting.

Measure worker changes, cached tokens, p95 time to first output including
queueing, aggregate throughput and preemptions. Check VRAM headroom and
repeat with one 1M history per card plus short turns before raising the
limit. [The two-slot baseline](runs/2026-12-25_wyrm2_models/round4/README.md#two-1m-muse-histories-on-separate-workers)
shares each card's KV pool across its slots.

### Can Muse use both RTX 5090s to speed up a single agent?

In a future approved Wyrm2 window, compare vLLM tensor parallelism
(TP=2, if supported with DFlash2) with one vLLM replica per GPU.
Basalt's [22/30 layer split](runs/2026-12-25_wyrm2_models/round6/README.md)
used both cards but took twice as long as replicas to serve four cold
112K reads. Single-stream decode also fell from 317 to 234 tok/s.
Use the [single-worker measurements](runs/2026-12-25_wyrm2_models/round5/README.md#muse-on-one-5090)
and [paired Basalt workers](runs/2026-12-25_wyrm2_models/README.md#muse-with-one-worker-per-gpu)
as baselines. Optimize for the whole machine. An idle second GPU has no
value for this comparison.

Measure one agent's time to first token and decode speed separately from
aggregate throughput for two and four agents. Match prompts and effort.
Check that session affinity preserves cached prefixes through the router
on follow-up turns, including two independent 1M histories if they fit.
Record per-GPU headroom and peak host RAM.

### Does Qwen4 NVFP4 stay on track on the original Agentplane failure?

Replay [prefix B](runs/2026-12-14_qwen_sampling/README.md#live-qwen4-exl3-replay)
on Basalt with the same high effort, sampling settings, 1,536-token cap per
draw and two-minute budget. Keep tool calls inert and retain only aggregates.
Report drift among nonempty reasoning samples, empty samples, distinct draws
and finish reasons alongside the EXL3 baseline. This tests one failure case.

### Would more slots help independent agents while the desktop is busy?

The [slot comparison](runs/2026-12-15_basalt_slots/README.md) used unrelated
tasks only on 2×6. Repeat the same bursts on 2×4, 2×6 and 2×8 with distinct
prompt openings. Verify cached input counts and per-GPU placement. Compare
throughput, queueing and worst time to first token at equal concurrency.
Repeat with a controlled display workload on GPU 0 and record desktop frame
times, minimum free VRAM per card and peak host RAM.

### How does Neutrino-2 compare to Qwen4 on one RTX 5090?

Deferred. When a card is free on Wyrm2, try [Neutrino-2](https://huggingface.co/FermionResearch/Neutrino-2)
with Fermion's NVIDIA runtime in isolation. Compare a single stream with
[Qwen4 NVFP4 on Basalt](runs/2026-12-15_basalt_pool/README.md) at matched
history lengths. Check tool parsing, prefix reuse, time to first visible
output, prefill and decode rates, and peak VRAM.

Use `fermion-research` 0.3.25 or later for the [NVIDIA draft head](https://huggingface.co/FermionResearch/Neutrino-2-Draft).
Compare drafting on and off at 32k. Set `--ctx 131k` for the long run
and check when drafting stops. Reuse the [same two weight files](runs/2026-12-23_rugged_coding/README.md#december-25)
as the Rugged converter. Keep the two runtime results separate.

## P0 — high signal, low cost, hits the main use case

### 1. Less-saturated coding benchmark for the `gpt-oss:20b` baseline — _HumanEval done_

**Original HumanEval done:** see <runs/2026-04-29_humaneval_gpt20/README.md>.
pass@1 = 0.957 / 0.970 / 0.970 at low / medium / high. Saturation; no
discrimination across efforts. This was the original 164-task HumanEval, not
HumanEval+; the run record explicitly says EvalPlus's augmented tests were not used.

The fixed 20-task HumanEval+ cohort in
<runs/2026-10-13_rugged_coding/README.md> is a separate local comparison across
other model/runtime candidates. It is not a full HumanEval+ result for
`gpt-oss:20b` and does not measure the current Wyrm2 model/runtime.

**SWE-bench Verified N=100 (shuffled): paused, no headline yet** — see
<runs/2026-04-29_swebench_n100_shuffled_gpt20/README.md>. Two aborted
attempts; the `swe_bench_react` scaffold is the right shape, but Ollama
context-sizing (`num_ctx=262144` vs the model's 131072) still needs
fixing before a usable run. BigCodeBench / LiveCodeBench still untouched.

Pick one off-the-shelf coding eval that's already in Inspect AI; mirror
the AIME structure (sweep `reasoning_effort` ∈ {low, medium, high}).

Candidates:

- **HumanEval+** — 164 problems, ~30 min, pass@1.
- **MBPP+** — 378 problems, ~1.5 h.
- **LiveCodeBench** — ~400 problems, contamination-resistant, ~3 h.
- **BigCodeBench** — 1 140 problems, broader stdlib coverage, ~6+ h.

Recommend HumanEval+ first (smallest, fastest, most directly comparable
to public leaderboards).

What this old follow-up could learn: whether a less-saturated benchmark changes
the `gpt-oss:20b` HumanEval result, and whether the AIME `reasoning_effort` pattern
appears on harder code tasks. The original “keep it as the default” framing is
superseded by the capability-first queue in <PLAN.md>; this is not a current-model
score or an execution priority.

### 2. AIME-2025 contamination test on `gpt-oss:20b`

Same script as <runs/2026-04-29_aime_gpt20_n30/>; swap the dataset arg.
~30 min if Inspect ships `aime2025`; otherwise small port.

What we'd learn:

- Is the inverted-U real, or partly memorization of 2024 problems? If
  2025 looks similar, the headline is robust. If 2025 drops sharply,
  the claim becomes "medium dominates _on memorized problems_."
- Calibration on how much we trust the N=30 finding when generalizing.

## P1 — cheapest follow-ons once P0 lands

### 3. Same coding eval on 1–2 alternative models

Once the coding eval from P0#1 is wired, the marginal cost of another
model is just `--model openai/<name>` and a wall-time wait.

Candidates:

- **Qwen3-Coder-30B-A3B** in some quant — needs loading; mind the VRAM
  math from <runs/2026-04-28_initial/README.md#followup-cpu-offload-confirmed-for-gpt-oss120b>.
- **DeepSeek-R1-Distill-Qwen-32B** — reasoning + coding mix.
- **Llama 3.3 70B Instruct** — if VRAM headroom allows.

What we'd learn: is `gpt-oss:20b` good enough, or is there a free
upgrade in the model zoo? Model-choice decision made with data instead
of vibes.

### 4. Format-compliance probe

Custom Inspect task: 50 trivial arithmetic problems with `ANSWER: N`
instruction, swept across efforts and 1–2 models. ~1 h to build, ~30
min to run.

What we'd learn:

- Is the format-violation pattern from the N=30 run (`\boxed{}` even
  when forbidden) gpt-oss-20b-specific or a class behavior?
- Does it correlate with effort, prompt template, or neither?

Mostly diagnostic — sharpens our trust in strict scores on other evals.

## P2 — structural / longer horizon

### 5. Model quality and workload benchmark matrix

The initial vLLM resident-runtime screen is complete. The remaining question is
which models and runtime configurations are good enough for the actual workloads,
not whether another vLLM proof of concept can start.

- Finish a coding benchmark beyond HumanEval, starting with HumanEval+ and then
  expanding to MBPP+, LiveCodeBench, or BigCodeBench as useful.
- Resume SWE-bench Verified after fixing the recorded context-size mismatch.
- Run the same task at matched settings on one or two alternative models.
- Record quality, latency/throughput, context, effort, runtime, and failure mode
  together in <results.md>.

What we'd learn: which model/runtime combination should be the default for
AI-powered coding, and which larger-model or runtime experiments are justified
by a measured quality improvement rather than capacity alone.

### 6. Quant variants

Only matters if a specific bottleneck points at quant. Examples:

- Q4 vs Q8 KV cache on `gpt-oss:20b` — effect on AIME quality at fixed
  decode rate.
- 70B model at AWQ vs FP8 (post-vLLM).

Lowest priority unless P0–P1 surface a quant-shaped question.

### 7. Live eval reporting / dashboard

When watching a long Inspect run today we relied on `--display plain`
(now wired into the run scripts) plus poking `docker ps` and Ollama
logs. That works but is rudimentary. Inspect AI ships some better
options worth evaluating when we want them:

- `inspect view start --log-dir <dir>` — local web UI, ships with
  the `inspect_ai` Python package. Reads the same `.eval` zip logs,
  auto-refreshes as new evals run (per upstream docs). Best for
  browsing across multiple completed runs (HumanEval / AIME /
  SWE-bench at once). Could be a one-liner `nix run` / shell helper
  in the inference docs hub.
- `log_realtime: true` (already on by default) writes per-sample
  data to the `.eval` zip incrementally; in our N=100 run the
  central directory wasn't finalized mid-run, so the viewer would
  only see headers — but per upstream docs the viewer auto-refreshes
  as evals run, so that may have been a false alarm. Worth re-verifying
  against a finished run by pointing the viewer at `runs/*/eval_logs/`.
- `inspect_ai.hooks` event API — programmatic subscriber to Score /
  Sample events. Could push to Prometheus, JSONL sidecar, log
  aggregator. Custom code, but cheap.

Everything is open-source and self-hosted; there's no separate AISI
cloud service to evaluate.

Triggers for picking this up: (a) we run more multi-hour evals where
mid-run visibility matters; (b) we want a single dashboard across all
runs in `runs/*/eval_logs/`; (c) live-reporting becomes a blocker for
some operational workflow.

## Out of scope here

- **AIME on `gpt-oss:120b` via Ollama** — at 1.5 tok/s it would take
  ~30 h by the old estimate. A later vLLM CPU-offload run is recorded at
  <runs/2026-07-17_e7_gptoss120b/README.md>, but it did not run AIME. No
  120B AIME result is recorded; revisit this only if the active <PLAN.md>
  makes it useful.
- **Re-run gemma4 on AIME** — Ollama's gemma streaming is finicky (see
  <runs/2026-04-28_gemma_followup/>); not worth the yak-shave.
- **Custom RE / FreeCAD evals as a primary path** — those are a
  separate workstream tracked under
  <../../../devinfra/skills/reverse_engineer/evals/> and the freecad skill
  eval dir. Off-the-shelf proxies first; custom tasks are an orthogonal
  scaffolding investment.

## How to claim an item

Record the run per [Experiment records](README.md#experiment-records); add its
<results.md> row there, not to <benchmarks.md>. Link the run here when the item
is complete.
