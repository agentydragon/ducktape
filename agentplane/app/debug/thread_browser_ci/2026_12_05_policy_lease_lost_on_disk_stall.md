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

1. For 5–13 s the API server answers nothing, and other processes stall too, each resuming at its own time. 5 s lease request timeouts fired late: S9 leader by 1.7 s, S13 leader by 5.5 s and standby by 2.6 s, S12 leader by 6.1 s. S12's standby controller resumed at 21:47:55.3, its leader at :58.6. The API server recovered last each time, up to 3.5 s after the first controller. Staggered resumes fit per-process I/O blocking (log writes, page-ins), not a whole-VM pause. No disk metrics were retained, so the stall's trigger is unknown.
2. etcd waits on those writes although envtest passes `--unsafe-no-fsync`. Local check with the pinned etcd 3.7.0: with its data on a frozen ext4 loop mount (`fsfreeze -f`), a put returned 503 after 7 s; with its data on `/dev/shm`, 1 ms, the ext4 mount still frozen.
3. The Policy Controller renews its Lease every 2 s with controller-runtime's 10 s renew deadline. Past it, the manager returns `leader election lost` and the process exits 1, taking PolicyService with it. The fixture does not restart it.
4. The test's next Environments process starts after the stall. Its PolicyService watches dial the exited controller, so it never reports `SERVING`.

## Not a snapshot restore

- etcd starts and stops inside one action; BuildBuddy saves a recycled VM only after an action ends. `GetExecution`'s `firecracker.VMMetadata`: S13 restored at 02:04:01, S12 restored at 21:46:04, S9 booted at 02:04:20, each 1.5–3 min before its stall. 9 of the 17 passing runs in `aeedc874` also ran on restored VMs.
- etcd's wall-clock and monotonic durations agree within 13 ms through the stalls (S9: 6.4 s requests on both clocks), so no clock jumped.
- All three ran on `sjc-prod-*` executors: 3 of 18 shard runs there, 0 of 19 on GKE executors across both invocations.

## Change

[`envtest/main.go`](../../../testing/envtest/main.go) puts etcd's data directory on `/dev/shm`, as the [K3s stack](../../../system_tests/k3s/baseline.py) does for its datastore. That covers every user of `kubernetes_apiserver.py`. Candidate fix: no RBE run can trigger a stall on demand. The leaders' own stalls (at most 6.1 s) stayed under the 10 s renew deadline, so an API server that answers when they run should let them renew; a controller stall over 10 s would still end in `leader election lost`.

Not covered: other disk writers (Postgres behind History and the Dispatcher, every log file) still stall.

Separately, every test after a shard's first waits about 16 s for the `test-sandbox-namespace` Lease, because the previous test's controller does not release it on shutdown. All three stalls fell inside that wait.
