# GitHub webhook load replay

Run the manual PostgreSQL and HTTP replay with:

```bash
bbr test //agentplane/notification_service/internal/sources/github/webhook:burst_load_test --test_output=all --test_arg=-test.v
```

Pass `--test_arg=-webhook_queue_wait_ms=500` to compare a longer wait, or vary `-webhook_queue_size` and `-webhook_concurrency` the same way. Use `--runs_per_test=3` to see run-to-run variation.

The default wake mode is `app`. Pass `--test_arg=-wake_mode=shadow` or `--test_arg=-wake_mode=targeted` to compare scheduling. Before the fork association, the replay expects all 100 followers to claim empty work in app and shadow modes and zero claims in targeted mode. After association, all three modes must deliver the earlier check to every follower.

It seeds a disposable database with 500,000 unmatched check-run receipts and 12,500 pull-request subjects without snapshots, creates 100 followers, records a late fork association, then sends 80 signed CI requests at 40 requests per second with a branch move in the burst. The webhook handler is configured for 8 active requests, a queue of 16, a 250 ms queue wait, and a 10 s request timeout. The database pool allows 16 open and 8 idle connections. A gRPC health check pings that same pool while the burst is active. The test drains due subscriptions through the production matcher and recorder.

The `post_burst_drain` logs report latency percentiles for accepted CI requests, busy and unavailable responses, the original branch-move result and any retry, gRPC health latency, database-pool and Go heap statistics, changed empty subjects, and drain counts and duration. The test checks receipt matching, asserts the inert pull-request subjects stayed unchanged, and verifies that no follower remains due after each drain. The `manual` and `bench` tags keep the seeded workload out of routine CI.

Check rejection counts alongside p99 even on a passing run. The test allows capacity refusals so it can measure the backlog that remains after overload. For a rollout, look for zero refused requests, no timeouts, and p99 under one second across repeated runs. All followers select the same PR. The test drains after the burst and uses a fake mailbox. The shared-pool health probe and final Go heap sample give limited evidence about service availability and memory use under sustained load.
