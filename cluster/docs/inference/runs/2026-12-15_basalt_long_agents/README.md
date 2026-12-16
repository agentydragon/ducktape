# Basalt under long-running parallel agents

2026-12-15, Wyrm2 (2× RTX 5090, 94 GiB RAM), Basalt v0.8.0 unless noted,
`Qwen4-35B-A3B-NVFP4.basalt`, `--max-context 1048576 --kv nvfp4 --answer-room 0`,
the production pod's 52 GiB memory limit. Harness: [`x/local_llm/agent_load`](../../../../../x/local_llm/agent_load/README.md).
Each `<label>/` holds `requests.csv`, `samples.csv` (5 s), `flags.txt`, server and engine logs and
cgroup `memory.events`.

## Why

On 2026-12-15 two agents in parallel, both near 1M tokens, slowed the Basalt pool to 13.7 tok/s.
The [earlier runs](../2026-12-15_basalt_peer/README.md) used short or single long prompts and never
ran two long conversations at once.

## Load

Two agents share a system prompt. Each sends turns of about 105K fresh tokens until about 900K,
then five small turns (`steady`). Then three short requests one at a time (`recover`) and eight at
once (`burst`). The four-agent runs stop at 450K each. Decode is wall-clock tok/s after the first
token, so a stall behind the other agent's prompt read counts.

## Results

Decode tok/s, median (range). "Reading" means the other agent was reading a prompt meanwhile.

| Run                                     | Layout                                                | Reading       | Other decoding | Steady | Recover | Burst | RAM peak | Min free VRAM 0/1 |
| --------------------------------------- | ----------------------------------------------------- | ------------- | -------------- | ------ | ------- | ----- | -------- | ----------------- |
| [`pool073`](pool073/)                   | pool, v0.7.3                                          | 230 (82–319)  | 146            | —      | **98**  | 503   | 35.5 GiB | 0.7 / 10.1 GiB    |
| [`pool080`](pool080/)                   | pool                                                  | 244 (77–394)  | 174            | —      | **139** | 518   | 24.8 GiB | 0.5 / 10.1 GiB    |
| [`peer4`](peer4/)                       | peer, GPU 0 main, DFlash 2                            | 117 (82–231)  | 347            | —      | 532     | 1,028 | 21.2 GiB | 0.6 / 13.8 GiB    |
| [`peer10`](peer10/)                     | peer, GPU 1 main, DFlash 2                            | 152 (95–206)  | 292            | 241    | 587     | 1,047 | 21.3 GiB | 12.5 / 0.6 GiB    |
| [`split4mtp`](split4mtp/)               | split, MTP                                            | 169 (102–275) | 456            | —      | 584     | 1,081 | 26.7 GiB | 7.3 / 5.5 GiB     |
| [`split4mtp_b`](split4mtp_b/)           | split, MTP (repeat)                                   | 178 (80–207)  | 339            | 303    | 561     | 1,096 | 26.8 GiB | 7.3 / 5.5 GiB     |
| [`split4mtp_direct`](split4mtp_direct/) | split, n-gram table on SSD                            | 164 (102–221) | 276            | 298    | 500     | 933   | 18.0 GiB | 7.3 / 5.5 GiB     |
| [`split4_ram_rb2`](split4_ram_rb2/)     | split, `--resident-budget-gib 2`                      | 178 (136–244) | 290            | 266    | 508     | 957   | 22.3 GiB | 7.3 / 5.4 GiB     |
| [`split4_lowram`](split4_lowram/)       | split, n-gram table on SSD, `--resident-budget-gib 2` | 200 (68–308)  | 464            | 386    | 522     | 964   | 13.5 GiB | 7.4 / 5.5 GiB     |
| [`split4_int8`](split4_int8/)           | split, `--kv int8`                                    | 196 (109–250) | 294            | 288    | 536     | 874   | 26.8 GiB | 3.8 / 0.9 GiB     |
| [`peer10_mxfp8`](peer10_mxfp8/)         | peer, GPU 1 main, MXFP8 pack                          | 35 (18–124)   | 216            | 212    | 398     | 509   | 41.0 GiB | 0.4 / 0.6 GiB     |

