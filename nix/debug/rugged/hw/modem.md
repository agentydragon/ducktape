# 5G Modem — Foxconn DW5934e (SDX72)

**Goal**: Google Fi internet on the tablet.

**Configured behavior:** `rugged` enables [the WWAN module](../../../nixos/hosts/rugged/foxconn-wwan.nix),
which declares FCC unlock, RF calibration, a runtime-PM guard, and the Google
Fi NetworkManager profile. The profile uses APN `h2g2`, prefers Wi-Fi when it
is available, and currently requests IPv4 with MTU 1200; native Fi IPv6 and
the direct IPv4 path MTU remain under investigation in the [network notes](../network/README.md).

**Suspend/resume remains open.** The configured
`--test-low-power-suspend-resume` flag did not prevent failures during modem
reprobe. The December 16 and 21 captures show MBIM timeouts after resume and a
second suspend failing with MHI `-EBUSY` while packets were pending. The
December 21 recovery restarted ModemManager and restored connectivity without
a reboot or PCI reset. See the [December 16 capture](suspend_research/captures/20261216T021407_0800/findings.md),
[December 21 capture](suspend_research/captures/20261221T121628_0800/findings.md),
and [full investigation](suspend_research/README.md).

**Runtime-PM guard:** kernel autosuspend drove the modem into the broken MHI
M3 path in June 2026. The current module pins the PCI function's
`power/control=on` on add, bind, and change, then verifies it again when
`wwan0` appears. This is userspace mitigation; the driver-level `no_m3`
quirk remains an upstream option. See the [runtime-PM investigation](suspend_research/README.md).

**Google Fi QoS:** a single May 2, 2026 LTE probe suggested the cap had
lifted, but the result remains unconfirmed. See [TODOs](#todo) and
the [throughput record](foxflss_wwan.md).

**5G NR:** a May 2, 2026 probe at one location registered on 5G NR (`RSRP -100 dBm`,
`S/N +5.5 dB`, about 3.2 Mbps); LTE was nearly absent there. The NixOS profile
does not select a radio mode, so choosing a default remains open under
[TODOs](#todo).

## Where to find what

| Topic                                   | File                                           |
| --------------------------------------- | ---------------------------------------------- |
| Status and follow-ups                   | this file                                      |
| SIM inventory, slot and `lpac` commands | [eSIM reference](esim.md)                      |
| FCC unlock and modem recovery evidence  | [FoxFlss investigation](foxflss_wwan.md)       |
| Suspend/resume investigation            | [suspend research](suspend_research/README.md) |
| Wi-Fi/WWAN DNS, routing and MTU         | [network investigation](../network/README.md)  |

## Tools

`nix/debug/rugged/modem.sh` is the single entry point for diagnostics and
SIM operations: `status`, `diagnose [--kill-wifi]`, `slot <0|1>`,
`esim {status|wipe|activate}`, `unlock`, `try-5g`, `recover`. Run with
no args (or `--help`) for the full subcommand list.

`status` opens with an MHI / PCI section that identifies the SBL
firmware-wait wedge at first glance (mhi0 channels NONE, runtime_status
active, `/dev/wwan0*` empty), followed by a `foxflss-watchdog`
section that flags hot-spinning when MM has no modem to watch. The
final section shows a filtered kernel + MM event log anchored to the
last suspend/resume marker — that's where MHI-side errors land if
there are any to see.

## TODO

- **Re-verify the Google Fi QoS throttle is gone** — spot-check on
  2026-05-02 hit ~158 KB/s on the 1MB tele2 file, but a single
  measurement isn't conclusive. Run `nix/debug/rugged/modem.sh diagnose`,
  pull the full 10MB (`curl --interface wwan0
http://speedtest.tele2.net/10MB.zip`), and confirm the device is
  listed in the Fi app. If both pass, remove this item and the
  "Physical SIM throughput" section in `foxflss_wwan.md`. If throttle
  is back, the original fix is to bind IMEI `356398950074094` to the
  Fi account alongside ICCID `8901240270139815559` via data-only SIM
  activation at <https://fi.google.com>.
- **Try removing `foxflss-watchdog.service`** after ~1 month of zero
  fires. Verify with
  `journalctl -u foxflss-watchdog --since '30 days ago' | grep -c stuck`
  (should be 0 across boots, suspend/resume, and slot switches), then
  delete the systemd unit, `foxflss_watchdog.py`, and the
  `watchdogScript` let-binding in `foxconn-wwan.nix`. The watchdog was
  built before we found the dmidecode root cause and turned out never
  to have been the actual unlock path; it's defense-in-depth against
  MM giving up on a future transient FoxFlss failure (per upstream
  contract, MM doesn't retry the script after one failure).
- **Suspend/resume:** reproduce the December failure and recovery, then run
  the E1/E2/E3 matrix (especially E2—in-flight traffic). The open hypotheses
  and latest captures are in [suspend research](suspend_research/README.md).
- **Default RAT**: at the one location tested (2026-05-02) LTE coverage was
  essentially absent (RSRP -156 dBm); `modem.sh try-5g` registered on 5G NR
  (RSRP -100 dBm, S/N +5.5 dB, about 3.2 Mbps). This one-location result does
  not establish a default. The NixOS profile does not set a RAT, and RF
  calibration may reset mode selection; test elsewhere before adding policy.
- **Harden `modem.sh try-5g`** — the mode change forces the modem to
  re-register, which drops the GSM bearer for a few seconds; NM
  auto-reconnects but the script's `nmcli connection up "$GSM_CONN"
|| true` swallows transient failures and makes diagnosis confusing.
  Better: explicitly `nmcli connection down` before the switch, then
  `nmcli connection up` with retries and surface the result. Also
  consider downing the connection during the revert path so the trap
  output reflects what actually happened.
- **Replace FoxFlss with the libqmi FOX service.** The pinned libqmi 1.38.0
  has `qmicli --fox-set-fcc-authentication`; ModemManager 1.24.2 and the
  checked upstream tree still map vendor `105b` to SDX55 only (checked
  2026-12-30). Verify an SDX72 unlock path on Rugged before removing the
  FoxFlss package, data links, and dispatcher. Reassess the watchdog
  separately; its cleanup criteria are above and in [source comments](../../../nixos/hosts/rugged/foxconn-wwan.nix).
