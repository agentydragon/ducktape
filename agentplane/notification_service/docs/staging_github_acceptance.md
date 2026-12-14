# Staging GitHub acceptance

## Asynchronous receipts — 2026-12-13 UTC

After the [receipt and reconciliation split](https://github.com/agentydragon/ducktape/pull/24268)
and [staging enablement](https://github.com/agentydragon/ducktape/pull/24282), two ready replicas
ran with `github.async_receipts` enabled. From 04:11 to 04:40 UTC, the
[receiver and worker metrics](../README.md#github-webhook-troubleshooting) captured a burst.

- Webhook attempts rose by 4,412 and new acceptances by 4,410. CI accounted for 4,266 new
  receipts. The first `admission_timeout` sample was already 2 at 04:22:34 and stayed flat.
  An increase computed from those samples misses both failures. Sampled waiting counts stayed zero.
- The largest sampled queue held 83 receipts at 04:22:34. Its first receipt was 23 seconds old.
  Both replicas reported zero depth and age in the 04:24 minute. Worker failures stayed at zero.
- Enqueued and applied counters rose by 4,410 and 4,414 respectively. These are sums of per-replica
  changes sampled once a minute at :09 and :34. Use the shared depth gauge to assess backlog.
  The two counter changes cover different sets of receipts.

Eight slow `github.apply_receipt` transactions took up to 1,738 ms. Other operations also slowed.
The sample shows the queue draining after a burst. It cannot establish the cause of admission
timeouts, whether GitHub deliveries were redelivered, or whether agents received or acknowledged them.

## Compact-fact cutover preflight — 2026-12-05

Both ready replicas ran `agentplane-notification-service:devel-20261205202733-9dc7a7f`
(commit `9dc7a7f944a316284d0962e0f17d8c49f17f88df`). Its `IngestTx` wrote compact facts.
Of 606,223 receipts, zero had SQL-NULL facts and 343,536 had expired raw bodies. No existing row
needed a JSON-null marker that the previous reader could misinterpret. Pre-fact writers omit the
required column and remain outside the [rollback boundary](../README.md#github-event-retention).

## Workflow-job and issue delivery — 2026-10-09

[Rejection logs](https://github.com/agentydragon/ducktape/pull/9528) explained the sampled HTTP
400s after the shared-state rollout. The receiver rejected 142 unsupported `workflow_job` events
and one unsupported `issues` event. No signature or validation failures appeared. After
[#9531](https://github.com/agentydragon/ducktape/pull/9531), the live schema exposed both events and
the `issue` subject. All 166 sampled webhook responses were HTTP 202 with no rejection diagnostics.

The exercise used existing workflows and code on `agentydragon/ducktape`.

- An explicit `workflow_job` subscription on `devel` received the completed
  [announce job](https://github.com/agentydragon/ducktape/actions/runs/37888498514/job/113683830200)
  at inbox cursor 1436 (head `afd8a805dc660ff2786956432996be903061b871`).
- Issue #8956 passed authorization, shared refresh and subscription processing. Operator-authorized
  [#9535](https://github.com/agentydragon/ducktape/issues/9535) produced `issues.opened`,
  [`issue_comment.created`](https://github.com/agentydragon/ducktape/issues/9535#issuecomment-6074921995)
  and `issues.closed` at cursors 1437–1439. All matched the issue-only subscription. The comment
  ID and content matched. The opening webhook arrived after subscription creation.
- The test issue was closed, temporary subscriptions cancelled and entries acknowledged through
  cursor 1439. Coverage was limited to these paths. Other filters, issue/PR exclusions, forks,
  revocation and redelivery deduplication were outside this exercise.

## Shared GitHub state and client rollout — 2026-10-09

After [#9482](https://github.com/agentydragon/ducktape/pull/9482) (`00003af`), new pods accepted
webhooks with HTTP 202. An authenticated read of a cancelled PR subscription returned `github.access`
and `github.subject` with valid repository access and no access error or retry deadline.

After [#9544](https://github.com/agentydragon/ducktape/pull/9544)
(`2d23dc31af50999a4ca76f41d90612402a3fa8d0`), ten minutes of logs (up to 5,000 lines per pod)
showed 167 webhook responses (202), 51 readiness responses (200) and no errors, rejections or
refresh failures. Authenticated status still worked. The cached access success predated rollout,
so this did not demonstrate a fresh outbound request. CI covered custom endpoints, timeouts,
version overrides, token caching and redirect rejection.

## Waived live acceptance exercises

On 2026-10-09 the operator accepted automated coverage for failure and retry diagnostics
(including rendered frontend fixtures) and shared refresh reuse across overlapping subscriptions
and restarts. The operator waived both live exercises. This rollout did not inject failures or
test shared refresh reuse in staging. Keep the automated regressions.

## Initial delivery acceptance — 2026-10-04

The operator confirmed App **5188971** on all their repositories. The
[rollout](https://github.com/agentydragon/ducktape/issues/8956#issuecomment-5983967691) had two
ready replicas, successful migrations, healthy Flux and no database reset. Without integration-app
API calls, 13 real `agentydragon/ducktape` branch CI events (`workflow_run`, `check_run`, `check_suite`,
`status`) reached the inbox and harness. [One PR comment](https://github.com/agentydragon/ducktape/pull/8982#issuecomment-5984066218)
matched both overlapping subscriptions in a single entry. Reads preserved acknowledgement. The
agent acknowledged through cursor 24 and cancelled test subscriptions.

This exercise excluded redelivery deduplication, restart recovery, revoked access, other repositories,
broader event and fork coverage, negative ingress probes and [debounce](https://github.com/agentydragon/ducktape/pull/8988).
