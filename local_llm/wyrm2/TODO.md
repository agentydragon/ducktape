# Wyrm2 follow-ups

## Can clients get a useful response through LiteLLM?

TODO: Monitor end-to-end inference health on Wyrm2. Gatus checks LiteLLM
liveness and Basalt's model list, but neither check exercises generation.
Detect stalled or failing requests without evicting the resident model.
Account for intentional serving pauses. If a probe needs credentials,
grant access only to the route it checks.

## Can a returning Muse session avoid a cold read on the other GPU?

Session affinity already keeps a returning session on its warm worker while
that worker has a free slot ([live Agentplane Sessions](runs/2026_12_25_models/README.md#live-agentplane-sessions-on-muse)).
This question covers a full warm worker. In the next approved Wyrm2 window, replay three overlapping synthetic
sessions with stable IDs and 60K–120K histories. Fill both slots on the
worker with the warm prefix, then resume that session while its peer has
room. Compare [Basalt's immediate spillover](https://github.com/jesdga95/basalt/blob/v0.11.0/serve/router.py#L763-L769)
with three slots per GPU. Also evaluate a bounded wait for the warm worker
(e.g. up to two seconds before spilling) if upstream adds it or in an
isolated scheduler experiment. Basalt 0.11.0 has no such setting.

Measure worker changes, cached tokens, p95 time to first output including
queueing, aggregate throughput and preemptions. Check VRAM headroom and
repeat with one 1M history per card plus short turns before raising the
limit. [The two-slot baseline](runs/2026_12_25_models/round4/README.md#two-1m-muse-histories-on-separate-workers)
shares each card's KV pool across its slots.

## Can Muse use both RTX 5090s to speed up a single agent?

In a future approved Wyrm2 window, compare vLLM tensor parallelism
(TP=2, if supported with DFlash2) with one vLLM replica per GPU.
Basalt's [22/30 layer split](runs/2026_12_25_models/round6/README.md)
used both cards but took twice as long as replicas to serve four cold
112K reads. Single-stream decode also fell from 317 to 234 tok/s.
Use the [single-worker measurements](runs/2026_12_25_models/round5/README.md#muse-on-one-5090)
and [paired Basalt workers](runs/2026_12_25_models/README.md#muse-with-one-worker-per-gpu)
as baselines. Optimize for the whole machine. An idle second GPU has no
value for this comparison.

Measure one agent's time to first token and decode speed separately from
aggregate throughput for two and four agents. Match prompts and effort.
Live follow-ups up to 127K tokens kept their cached prefixes through the
router; check that two independent 1M histories do too, if they fit.
Record per-GPU headroom and peak host RAM.

## Does Qwen4 NVFP4 stay on track on the original Agentplane failure?

Replay [prefix B](runs/2026_12_14_qwen_sampling/README.md#live-qwen4-exl3-replay)
on Basalt with the same high effort, sampling settings, 1,536-token cap per
draw and two-minute budget. Keep tool calls inert and retain only aggregates.
Report drift among nonempty reasoning samples, empty samples, distinct draws
and finish reasons alongside the EXL3 baseline. This tests one failure case.

## Would more slots help independent agents while the desktop is busy?

The [slot comparison](runs/2026_12_15_basalt_slots/README.md) used unrelated
tasks only on 2×6. Repeat the same bursts on 2×4, 2×6 and 2×8 with distinct
prompt openings. Verify cached input counts and per-GPU placement. Compare
throughput, queueing and worst time to first token at equal concurrency.
Repeat with a controlled display workload on GPU 0 and record desktop frame
times, minimum free VRAM per card and peak host RAM.

## How does Neutrino-2 compare to Qwen4 on one RTX 5090?

Deferred. When a card is free on Wyrm2, try [Neutrino-2](https://huggingface.co/FermionResearch/Neutrino-2)
with Fermion's NVIDIA runtime in isolation. Compare a single stream with
[Qwen4 NVFP4 on Basalt](runs/2026_12_15_basalt_pool/README.md) at matched
history lengths. Check tool parsing, prefix reuse, time to first visible
output, prefill and decode rates, and peak VRAM.

Use `fermion-research` 0.3.25 or later for the [NVIDIA draft head](https://huggingface.co/FermionResearch/Neutrino-2-Draft).
Compare drafting on and off at 32k. Set `--ctx 131k` for the long run
and check when drafting stops. Reuse the [same two weight files](../rugged/runs/2026_12_23_coding/README.md#december-25)
as the Rugged converter. Keep the two runtime results separate.
