# Local inference experiments

- Follow [the Wyrm2 experiment rules](../AGENTS.md#wyrm2-inference-experiments) for serving pauses and weight moves. Check [storage](wyrm2/storage.md) before timing disk-backed models. For Rugged, record [power and memory controls](rugged/power.md).
- Prefer published coding evaluations. Spend local GPU time on fit, speed, memory pressure, tool use, context and cache behavior. Keep functional probes small. Use synthetic inputs and keep private prompts, credentials and session identifiers out of committed logs.
- Start in `<host>/runs/YYYY_MM_DD_topic/README.md`. Record the question, checkpoint revision and quantization, runtime commit or image, placement, limits, test conditions, results, failures and recovery. Link the exact invocation. Add `PLAN.md` for a multi-stage run.
- Put launch settings in `configs/`, structured measurements in `results/`, relevant sanitized logs in `logs/` and charts in `plots/` as needed. Keep one-off drivers with the run. Share reusable code in [tools](tools/README.md).
- Distinguish the advertised window, configured budget, actual input tested and concurrent histories. Report cold prefill and warm follow-ups separately, with time to first reasoning and visible text when available. Separate per-request rates from aggregate throughput and direct-server checks from client tests.
- Preserve the decision and a commit-pinned source link when retiring a run. Keep the later state of a deployment in its guide so the historical observations remain intelligible.
