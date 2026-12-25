# Inference backends

## Goal

Two RTX 5090s on `wyrm2`. The point of this directory is to figure out
**how to make them do useful work for me** — and to keep doing so as
models, configs, and tasks evolve. Three things to decide:

1. **Which models** — quality on jobs that matter (AI-powered coding;
   reverse engineering, see <../../../devinfra/skills/reverse_engineer/>; FreeCAD,
   see <../../../skills/freecad/>; reasoning tasks generally).
2. **Which inference config** — backend (Ollama, vLLM, …), quant,
   parallelism, context — for speed and usability.
3. **Which jobs / proxies** — usually off-the-shelf Inspect AI tasks
   (AIME, HumanEval+, GPQA, …) since most things we care about have a
   close-enough proxy already implemented. Custom tasks are a separate
   track when no off-the-shelf eval matches.

Each eval gives us two signals at once: how good a model is at a task,
and how the inference config holds up under it.

## Hub layout

Docs hub for LLM inference on the cluster. Notes that should outlive any
one deployment go here; reusable service scripts live with the workload
(`cluster/cdk8s/inference/`, `x/local_llm/`), shared experiment tools under
`runs/`, and run-specific evidence with its dated record.

## What's here

- <PLAN.md> — active program for mapping agent-capable models across context,
  quality, latency, conventional GPU serving, and exotic RAM/SSD/CPU-offload
  runtimes on `wyrm2`. Owns the measurement plan and the experiment order.
- <results.md> — hand-maintained comparison table of current configurations,
  with source/trust marks on every number.
- <rugged_local_llm.md> — what runs offline on `rugged` (Ollama Vulkan, LiteRT-LM,
  NPU status), how to run it, and OpenCode tool-calling results with Gemma 4 E2B.
  Also: <runs/2026-10-13_rugged_model_speed/README.md> (model speed/memory) and
  <rugged_npu_driver.md> (NPU driver research).
- <backend_comparison.md> — feature/format/API matrix across llama.cpp, Ollama,
  vLLM, SGLang, TensorRT-LLM, and the rest. Records the earlier Ollama baseline
  and the proposed vLLM migration.
- <vllm_history.md> — distilled lessons from the prior wyrm2-host vLLM work
  (Qwen3-Coder OOM saga, AWQ + FP8 KV cache + `--max-num-seqs 32` fix). Read
  before re-attempting vLLM in cluster.
- <benchmarks.md> — legacy configuration and measurement register plus runner
  notes. Historical evidence, frozen; current numbers live in <results.md>.
- <runs/2026-07-14_glm52_colibri/README.md> — reproducible wyrm2 host run of
  GLM-5.2 through Colibri's disk-streamed MoE runtime, including the pinned
  flake, checkpoint gate, run scripts, measurements, and experiment verdict.
- <ktransformers_dsv4_notes.md> — KTransformers + DeepSeek-V4-Flash findings. Not run
  on `wyrm2`: memory-gated (needs ≥192–256 GB RAM, the workload that justifies a RAM
  upgrade).
- <qwen3_coder_vram_analysis.md> — full VRAM math, debug logs, profiler
  output. Source data for `vllm_history.md`.
- <vllm_container_plan.md> — unimplemented Home Manager systemd-user service
  proposal. The recorded vLLM runs use Kubernetes or the host launcher instead.
- <kv_cache_quantization.md> — KV cache dtype research (FP16 vs FP8 vs Q8).
- <model_download_history.md> — model search log and download status.
- <reasoning_vs_agentic_coding.md> — model selection research for the
  reasoning vs coding-agent tradeoff.
- <TODO.md> — prioritized next-steps list, ranked by information gain
  toward the goal above.

## Current state

