# Rugged follow-ups

The [December plan](runs/2026_12_23_coding/PLAN.md) records the original
candidates and controls. Use the [current profiles](runtimes/llama_cpp.md)
when repeating a check.

- Confirm local tool calls and a warm follow-up through the activated router on AC, particularly for the packed Neutrino worker. Check actual occupancy and truncation before increasing prompt depth.
- Compare Qwen4 with and without three-token MTP under the same bounded reasoning budget. [Faster cached decoding](runs/2026_12_23_coding/README.md#0838--qwen4-with-a-higher-pressure-cutoff) still produced no visible code in 2,048 tokens.
- If memory headroom permits, compare Muse with DFlash 2 against the [undrafted Arc run](runs/2026_12_23_coding/README.md#0830--muse-glimmer-15-on-arc). Keep the [pressure controls](power.md).
- [Compare Neutrino against the local Qwen4 baseline](../TODO.md) separately on each host.
