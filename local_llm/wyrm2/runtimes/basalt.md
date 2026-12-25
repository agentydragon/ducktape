# Basalt placement on Wyrm2

Use the [serving guide](../../../cluster/cdk8s/inference/README.md#basalt) for
active settings and [checkpoint staging](../storage.md) for disk-backed data.

- **Muse** uses one replica per GPU. [Four 112K reads](../runs/2026_12_25_models/round6/README.md) took up to 28.7 s on fixed workers versus 57.5 s on a 22/30 layer split. Test routing separately with stable Session IDs. A busy worker can spill to its peer.
- **Nano** uses peer mode. [Reserve and draft comparisons](../runs/2026_12_25_models/round5/README.md#nano-placement) favor keeping the 2 GiB display reserve for general use.
- **Qwen4** uses MTP and an equal layer split. [Turnover](../runs/2026_12_25_models/round4/README.md#start-returning-agents-first) can evict a warm history. Starting the warm requests first helped in one repeat.

## Earlier checks

The December 15 [pool](../runs/2026_12_15_basalt_pool/README.md),
[peer](../runs/2026_12_15_basalt_peer/README.md) and
[slot](../runs/2026_12_15_basalt_slots/README.md) tests measured short bursts.
[Parallel long sessions](../runs/2026_12_15_basalt_long_agents/README.md)
exposed stalls those checks missed. Use the [load harness](../../tools/agent_load/README.md)
for recovery tests and the [streaming probe](../../tools/README.md) for
bounded tool, retrieval and cache checks.