[Basalt](../../cdk8s/inference/README.md#basalt) offers the same three models in
Agentplane staging and OpenCode. New Haku threads use Muse at high effort.
For large cold prompts, try Mistral 5 Nano or abliterated Qwen4.
See [Agentplane's picker and budgets](../../cdk8s/agentplane/wyrm2.md).

The [December 25 Wyrm2 measurements](runs/2026-12-25_wyrm2_models/README.md)
cover tool round trips, decode speed, retrieval and GPU residency. On two 5090s,
both [stock](runs/2026-12-25_wyrm2_models/README.md#qwen-placement-and-turnover)
and [abliterated Qwen4](runs/2026-12-25_wyrm2_models/round4/README.md#four-million-token-histories-on-abliterated-qwen4)
sustained four cached million-token histories with a 20/20 layer split.
Replacing one history can force another to reload. See the [updated model
and runtime survey](runs/2026-12-25_wyrm2_models/round4/survey.md),
[time to first output after appending 2K–16K](runs/2026-12-25_wyrm2_models/round5/README.md)
and [published agent token counts](runs/2026-12-25_wyrm2_models/round5/survey.md).
The [earlier pool setup](runs/2026-12-15_basalt_pool/README.md) had higher burst
throughput but [lost throughput after long sessions](runs/2026-12-15_basalt_long_agents/README.md).
See the [engine comparison](runs/2026-12-15_qwen4_engines/README.md) for the QEngine streaming issue.

## Earlier Wyrm2 deployments

[Basalt replaced TabbyAPI on December 15](https://github.com/agentydragon/ducktape/pull/24954).
The [TabbyAPI fork](https://github.com/agentydragon/tabbyAPI/tree/tool-call-correctness-v4)
served Qwen3.8 Flash-Next and Qwen4 EXL3 with constrained tool calls and one generation slot.
The [old runbook](https://github.com/agentydragon/ducktape/blob/4bcbe62b182/cluster/cdk8s/ollama/README.md#tabbyapi-checkpoint-staging)
records the checkpoint revisions and storage paths. The 3.18 bpw pack moved to
`/mnt/tankshare/llm-models/qwen38-exl3-318`. Restage it on SSD before reuse.
The retained prefix cache contains prompt tokens.

- The [December sampling replay](runs/2026-12-14_qwen_sampling/README.md)
  checks Flash-Next sampling on three Agentplane failures and covers
  Qwen4 million-token retrieval, a [43-draw replay on the deployed
  checkpoint](runs/2026-12-14_qwen_sampling/README.md#live-qwen4-exl3-replay)
  and a two-turn LiteLLM tool check.
- The [December decode comparison](runs/2026-12-04_tabby_318/README.md) measures
  2.68 and 3.18 bpw on matched requests through 261K input tokens.
- The [matched SSD run](runs/2026-11-18_dual_5090_exl3/README.md) compares
  IQ4_XS and EXL3, records the near-limit live 256K check, and describes
  the Agentplane staging tool and compaction probes.
- The [prefix-cache run](runs/2026-11-19_tabby_prefix_cache/README.md)
  measures reuse after GPU eviction, checkpoint switching, and pod replacement.
- The [November Ollama refresh](runs/2026-11-18_ollama_refresh/README.md) and
  [September SSD run](runs/2026-09-27_ollama_ssd/README.md) record the previous
  cluster baseline. The [September host run](runs/2026-09-24_qwen38_ssd/README.md)
  includes the earlier launch commands.

## Experiment records

Keep one dated `runs/<run-id>/` directory per experiment, with its exact launch configuration,
measurements, anomalies, and verdict. Pin the runtime commit or image digest and checkpoint revision.
Add a source-linked row to <results.md>; preserve accepted historical measurements. Use `local` for
measured results, `local~` for smoke probes, `ext` for comparable external evidence, and `ext?` when
precision, runtime, or task protocol differs. Avoid a new evaluation framework or generated report pipeline.

Use ad-hoc Kubernetes workloads (applied by hand, not Flux-managed) where the runtime fits that
environment; use host runs for experiments requiring direct storage/cache control. Promote only a
selected configuration to Flux and LiteLLM, then verify tool calls and a representative coding task
through the intended agent client.

## Tracking

Add new lessons here as we accumulate them. When investigating a specific
incident or migration, write a focused doc and link it from this README.

## Next work

The active program prioritizes coding capability, including GPU/RAM offload and
SSD-streamed models. Keep model-card quality separate from local quantized
agent results; E1–E5 are completed historical baselines. Record runs per
[Experiment records](#experiment-records). Persistent individual tasks remain in <TODO.md>.

## See also

- <../../cdk8s/inference/> — Basalt deployment and retained storage
- <../../../x/local_llm/> — wyrm2 host scripts (vLLM/Ollama/comfyui)
- <../gpu.md> — GPU/CDI runtime stack on wyrm2
