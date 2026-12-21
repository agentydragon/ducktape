# MHI suspend failure after a two-day sleep

Read-only journal review on rugged on 2026-12-21; kernel `7.3.7`.
Tracking issue: [#11789](https://github.com/agentydragon/ducktape/issues/11789).
Raw evidence: [`journal.txt`](journal.txt) (filtered journal, 12-19 14:11 → 12-21 12:27) and
[`mmcli_after.txt`](mmcli_after.txt) (state at 12:26), [`journal_mm_restart.txt`](journal_mm_restart.txt) (ModemManager restart).

| Time (PST)        | Observation                                                                                                                                                                                                                     |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 12-19 14:11:30–31 | `gnome-session` requests suspend. `modem1` goes `connected → disabled`, logs `power state updated: low`, then drops the sleep inhibitor (~0.67 s after the request). `PM: suspend entry (s2idle)`.                              |
| 12-21 12:16:28    | Six MBIM transaction timeout warnings, logged as the system wakes. Wake source not established.                                                                                                                                 |
| 12-21 12:16:29    | `PM: suspend exit`. bpftrace logs the first sleep's result as `ret=0 dev_wake=0 pending_pkts=0` (printed at 12:16:40).                                                                                                          |
| 12:16:32–33       | ModemManager reprobes `wwan0{qcdm0,mbim0,at0}`.                                                                                                                                                                                 |
| 12:16:35–40       | Power key pressed; `gsd-media-keys` requests suspend. ModemManager drops its inhibitor immediately (no low-power transition: no modem object exists yet).                                                                       |
| 12:16:42          | Both kernel attempts within the request fail: `mhi-pci-generic 0000:71:00.0` suspend returns `-16` (`EBUSY`); bpftrace `ret=-16 dev_wake=0 pending_pkts=3` twice. systemd-sleep: `Device or resource busy`. Resume at 12:16:43. |
| 12:16:52          | Reprobe completes; ModemManager creates `modem2` (plugin `foxconn`; `wwan0at0` unhandled).                                                                                                                                      |
| 12:17:04          | `modem2` reaches `disabled`, then is disposed (`teardown not called before dispose`). NetworkManager's enable fails: the D-Bus object no longer exists.                                                                         |
| 12:17:08          | Six more MBIM transaction timeouts.                                                                                                                                                                                             |
| 12:26             | `mmcli -L`: no modems. `/sys/class/wwan/wwan0{at0,mbim0,qcdm0}` still exist. No later ModemManager activity.                                                                                                                    |

Same shape as the [December 16](../20261216T021407_0800/findings.md) and
[November 8](../20261108T191127_0700/findings.md) captures: a successful
sleep, MBIM timeouts on resume, then a second suspend during reprobe that
fails with pending packets and no held `dev_wake` reference, and finally no
modem object. Differences from December 16:

- The first sleep was about 46 h long, not 16 s, so a rapid re-suspend isn't
  needed for the post-resume MBIM timeouts.
- The second request came from a manual power-key press, 11 s after resume,
  not an automatic re-suspend.
- `pending_pkts=3` in both attempts (December 16: 6, then 3).

Still open: what queues the packets, and whether the post-resume MBIM
timeouts or the immediate inhibitor drop during reprobe cause the failure.
No recovery was attempted before the capture above.

**Recovery:** `systemctl restart ModemManager` at 12:30:08 was enough, with no
reboot or PCI reset. Setup ran without MBIM timeouts. `modem0` was created at
12:30:29, saw one `missing-or-unknown-apn` network rejection at 12:30:42,
registered at 12:30:44, and reached `connected` (Google Fi, LTE + 5G NR) at
12:30:47. So in this recurrence the modem firmware was responsive again by
12:30; the lost state was ModemManager's object, which it didn't recreate on
its own between 12:17 and 12:30.
