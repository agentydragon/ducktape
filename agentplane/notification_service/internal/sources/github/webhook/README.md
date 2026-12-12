# GitHub webhook load replay

Run the manual PostgreSQL and HTTP replay with:

```bash
bbr test //agentplane/notification_service/internal/sources/github/webhook:burst_load_test --test_output=all
```

It seeds a disposable database with 500,000 unmatched check-run receipts and 12,500 pull-request subjects without snapshots, creates 100 followers, records a late fork association, then sends 80 signed CI requests at 40 requests per second with a branch move in the burst. The webhook handler is configured for 8 active requests, a queue of 16, a 250 ms queue wait, and a 10 s request timeout. The database pool allows 16 open and 8 idle connections. A gRPC health check pings that same pool while the burst is active. The test drains due subscriptions through the production matcher and recorder.

The `post_burst_drain` logs report HTTP acceptance percentiles (calculated from accepted CI requests only), busy and unavailable responses, the original branch-move result and any retry, gRPC health latency, database-pool and Go heap statistics, changed empty subjects, and drain counts and duration. It checks receipt matching, asserts the inert pull-request subjects stayed unchanged, and verifies that no follower remains due after each drain. Timing values are measurements, not pass thresholds. The `manual` and `bench` tags keep the seeded workload out of routine CI.
