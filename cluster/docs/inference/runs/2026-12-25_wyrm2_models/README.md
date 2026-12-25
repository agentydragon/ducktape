# Wyrm2 model trials, 2026-12-25

**Staging.** Qwen4 is serving. The four-hour outage budget starts when the
production deployment scales down. All times are UTC.

## Decision

Which server configuration gives local agents the most usable context and best latency on Wyrm2? Keep a separate choice for harder tasks even if it is slower.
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

Limit local work to short checks that answer deployment questions. Can the server complete a tool turn and retrieve records from a long prompt? How much memory, latency and prefix reuse
do we see here, especially without GPU peer reads? Do concurrent requests
finish cleanly? Skip expensive benchmark suites. No private inputs.

## Progress

- 11:28–11:34. Created the isolated worktree, recorded the production
  settings and started downloads on HDD. Verified the Neutrino weights
  and Basalt release hashes. Built the candidate server and checked its CLI.
  Qwen4 is still online.

- 11:36. [Live Qwen4 baseline](qwen080/probes.jsonl). Single stream
  475.5 tok/s median (454.8–505.7), four concurrent requests 1,108.7 tok/s
  aggregate. Three labels retrieved at 123,301 tokens, 3.058 s to first
  delta. The follow-up reused 123,451 of 123,475 tokens and started in
  41 ms. Tool round trip passed directly and [through LiteLLM](qwen080/litellm.jsonl).

## Method

[probe.py](probe.py) sends synthetic streaming requests at high reasoning
effort and temperature 0.6. The coding prompt runs for 512 output tokens,
including thought. Its purpose is to measure throughput. The client never
executes model output. Decode is (output tokens − 1) over time after the
first text, reasoning or tool delta. Burst throughput includes startup of
all requests on an already loaded server. The retrieval check inserts three
labels at 5%, 50% and 95% and appends a question about the middle label.
Use actual reported prompt tokens, since the argument sets a word budget.
The only tool is a synthetic lookup with checked arguments and a fixed reply.

Run against an already loaded server with model alias `trial` on localhost port 18080.

    python3 probe.py --tools --speed 1 2 --read 32768
    python3 probe.py --trial 2 --speed 1 4 --read 131072
    python3 probe.py --trial 3 --speed 1

## Preflight

- Wyrm2 has two 32 GiB RTX 5090s. CUDA peer reads are unavailable.
- 94 GiB host RAM, about 43 GiB available with the production pod running.
  The model SSD has 72 GiB free. Scratch has 759 GiB free on HDD.
- Production runs Basalt 0.8.0 with Qwen4 NVFP4 across both cards, four
  slots and a 1,048,576-token context. The candidate engine is 0.11.0.
