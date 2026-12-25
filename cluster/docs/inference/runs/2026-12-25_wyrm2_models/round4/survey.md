# What changed since the first survey?

December 25, 2026. See the [first survey](../candidates.md) for earlier
models, including Neutrino and Cascade. I screened recent uploads and
trending text models, then checked configurations and individual artifacts.
The scores below are publisher results. Local checks are in the [run log](README.md).

## New runtime builds

- [ExLlamaV3 1.7.6](https://github.com/turboderp-org/exllamav3/releases/tag/v1.7.6)
  fixes DFlash2 for Muse. [TabbyAPI](https://github.com/theroyallab/tabbyAPI/commit/e3fead4f08b309e40693da7ecf071ce48c17bbd4)
  now pins that release. Try [Honkware's 4 bpw Muse](https://huggingface.co/Honkware/Muse-Glimmer-1.5-30B-exl3-4.0bpw/tree/b16d894e3cbed9ac42c3cda5e61c0b4ba2c17b7b)
  and [matching assistant](https://huggingface.co/Honkware/Muse-Glimmer-1.5-30B-assistant-exl3-4.0bpw/tree/4fc9b243ce0b940310e5cbdda5931aa63908d59c).
  This changes both the runtime and quantization. Basalt already ships
  a drafter in its Muse pack.
- [Fermion 0.3.36](https://pypi.org/project/fermion-research/0.3.36/#files)
  appeared at 15:46 UTC. Compared its CPython 3.12 x86-64 Linux wheel
  against 0.3.35. The changed files are Python and UI files. They include
  Apple queueing, cancellation and Windows page-file handling. No new
  Linux GPU split or remote KV path surfaced. The 0.3.35 native change
  remains unmeasured. A new two-GPU run would need to improve on
  [395–400 seconds](../README.md#neutrino-2) for one cold 1M history per
  card. Defer it while the daily routes have untested capacity.
- [Vok's Qwen4](https://huggingface.co/vok-sh/Qwen4-35B-A3B-Vok-NV4)
  advertises 64 slots on a 5090 with 8-bit KV. Its reported single-card
  needle check used 77,777 tokens. This does not establish 64 simultaneous
  long histories. Like [NInfer](../candidates.md#runtime-and-version-changes),
  this is most interesting if multiple short agents become the bottleneck.

## Bigger models and storage

Wyrm2 had 116 GiB free on the games SSD after moving the unused 3.18 bpw
pack. The Basalt pod has 52 GiB of host memory and shares one of the two
32 GiB boards with the desktop. A download fitting on SSD does not mean
the server can hold the live weights, scratch buffers and KV.

- [Mistral 5 Flash EXL3](https://huggingface.co/Mia-AiLab/NemoChonk-Flash-422B-A24B-Preview-EXL3-1.75bpw)
  takes 95.2 GiB before the optional 6.07 GiB drafter. The attractive
  single-Spark result assumes unified memory. I tried its
  [published config](https://huggingface.co/Mia-AiLab/NemoChonk-Flash-422B-A24B-Preview-EXL3-1.75bpw/blob/e9a3068882a512c9d595a1c2d8da082a2b7cd914/config.json)
  in the TabbyAPI image used for [Muse](README.md). ExLlamaV3 1.7.6 failed at
  [architecture selection](https://github.com/turboderp-org/exllamav3/blob/v1.7.6/exllamav3/model/config.py#L320)
  with `Unknown architecture MistralLarge5ForCausalLM`, before reading
  any shards. That rules out a drop-in trial with this server. The
  [CPU offload check](https://github.com/turboderp-org/exllamav3/blob/v1.7.6/exllamav3/modules/block_sparse_mlp_cpu.py#L484-L492)
  checks trellis bitrates, so selecting ten experts is insufficient
  evidence to exclude CPU offload. The [earlier Flash stack](../README.md#mistral-5-flash-422b)
  managed 19 tok/s and missed the tool call.
  [WarpGrid's smaller pack](https://huggingface.co/cglab-org/NemoChonk-Flash-422B-Warp-EXL3-1.99bpw)
  needs a runtime that understands variable expert widths. The
  [TensorFold pack](https://huggingface.co/jayleaton/NemoChonk-Flash-422B-A24B-EXL3-TensorFold)
  targets a single 96 GiB GPU. Neither published configuration matches
  our two 32 GiB cards.
- [MiniMax M2.7 REAP 139B](https://huggingface.co/dervig/m51Lab-MiniMax-M2.7-REAP-139B-A10B)
  is feasible on paper. The [IQ4_XS file](https://huggingface.co/mradermacher/m51Lab-MiniMax-M2.7-REAP-139B-A10B-i1-GGUF/tree/main)
  is 69.1 GiB. The pruning removed 40% of the experts. The card's JSON
  echo smoke is insufficient evidence that the pruned checkpoint retains
  the original's multi-step coding ability.
- [DeepSeek V4.1 Flash 1214 IQ1_M](https://huggingface.co/jesdga/DeepSeek-V4.1-Flash-1214-Basalt/tree/main)
  alone is 242.1 GiB. Moving a single idle pack to HDD did not create
  enough SSD space for this test.

## Other smaller models

- [Ornith 1.5 35B-A3B](https://huggingface.co/ornith-ai/Ornith-1.5-35B-A3B)
  reports 59.6 on SWE-bench Pro and 67.8 on Terminal-Bench 2.1 with
  Terminus-2. Its table compares Qwen3.6 and the previous Muse. Avoid
  ranking those scores against Terminal-Bench 4.1. The [community
  comparison](https://www.reddit.com/r/LocalLLM/comments/1yszfn9/giant_local_llm_shootout_v2_now_with_100_more/)
  includes the current three families and Ornith.
- [Loyal Puli 1.5](https://huggingface.co/LoyalAI/Loyal-Puli-1.5-30B)
  compresses Muse to 6.9 GB and supports 131K. Its publisher reports
  82.9 vs 93.9 on HumanEval+ and 66.3 vs 81.8 on τ³-bench for Puli vs
  Muse 1.5. The memory saving would matter on a smaller host. Wyrm2
  already runs the original on one card.
- [Dory 2.0 4B](https://huggingface.co/nvidia/NVIDIA-Nemotron-Labs-Dory2.0-4B-BF16)
  can change its loop count per request. Consider it for small jobs if
  compute per task becomes a goal. The published comparison varies the
  loop count and uses other small models.

## Added during the run

[ZeroHopsAI's v5 recipe](https://github.com/ZeroHopsAI/Muse-Glimmer-1.5-30B-NVFP4-RTX-5090/tree/45560e9badbd755e660d55f39b6a0b87ee5b4a4c)
reports 352.6 s for a cold 1,047,936-token Muse prompt on one RTX 5090.
That is worth measuring against our 666 s Basalt run despite different
prompts. The recipe applies local patches to a vLLM nightly, keeps sliding
attention in BF16, uses NVFP4 for global KV and enables a 15-token
DFlash2 drafter. [Upstream issue 75894](https://github.com/vllm-project/vllm/issues/75894)
reports a capacity problem with sliding-window eviction and DFlash2.
Keep the patched build distinct from an upstream release. Check the
same model and assistant revisions and require successful tools and
a cached follow-up alongside the prefill measurement.

For Qwen4 the [SGLang recipe](https://github.com/sgl-project/sglang/issues/56209)
measures one stream. For Wyrm2 the unresolved question is the cost of
a replacement among several long conversations. Test the current
Basalt split with fewer histories and with shorter prompts first.
