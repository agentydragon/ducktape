# GitHub GraphQL quota exhaustion

[#5213](https://github.com/agentydragon/ducktape/issues/5213) was closed on 2026-12-29 without
attributing the consumer. Reopen it if the quota is exhausted again.
The [proxy and host recorder](../../README.md) are parked. Start with
[account samples and coverage](acceptance_monitoring.md). Identify the UTC
interval, reset, account and clients in use before choosing any new capture.
Keep raw flows, credentials, request variables and session IDs private.

## What the evidence supports

- **2026-09-06 UTC** — a [two-minute Desktop control](attribution_2026_09_05.md)
  blocked 76 natural cloud batch-status requests. Personal usage rose one point,
  then 651 in 13 seconds after restoration. Strong evidence for that episode.
  The upstream query mix, renderer trigger and other consumers remain uncertain.
- **September–October** — [both observation windows](acceptance_monitoring.md)
  included exhaustion. The [30-day review](https://github.com/agentydragon/ducktape/issues/5213#issuecomment-6736471593)
  found another zero on October 13 at 05:07 UTC and a low of 457 on October 20–21.
  The proxy saw no traffic during the latter dip. Account totals cannot identify
  the client. A quiet week alone cannot establish recovery.

## Evidence by question

- Attribution — [earlier controls](earlier_investigation.md),
  [wyrm2 restart delta](wyrm2_pod_delta_2026_09_04.md),
  [recorder blind spots](recorder_coverage_2026_09_06.md).
  Follow-ups [#5663](https://github.com/agentydragon/ducktape/issues/5663)
  (process history) and [#5666](https://github.com/agentydragon/ducktape/issues/5666)
  (cluster HTTP attribution).
- Desktop compatibility — [local interception](desktop_proxy.md),
  [central canary](central_proxy_migration.md),
  [wyrm2 streaming, connection reuse and acceptance](wyrm2_central_cutover.md).
- Alert delivery — [source-specific ntfy failure](notification_delivery.md).
