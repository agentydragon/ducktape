# GitHub webhook load replay

Run the manual PostgreSQL and HTTP replay on RBE.

```bash
bbr test //agentplane/notification_service/internal/sources/github/webhook:burst_load_test --test_output=all --test_arg=-test.v
```

The defaults exercise asynchronous receipts and shadow scheduling with 8 active handlers, 16 waiting requests, a 500 ms admission wait and a 10 s webhook timeout. The replay schedules 80 signed CI requests 25 ms apart (40/s) and sends a branch move halfway through.

- Compare inline processing with `--test_arg=-async_receipts=false`. Compare scheduling with `--test_arg=-wake_mode=app` or `--test_arg=-wake_mode=targeted`.
- Change the burst with `--test_arg=-requests=160 --test_arg=-interval=10ms`. Use `--runs_per_test=3` to see run-to-run variation.
- Pass `-webhook_concurrency`, `-webhook_queue_size`, `-webhook_queue_wait_ms` and `-webhook_timeout_ms` through `--test_arg` to vary the admission settings within the service's validation bounds.

The disposable database starts with 500,000 unmatched check-run receipts, 12,500 empty pull-request subjects and 100 followers of one PR. Before a fork check is associated with the PR, app and shadow scheduling should produce 100 empty claims and targeted scheduling should produce none. After association every follower must receive that check.

An HTTP 202 confirms storage. The production receipt worker listens for PostgreSQL notifications and publishes queued receipts during the burst. At each phase boundary the replay waits for all accepted receipts to publish before draining due subscriptions through the matcher and recorder. It checks every follower's fake mailbox, verifies the empty subjects stayed unchanged and requires zero worker failures and no remaining due subscriptions.

Read the `publication` lines for queue depth sampled after HTTP responses, time spent waiting for the worker to catch up, and cumulative queue counters. That wait includes polling and excludes the subsequent follower drain. The `post_burst_drain` lines report accepted HTTP latency, refusals, the original branch response and any retry, a gRPC health check during the burst, pool and heap statistics, and follower drain results. The health check shares the database pool (16 open connections, 8 idle).

A passing test can still have capacity refusals. Check for zero refusals and timeouts, a first-attempt branch success, accepted p99 below one second and a complete drain over repeated runs. The replay does not measure sustained traffic or real Dispatcher latency. The `manual` and `bench` tags keep it out of routine CI.
