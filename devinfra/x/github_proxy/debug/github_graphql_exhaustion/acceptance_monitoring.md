# GraphQL quota acceptance monitoring

[Investigation and later recurrences](README.md) · [exporter](../../../../../cluster/exporters/github_graphql_rate_limit/main.py)
· [scrape configuration](../../../../../cluster/cdk8s/github_exporter/app.py)
· [alert rules](../../../../../cluster/cdk8s/monitoring/rules.py)

## Coverage and interpretation

Each successful `/metrics` scrape validates a fresh GraphQL response and its
quota headers. Upstream or header failures return 502. Neither `/healthz` nor
REST `/rate_limit.resources.graphql` measures this bucket.

For each recurrence save UTC boundaries, account, minimum remaining, last zero,
reset and raw sample gaps. The one-minute scrape can miss exhaustion followed
by reset. Retain direct errors. Check exporter `up` separately. Report client
use and capture coverage for that interval. Terminal flows miss unfinished
requests. Subtract synthetic probes before attributing block counts.

## Observation windows

- **2026-09-06 UTC** — wyrm2 block began 01:35:27, reset observed 01:35:46.
  Desktop was initially broken. The observation window starts at the
  [08:43 operator checkpoint](wyrm2_central_cutover.md#acceptance).
- **September 13 and 20** — minimum remaining **0** after both seven and
  fourteen days. Fourteen-day fresh-grid coverage 98.29% (19,808 raw samples).
- **October 10 review** — prior seven days 96.99% fresh. Last observed zero
  October 5, 11:11:01 UTC. See [later exporter evidence](README.md#what-the-evidence-supports).

## Fixed-time queries

For a new seven-day endpoint, set the query API's `time` to that endpoint:

```promql
min(min_over_time(github_graphql_rate_remaining{github_account="agentydragon"}[7d]))
```

Fresh quota coverage on a one-minute grid, allowing 90-second sample age:

```promql
avg_over_time((max((time()-timestamp(github_graphql_rate_remaining{github_account="agentydragon"})) < bool 90) or vector(0))[7d:1m])
```

For a two-week endpoint use the corresponding `time` and `14d`. Inspect raw
retained timestamps and exporter success separately, as in the historical
examples below; an empty exhaustion query alone is insufficient.

## Historical query examples

These examples use the verified snapshot **2026-09-06T01:59:05Z**, Unix
`1788659945`, 1399 seconds after the start. Fix the API query's `time` to that
timestamp.

Minimum remaining:

```promql
min(min_over_time(github_graphql_rate_remaining{github_account="agentydragon"}[1399s]))
```

Result: **4999**. There were **24** retained post-start quota samples:

```promql
sum(count_over_time(github_graphql_rate_remaining{github_account="agentydragon"}[1399s]))
```

Last retained zero since start; an empty result means none observed:

```promql
max(max_over_time(((timestamp(github_graphql_rate_remaining{github_account="agentydragon"}) and (github_graphql_rate_remaining{github_account="agentydragon"} == 0)) >= 1788658546)[1d:15s]))
```

Result: **empty**. At the seven-day endpoint change `[1d:15s]` to `[7d:15s]`.
Apply `timestamp` before filtering: `timestamp(metric == 0)` reports subquery
evaluation times rather than the original sample timestamps. The last raw zero
before the start was **01:34:58.191Z**, Unix `1788658498.191`.

One-minute-grid fresh quota coverage, allowing a 90-second sample age:

```promql
avg_over_time(((max((time()-timestamp(github_graphql_rate_remaining{github_account="agentydragon"})) < bool 90) or vector(0)) and on() (vector(time()) >= 1788658546))[1399s:1m])
```

Result: **1.0**. Missing series become zero rather than disappearing from the
denominator. This is sampled freshness, not proof of every scheduled scrape.
Check successful upstream-fetch coverage on the same grid:

```promql
avg_over_time(((max((up{job="github-graphql-rate-exporter-agentydragon",namespace="monitoring"} == 1) and ((time()-timestamp(up{job="github-graphql-rate-exporter-agentydragon",namespace="monitoring"})) < 90)) or vector(0)) and on() (vector(time()) >= 1788658546))[1399s:1m])
```

The `max` unions old and replacement targets. Simple summed success/attempt
ratios can falsely penalize a healthy replacement when an old failed target
remains discovered. Earlier fixed-time verification at 01:42:03Z showed seven
quota samples, seven successful scrapes, and both grid-coverage measures 1.0.

The previous 24 hours were **not fully covered**: fresh-grid coverage was
97.2917%, with eight raw-sample gaps longer than 90 seconds. The longest was
28m02.738s, September 5 at 08:13:55.454–08:41:58.192Z.

## Alerts are not delivery proof

The [exhaustion rule](../../../../../cluster/cdk8s/monitoring/rules.py)
latches a sampled zero for five minutes. Missing observations and failed
scrapes (`TargetDown`) have separate alerts. Check actual delivery per receiver.

At 01:59:05Z, one-hour webhook metrics for `monitoring-alertmanager` showed
approximately 63 attempts and zero failures on `alertmanager-monitoring-0`,
versus 62 attempts and 52 failures on `alertmanager-monitoring-1`. Replica 1's
01:57:31 logs showed TCP connection timeouts to the ntfy destination. Replica
0's earlier 23:59 failures were HTTP 429, provider code 42908, daily message
quota reached. These are distinct observed failure modes, not proof of one
common cause or failure of any particular GitHub notification.

Metrics lack receiver/alertname labels; logs identify the shared `ntfy` path.
No synthetic notification was sent. End-to-end delivery remains unverified.
[Subsequent transport checks](notification_delivery.md) reproduce the failing
replica's source-specific TCP path outside the Alertmanager process as well.
