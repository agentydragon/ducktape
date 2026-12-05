# Policy Controller lease lost during an executor disk stall

## Failures

Setup error in `app_process`: the App's Environments process never reports gRPC `SERVING` (`go_process.py` `health`). Teardown error: the Sandbox-namespace Policy Controller had exited with `leader election lost`.

| Invocation                                                                                               | Shard, test                                                               | Lease renewal blocked                     |
| -------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- | ----------------------------------------- |
| [`5445f638`](https://app.buildbuddy.io/invocation/5445f638-1f9b-5989-9bfc-b50e32c596cc) devel `eb05f5cf` | S12 A1, `test_browser_sends_a_command_...[desktop]`                       | `PUT` 21:47:47.5, 11.1 s                  |
| [`aeedc874`](https://app.buildbuddy.io/invocation/aeedc874-0e17-5e6c-b9cc-aa07c95661aa) #22070           | S9 A1, `test_thread_follows_bottom_until_reader_scrolls_up[phone-normal]` | `PUT` 02:07:11.3, 6.7 s, then `GET` 3.3 s |
| same                                                                                                     | S13 A1, `test_browser_sends_a_command_...[phone]`                         | `PUT` 02:05:37.3, 10.5 s                  |

Each was the second test of its shard, 12–22 s into it. The retried attempts S12 A2 and S13 A2 passed; their slowest Policy Controller request took under 0.1 s.

## Mechanism

1. For 5–13 s, the periodic log lines stop (the Environments Runtime observer's once-a-second loopback retry, History's ~56 ms fold line) and the API server answers nothing. Work that touches no disk continues: in S13 the `test-sandbox-namespace` controller started a lease `GET` at 02:05:40.08, on its retry schedule, inside the window. No disk metrics were retained, so the stall's trigger is unknown.
2. etcd waits on those writes although envtest passes `--unsafe-no-fsync`. Local check with the pinned etcd 3.7.0: with its data on a frozen ext4 loop mount (`fsfreeze -f`), a put returned 503 after 7 s; with its data on `/dev/shm`, 1 ms, the ext4 mount still frozen.
3. The Policy Controller renews its Lease every 2 s with controller-runtime's 10 s renew deadline. Past it, the manager returns `leader election lost` and the process exits 1, taking PolicyService with it. The fixture does not restart it.
4. The test's next Environments process starts after the stall. Its PolicyService watches dial the exited controller, so it never reports `SERVING`.

## Change

[`envtest/main.go`](../../../testing/envtest/main.go) puts etcd's data directory on `/dev/shm`, as the [K3s stack](../../../system_tests/k3s/baseline.py) does for its datastore. That covers every user of `kubernetes_apiserver.py`. Candidate fix: no RBE run can trigger a stall on demand.

Not covered: other disk writers (Postgres behind History and the Dispatcher, every log file) still stall.

Separately, every test after a shard's first waits about 16 s for the `test-sandbox-namespace` Lease, because the previous test's controller does not release it on shutdown. All three stalls fell inside that wait.
