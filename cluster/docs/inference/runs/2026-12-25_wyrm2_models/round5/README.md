# Incremental agent turns on Wyrm2

Follow-up to the [capacity checks](../round4/README.md). All times UTC.
Keep normal serving on the same three routes after the window.

## Plan

- Measure appending about 2K, 8K and 16K words of synthetic tool-like
  data in successive turns at roughly 128K, 512K and 1M. Preserve each
  previous assistant message. Check prefix reuse and first delta, count
  reasoning in completion tokens and report full reply latency separately.
- Test Nano's existing peer split against shorter MTP windows and another
  placement within 52 GiB. Check available quants. Restrict larger tests
  to promising configurations.
- Restart the patched Muse vLLM image with the compiler cache retained.
  Check a tool round trip and two simultaneous long histories. Compare
  with Basalt on the same synthetic sequence.
- Screen modified Muse and Qwen4 packs for published quality evidence.
  Compare generation time using published output counts where compatible.
  No local benchmark suite.
- Verify the restored router and client behavior. Investigate the
  OpenCode paste limit and use the Agentplane operator path if available.
