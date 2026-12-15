# CDviz follow-ups

Broader dashboard requirements: [#14122](https://github.com/agentydragon/ducktape/issues/14122). Remove entries when done.

## Check live feedback query latency

On 2026-12-12 a temporary [feedback dashboard](commit_feedback.py) hit the verifier's 45-second read timeout on
`/api/ds/query` at the default 24-hour range. [The table layout change](https://github.com/agentydragon/ducktape/pull/24086)
left all seven query targets unchanged. At one hour all seven direct datasource checks passed, but two browser
datasource requests remained pending after 45 seconds. The [isolated browser test](test_ingestion_visual.py)
exercises a small event history and cannot establish query cost at production volume.

With permission for the [Grafana verifier](../../../grafana/skill/SKILL.md), compare `--live-uid ci-commit-feedback`
at `--from now-24h` and `--from now-1h`. Identify which requests are slow and where they spend time. Each query uses
`ci_feedback`, which reads a day before the selected window to reconstruct head transitions. Check whether repeated
replay dominates before changing the query or sharing results. Preserve supersession, both arrival clocks and
historical policy changes. Verify every panel returns and renders at the default range under the existing timeouts.

## Evaluate trimming stored webhook payloads

The webhook transformer currently copies the entire GitHub body into `customData.github`. On 2026-12-04, workflow and
job webhook payloads accounted for roughly 5.2 GiB in the event lake. Measure the savings from retaining only useful
fields while preserving dashboard queries, event identity, deduplication, and the future webhook requirements below.
Compare representative events and test the resulting dashboards before changing the transformer. Decide whether raw
bodies are needed for future analysis and how any change affects existing data; trimming new events will not reclaim it.

## Store `status`, `check_run` and `push` webhooks

Not collected today, so `ci_feedback` has no early-red clock (BuildBuddy's live test status is a GitHub commit status) and
no push clock (updates use `pull_request.updated_at`).

- Subscribe: add the events to `events` in `tf/gitops/cdviz-github-webhook/main.tf`.
- Transform: the pinned `github_events/to_v0_5.vrl` dispatches on payload fields and drops these: `status` and
  `check_run` match no branch; `push` emits only on branch creation. Add a local VRL (like `github_policy.vrl`) that runs
  first, keeps the raw body in `customData.github` and passes other events to the upstream transformer. Event clocks:
  `status.updated_at`; `check_run.started_at`/`completed_at`; `push` `repository.pushed_at` (not
  `head_commit.timestamp`, the commit time).
- Keep `X-GitHub-Delivery` (`headers_to_keep`) to detect redeliveries and duplicates.
- Drop `check_run` events from the `github-actions` app: they duplicate `workflow_job`. Keep other apps' check runs.

Done: a PR head's status, non-Actions check run and push events land in `cdviz.cdevents_lake` with raw bodies,
delivery IDs and source clocks, and an Actions job is not stored twice.

## Use them in `ci_feedback`

Add the first failing BuildBuddy live status as a red clock beside job completion, and the push arrival as the head
start clock where one exists. Keep the existing clocks labeled as proxies.

Done: the commit-feedback dashboard shows push-to-green and first-red-from-status for heads that have those events.
