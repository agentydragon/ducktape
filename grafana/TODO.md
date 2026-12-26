# Dashboard visual tests

[Current scenarios and fixture format](visual_tests/README.md) ·
[Original spike](https://github.com/agentydragon/ducktape/pull/13568)

## Fixtures

- **Detect drift.** [Replay](visual_tests/recorded.py) can serve old data
  under unchanged panel and query IDs. Track query provenance or fingerprints.
  Require explicit review on change, reasons for empty results and a way to
  record corrected capture queries. Never invent fallback data.
- **Refresh recordings.** Evaluate Grafana export and rendering support.
  Preserve measured shapes, scale, gaps, consistent aliases, capture window
  and corrections. Trim and anonymize labels and logs. Keep raw captures private.
- **Choose a default.** Keep both [Piraeus scenarios](../cluster/cdk8s/monitoring/dashboards/BUILD.bazel)
  for comparison. Compare replay with synthetic Prometheus on runtime,
  authoring, maintenance, realism and query coverage. Include the
  [Agentplane scenario](../cluster/cdk8s/monitoring/dashboards/test_agentplane_dashboard_visual.py)
  and assess Loki and ClickHouse before defining exceptions.
- **Standardize placement.** Reconcile monitoring’s named `visual_fixtures/`
  files with generic GitHub and gateway filenames. Keep data beside dashboard
  owners and shared machinery in `//grafana/visual_tests`.

## Capture and review

- Diagnose startup, capture and post-screenshot stalls from
  [`grafana-stages.log`](visual_tests/visual_harness.py) in undeclared outputs.
  Fill timing or teardown gaps. Measure setup costs before sharing Grafana
  or browsers, grouping captures or reusing Grafana across BuildBuddy VMs.
  Compare isolation, networking, parallelism, caching and per-dashboard baselines.
- Obtain exact base/head captures with matching fixtures and settings
  ([#13556](https://github.com/agentydragon/ducktape/issues/13556)).
  [Baseline selection](../devinfra/pr_visuals/docs/publisher.md#baseline-resolution)
- Design an explicitly launched, trusted live preview. Specify launch authority,
  credential scope, network access, retention and viewer access. Keep production
  screenshots out of the public PR gallery.
