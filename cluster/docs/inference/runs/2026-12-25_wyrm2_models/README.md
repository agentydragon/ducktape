# Wyrm2 model trials, 2026-12-25

**Staging.** Qwen4 is serving. The four-hour outage budget starts when the
production deployment scales down. All times are UTC.

## Decision

Which models work well as coding agents with data that stays on this machine? Keep a separate choice for harder tasks even if it is slower.
Compare stock and abliterated weights separately. Any permanent change to
serving goes in a separate PR.

## Run plan

- Prepare pinned weights, runtimes, synthetic tasks and an independent
  restore timer. Record the current deployment and measure Qwen4 NVFP4.
- Hour 1. Try Muse Glimmer 1.5 on one and two cards, Neutrino-2 and
  its parent Inkling 2 Mini. Distinguish parallel requests from single-stream speed.
- Hour 2. Try Mistral 5 Nano on one card with host memory and on two
  cards with peer and tensor modes. Include the abliterated pack.
- Hour 3. Try Mistral 5 Flash 422B with partial expert offload.
  Check feasibility of DeepSeek V4.1 Flash 1214 against storage and RAM.
- Hour 4. Repeat promising configurations. Start restoring production
  by 3h30 and verify Flux, deployment readiness and a LiteLLM tool turn.

Use [Meta's comparison](https://huggingface.co/meta-models/Muse-Glimmer-1.5-30B),
[Mistral's Nano comparison](https://huggingface.co/mistralai/NemoChonk-Nano-95B-A7B-Preview)
and [Flash comparison](https://huggingface.co/mistralai/NemoChonk-Flash-422B-A24B-Preview)
for general capability. On Terminal-Bench 4.1 these report Qwen4 21.2,
Muse 34.9, Nano 32.8, Flash 44.4 and DeepSeek 1214 53.0. These are reference
model results. The local quants and tool parsers may behave differently.

Limit local work to short checks that answer deployment questions. Can the
actual server read synthetic files through tools, make a verified Python
edit, and analyze local records? How much memory, latency and prefix reuse
do we see here, especially without GPU peer reads? Do concurrent requests
finish cleanly? Skip expensive benchmark suites. No private inputs.

## Progress

- 11:28–11:34. Created the isolated worktree, recorded the production
  settings and started downloads on HDD. Verified the Neutrino weights
  and Basalt release hashes. Built the candidate server and checked its CLI.
  Qwen4 is still online.

## Preflight

- Wyrm2 has two 32 GiB RTX 5090s. CUDA peer reads are unavailable.
- 94 GiB host RAM, about 43 GiB available with the production pod running.
  The model SSD has 72 GiB free. Scratch has 759 GiB free on HDD.
- Production runs Basalt 0.8.0 with Qwen4 NVFP4 across both cards, four
  slots and a 1,048,576-token context. The candidate engine is 0.11.0.
