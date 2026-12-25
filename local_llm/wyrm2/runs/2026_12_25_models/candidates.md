# What else fits Wyrm2?

December 25 follow-up to the [serving measurements](README.md). This is
a shortlist for private coding agents on two 32 GiB 5090s. We checked
recent publisher uploads, trending text models, release notes, /r/LocalLLM
and /r/LocalLLaMA. Numbers on this page come from other people unless
linked to the local run. Keep speed comparisons within one test setup.

## Local results and candidates

- **Qwen4 with different placement.** [One-card reports](https://www.reddit.com/r/LocalLLM/comments/1yo0uf0/basalt_vs_llamacpp_on_an_rtx_5090_qwen435ba3b/)
  motivate testing one worker per GPU. The deployment splits the layers and
  uses MTP. A worker can instead use DFlash 2 on one card. Two workers can
  schedule independently, but duplicate the weights and need stable routing
  by conversation. The 16.2 GiB host expert copy plus 10.7 GiB n-gram table
  per process already exceeds 52 GiB for two independent servers.
  [Basalt's built-in pool](https://github.com/jesdga95/basalt/blob/v0.11.0/serve/server.py#L164-L188)
  passes a common [RAM table identifier](https://github.com/jesdga95/basalt/blob/v0.11.0/src/core/ram_table.cpp)
  to the two engines. See the [placement comparison](README.md#qwen-placement-and-turnover)
  for performance with four long histories and the [routing tests](README.md#qwen-session-ids-and-drafters)
  for the effect of stable session IDs.
- **NVIDIA Nemotron Labs Cascade 3** is the new general coding candidate.
  [NVIDIA](https://huggingface.co/nvidia/Nemotron-Labs-Cascade-3-30B-A3B)
  reports 55.6 on NL2Repo vs Qwen4's 51.7, but trails on DeepSWE v1.1
  (55.4 vs 61.8) and Terminal-Bench 4.1 (18.5 vs 21.2). Its config allows
  1M. We tested [GGUF](https://huggingface.co/bartowski/Nemotron-Labs-Cascade-3-30B-A3B-GGUF)
  on [llama.cpp b13710](https://github.com/ggml-org/llama.cpp/releases/tag/b13710).
  [The 34.5K read passed](README.md#nemotron-labs-cascade-3-on-llamacpp).
  At 121K the 1,024-token output budget ran out before a visible answer.
  The [experimental Basalt build](https://huggingface.co/ojas-consulting/Nemotron-Labs-Cascade-3-30B-A3B-NVFP4-Basalt)
  needs a fork and reports repeated tool calls.
- **[Abliterated Qwen4](https://huggingface.co/Shockem/Qwen4-35B-A3B-Abliterated-NVFP4-Basalt)**
  uses a 32 GiB pack with IQ4_NL n-grams and both drafters. It [passed tools and a 986K read](README.md#smaller-abliterated-option)
  and saves 23 GiB over abliterated Nano. The two loads used different
  storage, so a switch time comparison needs another test. The
  publisher's ablation settings and a tool smoke test alone cannot
  establish coding quality. Also consider
  [abliterated Muse](https://huggingface.co/pfrdn/Muse-Glimmer-1.5-30B-NVFP4-Uncensored-Basalt)
  if the goal is a one-card option.
- **[Qwen4 Chiseled](https://huggingface.co/WarCollarIndustries/Qwen4-35B-A3B-Chiseled)**
  is another ablated variant. Its authors report 28.6% fewer generated
  tokens at high effort across 822 questions with five seeds. The coding
  subset was HumanEval. They also report 0 flagged refusals on 650 benign
  prompts, with 25 outputs hitting the token limit. These are results for
  a different checkpoint from Shockem. The published NVFP4 release would
  need a conversion or another server for this comparison. No Basalt pack
  surfaced in the search.

## Evidence for the daily models

- [Meta](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B) and
  [Mistral](https://huggingface.co/mistralai/NemoChonk-Nano-95B-A7B-Preview)
  both report higher Terminal-Bench 4.1 results than Qwen4.
  A [community workspace test with a revised grader](https://www.reddit.com/r/LocalLLM/comments/1yszfn9/giant_local_llm_shootout_v2_now_with_100_more/)
  puts Nano and Muse close. A [separate coding comparison](https://www.reddit.com/r/LocalLLM/comments/1ysbsp8/mistral_5_nano_vs_qwen4_35b_vs_muse_glimmer_15_vs/)
  keeps Qwen3.8 Flash-Next competitive. Different harnesses, small task sets
  and near-ceiling scores make a universal ranking hard to defend. Wyrm2
  [already ran Flash-Next](https://github.com/agentydragon/ducktape/blob/b3c1b9057bf5605d4d0b389d1e88c457217c195c/cluster/docs/inference/runs/2026-12-04_tabby_318/README.md) on TabbyAPI.
- [Hugging Face's Qwen4 adapter](https://huggingface.co/blog/qwen4-harness-adapters)
  saved tokens and tool turns inside Pi. That is worth revisiting for a
  matching harness. Its results do not establish savings inside Agentplane.
- [Cohere North Mini Code](https://huggingface.co/CohereLabs/North-Mini-Code-1.0)
  is a 30B coding model with 256K context. The new
  [DSpark release](https://huggingface.co/CohereLabs/North-Mini-Code-1.0-dspark)
  is a drafter for the FP8 model. Its vLLM instructions make this a reasonable
  secondary runtime experiment. No directly comparable 1M result.

## Runtime and version changes

- [Basalt 0.11.0](https://github.com/jesdga95/basalt/releases/tag/v0.11.0)
  remains the latest tagged build at the check. [Peer placement issue 4540](https://github.com/jesdga95/basalt/issues/4540)
  covers a different machine and a different failure mode from our split
  test. [The scheduler](https://github.com/jesdga95/basalt/blob/v0.11.0/docs/architecture/continuous.md)
  can admit prefill alongside decoding. Starting a cold prompt first and
  requesting warm histories later can still leave them queued.
- [Fermion 0.3.35](https://pypi.org/project/fermion-research/0.3.35/)
  appeared after we tested 0.3.34. Compared both CPython 3.12 Linux wheels.
  The new Python admission check credits up to 2 GB of host experts below
  20 GB free VRAM. It also adds a repeated-output recovery path. The
  admission change does not apply on our empty 5090s. Native libraries
  changed too, so the earlier latency numbers apply only to 0.3.34.
- [ExLlamaV3 1.7.6](https://github.com/turboderp-org/exllamav3/releases/tag/v1.7.6)
  fixed Muse DFlash2 and added tensor parallelism for Inkling 2.
  [Seppia 0.8.5](https://github.com/sfumato-ai/seppia/releases/tag/v0.8.5)
  adds host-streamed sparse KV. Its [earlier 50-session report](https://github.com/sfumato-ai/seppia/issues/187)
  used disk and a 96 GiB host budget. Fifty stored histories do not tell
  us the throughput of fifty simultaneous decodes.
- [SGLang 1.0.1](https://github.com/sgl-project/sglang/releases/tag/v1.0.1)
  added Qwen4 speculation options. An [RTX 5090 recipe test](https://github.com/sgl-project/sglang/issues/56209)
  on a development branch averaged 330 tok/s on coding prompts with
  DFlash2. [vLLM 0.36.0](https://github.com/vllm-project/vllm/releases/tag/v0.36.0)
  adds Qwen4Exp NVFP4 KV kernels for this GPU generation. Evaluate these
  if cold-prefill scheduling is still a problem after tuning Basalt.
- [NInfer's single-card profile](https://github.com/Neroued/ninfer/blob/master/docs/performance/qwen4-35b-a3b.md)
  shows 7.48 s to first token at 260K. [Ignis](https://github.com/gpillon/ignis/issues/796)
  targets 1M on a 5090 with its own format. Both need matched multi-session
  tests before displacing the existing pack.
  [Tencent DSpine2](https://huggingface.co/tencent/Qwen4-35B-A3B-DSpine2-b8)
  averaged 4.02 tokens per verification step vs 2.50 for MTP through 128K.
  A verification step can cost more, and the current Basalt pack supports
  MTP and DFlash2.

## Poor fits for the current storage budget

[INTELLECT-4](https://huggingface.co/PrimeIntellect/INTELLECT-4) is 284B.
Even four bits per parameter costs about 132 GiB before scales and caches.
[Hydra 1 Flash](https://huggingface.co/perplexity-ai/hydra-1-flash),
[GLM 5.4](https://huggingface.co/zai-org/GLM-5.4),
[ERNIE 5.5 Flash](https://huggingface.co/baidu/ERNIE-5.5-Flash-Preview)
and [Ling 3.3 Flash](https://huggingface.co/inclusionAI/Ling-3.3-flash)
also exceed the practical fully resident budget at four bits. Even
[Tencent's published Hy4.1 Flash INT4](https://huggingface.co/tencent/Hy4.1-flash-INT4/tree/main)
totals about 201 GiB. Streaming from disk is possible in principle. First
measure the cost of fetching the existing 55 GiB Nano pack before budgeting
for a much larger one.
