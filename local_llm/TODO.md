# Next experiments

- [Wyrm2](wyrm2/TODO.md) covers Muse spillover from a full worker, two-GPU serving, Qwen replay and slot pressure.
- [Rugged](rugged/TODO.md) covers Arc memory pressure, drafting and tool responses.

## Can Neutrino-2 justify a place on both machines?

Compare the [Arc Vulkan run](rugged/runs/2026_12_23_coding/README.md#0855--neutrino-2-inference-on-arc)
with the [Wyrm2 measurements](wyrm2/runs/2026_12_25_models/README.md#neutrino-2).
Use the same short, cached and growing code prompts when each host next has an
approved window. Record time to visible text and tool success. Compare each
against its local Qwen4 baseline and record the differences in packing and
drafting. The [single-GPU check](wyrm2/TODO.md#how-does-neutrino-2-compare-to-qwen4-on-one-rtx-5090)
remains deferred.
