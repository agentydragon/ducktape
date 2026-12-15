# Grafana dashboard PR visuals

Use the [dashboard build output](../skill/SKILL.md#dashboard-source-and-artifact)
as the visual test input. The macro in `//grafana/visual_tests:visual_test.bzl`
supplies the Docker, runfiles, and visual-publication wiring.

Declare a target beside the dashboard and supply its fixture data:

```bzl
load("//grafana/visual_tests:visual_test.bzl", "grafana_dashboard_visual_test")

grafana_dashboard_visual_test(
    name = "dashboard_visual_test",
    dashboard = ":home-gateway.json",
    fixture_data = ":dashboard_visual_fixture.json",
)
```

The shared scenario starts isolated Grafana and replays dashboard-owned query
responses. It renders the dashboard in kiosk mode, activates lazy panels, waits
for queries to finish, then publishes one full-page screenshot via
structured test-output records. For this appearance-only fixture it converts query
variables to fixed choices, maps Loki and ClickHouse datasource references to
the built-in Prometheus frontend, and intercepts datasource queries. Each fixture
explicitly provides choices for query variables and a Grafana response for every
panel and query. For example:

```json
{
  "variables": { "node": ["node-a", "node-b"] },
  "panels": {
    "1": {
      "A": {
        "frames": [{ "schema": { "fields": [{ "name": "Value", "type": "number" }] }, "data": { "values": [[42]] } }]
      }
    }
  }
}
```

The fixtures were captured from live datasource responses over representative time
ranges, then trimmed. Where recent data was missing, an older window is used and
noted in the fixture. Trimmed time series advertise their retained sample spacing
so Grafana connects consecutive samples while preserving larger gaps. Identifying strings and log contents are replaced with
placeholders; selected storage, memory and CPU values retain their measured
scale and history. Other numeric series are normalized. Capture notes identify
queries that needed a correction to obtain data. An absent query or variable
fixture fails the test; an explicitly empty frame represents a real empty result.
Repeated panels can provide `variant_variable` and `variants` keyed by the
selected fixture value, so each repeated row uses its own recorded data.

Recordings may use `grafana-recorded-shared-v1`: `shared` holds ordinary JSON
subtrees and `fixture` holds the response, with singleton
`{"$recorded_ref": "value_001"}` objects referring to shared entries. References
can occur at any depth (including inside shared entries). These are literal
captured arrays and schema fragments, with no generated samples, interpolation,
or compression. Expansion precedes the same query/variable validation and
returns independent copies at every use. Missing/cyclic references and unknown
versions fail. Ordinary unencoded fixtures remain supported.

For capture/refresh, retain the existing sanitization and capture notes, then
run the codec on the full recording (paths below are examples):

```sh
bb run //grafana/visual_tests:fixture_codec_cli -- compact capture.json dashboard_visual_fixture.json
prettier --write dashboard_visual_fixture.json
bb run //grafana/visual_tests:fixture_codec_cli -- expand dashboard_visual_fixture.json expanded.json
```

The compactor verifies expanded-object equality before writing. Also compare the
expanded parsed JSON with the sanitized capture after formatting, then discard
the extra capture/expanded files and run the dashboard's visual target. Do not
refresh recordings merely to re-encode them. `$recorded_ref` and
`recorded_format` are reserved keys: capture input containing either is rejected
rather than silently reinterpreted. Use expansion to inspect/edit a full
response; editing a shared entry intentionally affects all its references.

This scenario does **not** execute or validate PromQL, LogQL or SQL, datasource
plugins, or production substitutions. The fixtures preserve captured data shapes,
but may not cover every variable choice or current live state. A green test only
means Grafana loaded and produced these recorded-data screenshots. Add a custom
scenario and fixture where query execution coverage is needed.

[Piraeus](../../cluster/cdk8s/monitoring/dashboards/test_piraeus_dashboard_visual.py) and
[Agentplane](../../cluster/cdk8s/monitoring/dashboards/test_agentplane_dashboard_visual.py)
run real dashboard queries against synthetic Prometheus data.
[`prometheus_dashboard`](visual_browser.py) starts the isolated services and browser,
supplies the kiosk URL and checks the overview's datasource responses. Each scenario
owns its samples, variable choices, readiness checks and capture point.
Neither mode contacts production or reads cluster credentials.

Run a target on the remote Docker-capable executor, for example:

```sh
bbr test //cluster/cdk8s/monitoring/dashboards:piraeus_dashboard_visual_test
```

The PR visuals publisher owns
[baseline selection and fallback labels](../../devinfra/pr_visuals/docs/publisher.md#baseline-resolution).
For live datasource and browser checks, follow the
[Grafana verifier and credential-consent instructions](../skill/SKILL.md#credential-consent).
Keep production-derived screenshots out of the public PR visuals gallery.

Open design and maintenance work is tracked in [grafana/TODO.md](../TODO.md).