`pool073`, `pool080`, `peer4` and `split4mtp` ran before the harness had its steady phase.

Four agents to 450K each, split with MTP:

| Run                         | Slots | Reading      | Other decoding | Steady | Recover | Burst | Agent-phase output | RAM peak |
| --------------------------- | ----- | ------------ | -------------- | ------ | ------- | ----- | ------------------ | -------- |
| [`split4_4ag`](split4_4ag/) | 4     | 109 (45–335) | 329            | 302    | 545     | 1,152 | 470 tok/s          | 26.7 GiB |
| [`split8_4ag`](split8_4ag/) | 8     | 98 (61–367)  | 282            | 244    | 555     | 1,284 | 459 tok/s          | 27.5 GiB |

No run hit the memory limit (`memory.events` `oom 0`) or returned an error.

## Findings

**Pool does not recover.** Each pool engine holds the whole model and its own KV pool. With both
agents routed to GPU 0's engine (they share a prefix and send no session ID), its elastic KV took
expert slots. The adaptive tier swaps experts only between RAM and VRAM and refills from RAM; with
`--resident-budget-gib 2`, the evicted experts stayed on the CPU. In `pool073`, GPU 0's engine stayed at an 82%
VRAM hit rate after its cache regrew to 10,240 slots, and short requests decoded at 98–139 tok/s
against 500–600 for every other layout. GPU 1 sat idle with 10 GiB free. v0.8.0 is a little better
than v0.7.3 but has the same failure.

**Split keeps every expert in VRAM.** Layers 0–17 hold 4,608 expert slots on GPU 0 and layers 18–39
hold 5,632 on GPU 1, which is all 10,240. KV for two 894K conversations used 12.1 GiB, about 7 KiB
per token, and left 7.3/5.5 GiB free: room for another ~1.9M tokens. The cache never shrank, and
both cards compute every token. It refuses DFlash 2 and runs MTP.

**Peer also recovers**, but its main card ends at 0.6 GiB free,
which on GPU 0 leaves no room for the display. Split was faster with the other agent decoding
(339–456 vs 292–347) and in bursts (~1,090 vs ~1,040). Peer with DMTP needs a pack section the
published pack lacks.

**Reading dominates the slow numbers.** While one agent reads a 105K-token turn, the other decodes at
100–250 tok/s in every layout; Basalt reads long prompts beside decoding slots on the same GPUs.
Real agent turns add a few thousand tokens and read in well under a second.

**RAM buys about 10–15% speed.** The fastest split runs peaked at 26.8 GiB: the 10.7 GiB n-gram
table (`--ple-io ram`) plus a 7.1 GiB pinned expert copy. Moving the table to the SSD (`--ple-io direct`)
saved 8.8 GiB; `--resident-budget-gib 2` shrank the pinned copy to 2.6 GiB and saved 4.5 GiB. Each
alone and both together cost about the same: recover 500–522 vs 561–584, burst 933–964 vs ~1,090.
Both together peak at 13.5 GiB. Production uses the faster settings and leaves the lean pair as an
option.

**Eight slots don't help four agents.** Output over the agent phase was the same (470 vs 459 tok/s);
bursts of eight short requests rose 11% while per-stream decode fell 30%.

**int8 KV is not worth it here.** Basalt recommends it for quality (KLD 0.0714 vs 0.0786 for nvfp4
on the published pack), but it doubles the KV: two 892K conversations left GPU 1 with 0.9 GiB, and
decode alone fell to 289 and bursts to 874.

**MXFP8 is not worth it here.** The 57.6 GiB pack (KLD 0.0390 vs 0.0711 for NVFP4) runs only in peer
mode, needs 41 GiB of RAM, leaves both cards nearly full and halved burst throughput. Reading-overlap
decode fell to 35 tok/s.
