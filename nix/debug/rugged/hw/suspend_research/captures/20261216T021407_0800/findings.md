# MHI suspend failure recurs during modem reprobe

Read-only journal review on rugged on 2026-12-16; kernel `7.3.7`.
Tracking issue: [#11789](https://github.com/agentydragon/ducktape/issues/11789).

| Time (PST)  | Observation                                                                                                                                                                                 |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 02:14:07    | ModemManager disables the connected modem, reports low power, and drops its sleep inhibitor.                                                                                                |
| 02:14:08–24 | Suspend succeeds; the MHI probe records `ret=0 dev_wake=0 pending_pkts=0`. The system resumes at 02:14:24.                                                                                  |
| 02:14:26    | Six MBIM transaction timeout warnings; modem ports are reprobed.                                                                                                                            |
| 02:14:44–46 | ModemManager drops its inhibitor immediately. Suspend fails twice inside the same request: `ret=-16 dev_wake=0 pending_pkts=6`. ModemManager creates a new modem object after the failures. |
| 02:14:54–55 | A second request again drops the inhibitor immediately; both kernel attempts fail with `ret=-16 dev_wake=0 pending_pkts=3`.                                                                 |
| 02:15:01–21 | Further MBIM timeouts follow; a new modem object reaches `disabled` and is disposed.                                                                                                        |

For both requests the kernel reports `mhi-pci-generic 0000:71:00.0` failed
its suspend callback with `-16` (`EBUSY`); systemd reports the suspend failed.
At 02:16, `mmcli -L` reported no modem. There was no later suspend request in
the journal at the time of review, so whether a later attempt succeeds is
unknown. The first sleep's wake source was not established.

This repeats the [November 8 capture](../20261108T191127_0700/findings.md):
post-resume MBIM timeouts and a suspend during reprobe, with pending packets
and no held `dev_wake` reference. No low-power transition was logged before
either failed request. What queued the packets, and whether the timeouts or
inhibitor ordering caused the failure, remain open. The current logind
inhibitors contained no `sleep` block; the suspend requests reached the kernel.
