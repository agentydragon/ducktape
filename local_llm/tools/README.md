# Experiment tools

Run Bazel commands from the repository root. Use an isolated endpoint with a
loaded model. The [streaming probe](probe/probe.py) defaults to
`http://127.0.0.1:18080` and alias `trial`.

```sh
bb run //local_llm/tools/probe -- --tools --speed 1 4
bb run //local_llm/tools/probe -- --effort low --read 32768
```

- Use `--chain` for two dependent calls. For [append measurements](../wyrm2/runs/2026_12_25_models/round5/README.md#reproduce), use `--turns`. Record the returned token counts because the generated word counts depend on the tokenizer.
- For independent histories use `--sessions` with `--session-words`. Use `--session-ids` to test affinity through the router or `--ports` for fixed worker assignment. The two answer different questions.
- [Agent load](agent_load/README.md) runs a Basalt candidate on Wyrm2 and measures throughput, memory and recovery after long histories.
- [Coding tools](eval/README.md) include a task verifier, tool-call probes, network isolation and frozen evaluation inputs.
- [Rugged plot](rugged_plot/plot.py) compares the [October measurements](../rugged/history.md) with the [published index](../../docs/artificial_analysis/README.md).
