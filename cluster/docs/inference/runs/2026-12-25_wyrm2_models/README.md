# Wyrm2 model trials, 2026-12-25

**Staging.** Qwen4 is serving. The four-hour outage budget starts when the
production deployment scales down. All times are UTC.

## Decision

Which model finishes the most useful tasks on two RTX 5090s without human
intervention? Keep a separate choice for harder tasks even if it is slower.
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

Score coding, reverse engineering, CAD geometry, reasoning and multi-turn
tools. Record truncation and repetition. Measure long-context retrieval,
prefix reuse, latency, throughput, memory, power and successful tasks per
hour. Keep failed attempts in the record and distinguish probes from full
benchmarks.

## Preflight

- Wyrm2 has two 32 GiB RTX 5090s. CUDA peer reads are unavailable.
- 94 GiB host RAM, about 43 GiB available with the production pod running.
  The model SSD has 72 GiB free. Scratch has 759 GiB free on HDD.
- Production runs Basalt 0.8.0 with Qwen4 NVFP4 across both cards, four
  slots and a 1,048,576-token context. The candidate engine is 0.11.0.
