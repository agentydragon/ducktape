# Rugged network connectivity investigations

This note keeps **observed** path failures separate from configuration changes.
Do not change a NetworkManager profile or disconnect a link merely to reproduce
an issue: record the baseline first, then make an explicitly approved,
reversible experiment.

The [mobile network capture script](rugged_mobile_net_diag.sh) writes its
local captures under `rugged-mobile-net-diag/` beside the script.

## Google Fi initial LTE attachment

The [Rugged NetworkManager profile](../../../nixos/hosts/rugged/foxconn-wwan.nix)
requests `h2g2` at two stages.
The [original configuration](https://github.com/agentydragon/ducktape/commit/27545d2c427)
set only the data APN. With the Fi data-only SIM, the modem reported
the T-Mobile carrier configuration and a manufacturer-provided
`fast.t-mobile.com` home attachment context. That combination worked
in the US in April.

| NetworkManager property      | Purpose                                                |
| ---------------------------- | ------------------------------------------------------ |
| `gsm.initial-eps-bearer-apn` | Request `h2g2` for LTE registration at home and abroad |
| `gsm.apn`                    | Use `h2g2` to establish the data connection            |

[NetworkManager](https://networkmanager.dev/docs/api/latest/settings-gsm.html)
[uses the APN even when the separate configure flag reads `no`](https://github.com/NetworkManager/NetworkManager/blob/1.58.1/src/core/devices/wwan/nm-modem-broadband.c#L669-L681).
[Fi's iPad instructions](https://support.google.com/fi/answer/6330195?hl=en)
also use `h2g2` for both settings. Rugged still needs its own US test.

### Evidence and limits

**Rugged registered automatically on Telekom.de after the NixOS switch.**
[The live check](#first-activation-after-the-nixos-switch) confirmed IPv4
attachment on `h2g2`, cellular HTTPS and direct queries to both Fi DNS
servers. The modem reused profile ID 2 for the active configuration.

During the earlier [Germany trials](https://github.com/agentydragon/ducktape/pull/27794),
selecting an existing `h2g2` attach profile through QMI led to two
registrations on Telekom.de. In the second successful trial, four attempts
timed out before the modem registered during a pause. QMI confirmed an
over-the-air attach on `h2g2`. An IPv4 HTTPS request bound to `wwan0`
returned 200 with a matching source address. The test restored the
original selector immediately afterward.

The Nix setting goes through ModemManager's MBIM implementation.
An earlier manual MBIM write changing only the non-partner APN failed,
and three additional profiles appeared afterward. We removed the two
unused entries and verified the remaining IDs 1 and 4 before switching.
The Nix configuration uses no IDs.

### Why restrict initial authentication

[NetworkManager 1.58.1](https://github.com/NetworkManager/NetworkManager/blob/1.58.1/src/core/devices/wwan/nm-modem-broadband.c#L696-L720)
allows six authentication methods by default, including no authentication.
[ModemManager 1.24.2](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-modem-helpers-mbim.c#L467-L503)
picks a single MBIM method, preferring CHAP. It then
[checks the readback](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-iface-modem-3gpp.c#L1255-L1270)
against the requested set. In an offline check using Rugged's libnm and
libmm-glib, the APN-only change produced mask 63. None of the four
possible MBIM methods matched it. Refusing the five credential-based
methods left only `none` (mask 1), which matched the modem's observed
authentication setting. These flags apply only to the initial bearer.

NetworkManager [derives the attach IP family](https://github.com/NetworkManager/NetworkManager/blob/1.58.1/src/core/devices/wwan/nm-modem.c#L484-L589)
from the connection. Rugged attached over IPv4 after the switch.
The earlier QMI trial used IPv4v6 for attachment and IPv4 for data.

### Activation and recovery

1. Keep Wi-Fi connected. Before switching, [read the attachment contexts](#read-the-lte-attachment-settings-locally)
   and save the QMI profile inventory, default, current and pending attach
   lists and MBIM provisioned contexts privately. Recheck them after the
   first activation, including on failure.
2. Check the loaded connection and the actual attachment separately.
   The following commands inspect the saved policy and query the modem
   while attached. The HTTPS probe bypasses proxies and DNS.

   ```bash
   nmcli -f gsm.apn,gsm.initial-eps-bearer-apn,gsm.initial-eps-bearer-configure connection show 'Google Fi'
   sudo qmicli -p --device-open-mbim -d /dev/wwan0mbim0 --wds-get-lte-attach-parameters
   curl -q -4 --noproxy '*' --interface 'if!wwan0' --max-time 10 -fsS -o /dev/null -w '%{http_code}\\n' https://1.1.1.1/cdn-cgi/trace
   ```

3. Check sustained data, DNS over WWAN and reconnection after resume.
   Repeat on the US home network before relying on automatic roaming.
4. If activation regresses service, revert the initial bearer settings
   and reload the previous connection. A NixOS rollback can leave changes
   in modem storage. Compare against the saved inventory before any
   further writes. Verify both the current and pending lists and all
   three attachment contexts. Avoid a factory reset or blind profile deletion.

## Google Fi registration failures while roaming in Germany (2026-12-25)

**Verified cellular IPv4 HTTPS on Telekom.de with attach profile 4
(`h2g2`) and automatic operator selection.** The [successful
trial](#cellular-https-on-telekom) took almost five minutes. It restored
profile 1 and the original settings immediately afterward. We have
yet to establish reliable reconnection or sustained service.

An [earlier trial](#temporary-qmi-attach-selector) also registered on
Telekom.de with profile 4. A repeat timed out. [Manual Telekom
selection](#manual-telekom-selection) and [Vodafone and O2](#vodafone-and-o2-registration)
timed out with both profiles. [LTE-only registration](#lte-only-registration)
also timed out. Before the switch both roaming contexts read `DUMMY`.
The APN sent during failed requests remains unknown. Avoid repeating
the rejected manual MBIM write.

### Evidence from Rugged

- Between 04:00 and 05:18 PST, NetworkManager logged 36 failed activations of
  Google Fi and one of the train Wi-Fi. ModemManager timed out at registration
  (step 6 of 10). Telekom.de, Vodafone.de and O2 reported rejection code 27
  (`missing-or-unknown-apn`) on some attempts. The IPv4 forwarding warning
  followed the modem timeout. No cellular default route appeared in our samples.
- From 06:40:40 to 06:47:24 PST, ModemManager logged one more code-27
  rejection on 262-01 and eight on 262-03. From 06:53 to 07:29 PST,
  16 more activations failed with registration timeouts. No explicit
  code-27 rejection appeared in that second window. At 07:28:48 the
  modem was enabled and idle with no operator and 0% recent signal.
  A timeout alone does not identify an APN problem.
- At the start of the investigation, the loaded NetworkManager connection
  set the data APN to `h2g2`, allowed roaming and left
  the initial LTE attachment APN to the modem. Provider lookup was off.
  Rugged's provider database (20240407) had no `h2g2` entry.
- ModemManager 1.24.2 reported carrier configuration `T-mobile` revision
  `0A010503` and initial bearer settings `fast.t-mobile.com` with `ipv4v6`.
  [Earlier US observations](../hw/foxflss_wwan.md#sim-identity-confirmed-2026-04-30)
  recorded the same APN and successful home registration.
- At 07:00 PST, an unprivileged ModemManager query found modem 5 enabled and
  powered on, with registration idle and recent signal quality 0%. The MBIM
  device node was root-owned with mode `0600`. An unprivileged proxied MBIM
  query timed out. Two hours of ModemManager logs showed no matching
  permission or proxy errors. The cause of the timeout is unknown.
- **Correction to the initial hypothesis.** The [MBIM implementation](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-broadband-modem-mbim.c#L4311-L4326)
  exposes the **home** entry through `mmcli`. That value cannot tell us what
  the modem requested in Germany. The [setter](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-broadband-modem-mbim.c#L4678-L4695)
  always targets home. The [default update mask](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-broadband-modem-mbim.h#L64-L67)
  also updates both roaming entries. The [initial APN setting](#google-fi-initial-lte-attachment)
  therefore applies to home service as well as roaming.

### What the modem reports after resume

On modem 6, Telekom.de returned code 27 twice at 08:07:27 PST and
Vodafone.de once at 08:09:20. Count reports, since two notifications at
the same time may describe one attempt. At 08:17:22 the modem also
reported code 11 (`plmn-not-allowed`) twice on 262-23 (1&1).
Keep this network selection failure separate from the APN rejections.

Privileged proxy queries at 08:12 and 08:14:58 returned the same three
default LTE attachment contexts. All three had source `modem` and no
authentication. The second query also confirmed no compression or
credentials in the attachment contexts.

| Roaming condition | IP type   | Access string       |
| ----------------- | --------- | ------------------- |
| Home              | `ipv4v6`  | `fast.t-mobile.com` |
| Partner           | `default` | `DUMMY`             |
| Non-partner       | `default` | `DUMMY`             |

The second read caught automatic registration searching. MBIM reported
detached packet service and no current attachment APN. The modem's
provisioned data context allowed all roaming on `fast.t-mobile.com`.
QMI over MBIM returned one current LTE attach profile ID (1), no
pending list and a single enabled 3GPP profile (1) with that same
APN and roaming allowed. The live QMI attach parameters query returned
`InformationUnavailable`. Neither interface revealed what went over
the air. NetworkManager's `h2g2` data APN is a separate setting.

### Rejected MBIM change and additional QMI profiles

At 08:20:33 PST a temporary trial checked the baseline above, armed a
five-minute restore timer and sent all three contexts in one MBIM
request. Only the non-partner entry differed (`h2g2`, source `user`).
The modem returned `Failure`. The cleanup path read all three original
entries back unchanged and disarmed the timer. It did not need to
send another write. This readback **only covers MBIM attachment contexts**.

At 08:22:21 QMI still reported default 3GPP profile 1, current LTE attach
list `1` and no pending list. It supported up to 56 attach PDNs. Automatic
network selection and roaming on any network were enabled. At 08:24:58
the attach list was unchanged, but the 3GPP inventory had grown from
one profile to four. Three new profiles had APN type `ia` (initial attach).
The 08:28:53 capture confirmed these additions in both the MBIM
**provisioned contexts** and QMI profile inventory. The separate MBIM
**attachment contexts** still matched the original table.

| QMI ID | APN                 | QMI APN type | MBIM provisioned IP | MBIM roaming       | MBIM source |
| -----: | ------------------- | ------------ | ------------------- | ------------------ | ----------- |
|      1 | `fast.t-mobile.com` | `default`    | `ipv4v6`            | `allow-all`        | `modem`     |
|      2 | `h2g2`              | `ia`         | `default`           | `allow-all`        | `operator`  |
|      3 | `fast.t-mobile.com` | `ia`         | `default`           | `home-and-partner` | `modem`     |
|      4 | `h2g2`              | `ia`         | `ipv4v6`            | `allow-all`        | `modem`     |

Rows follow the profile order and APNs in both inventories. QMI
reported all four enabled, with PDP type `ipv4-or-ipv6` and roaming
allowed. Treat the new profiles as a possible partial effect of the
rejected request. The observations do not establish which operation
created each profile. None of the three were selected in the sampled
QMI attach list at the time. [Later cleanup](#profile-cleanup)
removed profiles 2 and 3.

At 08:25:29, MBIM reported registration denied and packet service
detached on O2 (262-03) with `missing-or-unknown-apn`. ModemManager
logged 11 code-27 reports on that network during the 08:24:58–08:28:22
capture. Five-second samples showed registration returning to searching
by 08:25:56. QMI reported only profile 1 in the current list and no
pending list at roughly 30-second intervals. This capture did not test `h2g2` for initial attachment.

### Missing modem after a NixOS switch

At 08:36:03 PST, `switch-to-configuration switch` listed
`polkit.service` among the units to stop and start. ModemManager
was absent from both lists. Its live unit had `Requires=polkit.service`
and `Restart=on-abort`. At 08:36:04 ModemManager shut down cleanly
as polkit stopped. The switch succeeded and polkit came back.
ModemManager stayed inactive, with no failed unit. NetworkManager
reported missing WWAN hardware even though the MBIM device still existed.

Only `foxflss-watchdog.service` appeared in the live `WantedBy` field of
ModemManager. The [watchdog unit](../../../nixos/hosts/rugged/foxconn-wwan.nix)
pulls ModemManager in at startup. The [watchdog loop](../../../nixos/hosts/rugged/foxflss_watchdog.py)
restarts it for a stuck modem in low power. With no modem object the
loop just restarted `mmcli -w`, backing off to once per minute.

At 12:19:39 another switch stopped polkit after 9 minutes 32 seconds
of connected service on Telekom.de. ModemManager started disabling the
modem and hit its 10-second stop timeout. The switch started polkit at
12:19:55 and finished successfully. ModemManager stayed inactive again.
The first shutdown was clean, so the timeout cannot explain why the
service stayed down.

The second switch added Chrome Beta to the system path. The two
generations had identical ModemManager overrides and the same polkit
package. Only `X-Restart-Triggers` changed in the polkit override.
Those triggers contained the old and new system paths respectively.
An unrelated package change can therefore interrupt WWAN.

[Rugged's WWAN module](../../../nixos/hosts/rugged/foxconn-wwan.nix)
adds ModemManager to `polkit.service.wants`. Starting polkit then pulls
in ModemManager, whose upstream `After=polkit.service` orders startup.
This still interrupts active connections. After a switch that restarts
polkit, check `systemctl is-active polkit ModemManager`, then check
[registration and cellular data](#activation-and-recovery) separately.
If ModemManager was already down and the switch left polkit running,
the new dependency alone won't start it until polkit starts again.

Check `systemctl status ModemManager polkit` and `journalctl -u
nixos-rebuild-switch-to-configuration.service -u ModemManager` before
diagnosing a missing WWAN device as a hardware failure. After the switch
finishes, if the daemon should be running, start it with
`sudo systemctl start ModemManager.service`. Check `mmcli -L` for the new
index and reread the profile inventory. This outage occurred after
the registration rejections and cannot explain the earlier code 27.

### Temporary QMI attach selector

Starting ModemManager brought the modem back as index 0. The 08:45:59
read still showed all four profiles and only profile 1 in the current
attach list. No change to the NetworkManager connection was necessary.

The trial selected the existing profile 4 (`h2g2`) with the QMI WDS
LTE attach PDN list operation through the MBIM proxy. The test only
writes the selector. It checks for the same device, SIM, original
profiles, active Wi-Fi route and AC power. A separate five-minute
systemd timer can reselect profile 1 if the main process exits before
cleanup. It compares both MBIM tables, the QMI profile inventory and
the QMI default profile separately from current and pending selectors.

- 08:46:11 PST. QMI reported current 4, nothing pending. Only the MBIM
  attachment table differed from its initial snapshot.
- 08:46:46. MBIM reported attached on `h2g2`. ModemManager reached
  connected at 08:46:48. At 08:46:53 both interfaces reported roaming
  on Telekom.de (262-01).
- 08:46:54. All four snapshots differed with the bearer active. The
  inventory check stopped the test before the HTTPS probe. The bearer
  logged zero bytes transferred. Registration alone cannot establish
  usable internet access.
- 08:46:57. After reselecting 1, current was 1 with no pending list and
  all four snapshots matched the baseline. The cellular connection
  dropped. A registration attempt timed out at 08:47:54.

At 08:48:24 a repeat confirmed that selecting 4 changed the MBIM **home**
entry to `h2g2` with `ipv4v6`. Both roaming entries remained `DUMMY`.
While searching, the QMI default profile stayed at 1. This distinguishes
the attach selector from the default data profile and rules out treating
the change as specific to roaming.

Registration timed out at 08:49:07 and again at 08:51:12, after
requesting activation of the existing Google Fi connection. MBIM
reported searching and detached through 08:51:29. There was no
opportunity to send the interface-bound HTTPS request.

At 08:51:30 the modem accepted a request to restore profile 1. It
still reported **current 4, pending 1** at 08:52:17. The MBIM
attachment table still differed. With Wi-Fi connected, we turned
only WWAN off for six seconds and back on at 08:53:12. At 08:53:24
the independent timer verified **current 1, nothing pending** and
all four snapshots matched the originals. We did not edit the
NetworkManager profile or Nix configuration.

A successful selector write can leave the old profile active.
Read back both lists and verify the tables after recovery. Profile 4
changes the home entry. Its effect on US service remains untested.

### Manual Telekom selection

With Rugged stationary at the hotel, a temporary NetworkManager
connection requested only Telekom.de (`gsm.network-id=26201`). It
kept the saved profile's data APN (`h2g2`), IPv4 settings and MTU.
The initial LTE sample at 09:11:46 PST showed RSRP −106 dBm,
RSRQ −12 dB and SNR 1.6 dB. No comparable signal sample was
available during the second attempt.

| QMI attach profile      | Registration started | ModemManager timeout |
| ----------------------- | -------------------- | -------------------- |
| 1 (`fast.t-mobile.com`) | 09:11:46             | 09:12:46             |
| 4 (`h2g2`)              | 09:12:49             | 09:13:49             |

Both attempts reached step 6 of 10 (registration). Every MBIM
sample showed manual selection of 262-01, deregistered and detached,
with no reported network error. The provider ID here identifies the
requested network. Neither attempt reached the HTTPS check or produced
a fresh code-27 rejection. These timeouts cannot distinguish the APNs
or establish which one the network received.

At 09:13:51 the script selected profile 1 and requested automatic
registration. It exited with an error when the first readback window
expired. The request used a D-Bus call without waiting for a reply,
so its exit status cannot establish that ModemManager accepted it.
Autoconnect resumed at 09:14:18. At 09:17:50 the independent recovery
service verified automatic selection, current 1, no pending list and
exact matches for all four snapshots. The temporary connection was
gone and both WWAN and device autoconnect were enabled.

### Visible networks after recovery

With WWAN disconnected, `mmcli -m any --3gpp-scan --timeout=180`
ran from 09:19:23 to 09:20:17 PST. The modem reported Telekom.de
(262-01), Vodafone.de (262-02) and O2 (262-03) as available.
It listed 1&1 (262-23) as forbidden, consistent with the earlier
code 11. None of these results establishes that Fi will register.
The other available ID, 901-56, also appeared during a QMI search at
08:22. [ITU assigned it to ETSI](https://www.ituob.org/issues/1125-en/),
which [specifies it for broadcast use](https://www.etsi.org/deliver/etsi_ts/103700_103799/103720/01.02.01_60/ts_103720v010201p.pdf#page=32).
Leave it out of carrier trials.

All five entries showed `gprs`. The [ModemManager 1.24.2 scan decoder](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-modem-helpers-mbim.c#L374-L394)
passes the provider's cellular class to a data class decoder.
[libmbim 1.34.0](https://github.com/linux-mobile-broadband/libmbim/blob/1.34.0/src/libmbim-glib/mbim-enums.h#L44-L124)
uses bit 0 for 3GPP in the former and GPRS in the latter. The scan
therefore cannot establish that only 2G service is available.

### Vodafone and O2 registration

At 09:30:23 PST a QMI LTE-only scan found Telekom, Vodafone and O2
available for roaming. Only Telekom was preferred. It was also the
only German entry in the SIM operator preference list. The SIM
forbidden list contained no German network before or after the trials.
The modem reported the T-mobile carrier configuration (0A010503).
The primary phone had slow cellular data on Telekom in the same location.
That leaves the companion SIM's eligibility open.

The LTE restriction applied to the scan alone. Two temporary NetworkManager
profiles selected Vodafone and O2 with the same data APN (`h2g2`).
All four attempts timed out. All 65 MBIM samples showed manual selection
of the requested operator, deregistered and detached, with no network error.
No attempt reached the cellular HTTPS, DNS or MTU checks.

| Operator | QMI attach profile | ModemManager timeout | Bands in QMI samples matching the requested network |
| -------- | -----------------: | -------------------- | --------------------------------------------------- |
| Vodafone |                  1 | 09:31:26             | NR n3, n28                                          |
| O2       |                  1 | 09:32:31             | NR n28                                              |
| Vodafone |                  4 | 09:33:34             | NR n3                                               |
| O2       |                  4 | 09:34:37             | NR n78                                              |

These 13 matching samples all showed limited service on 5G and no
LTE service. The first sample of each attempt still showed a different
network. Sampling every 16–17 seconds could miss an LTE attempt.
These results leave both radio mode and the attach APN open.

At 09:35:41 recovery verified automatic selection, current profile 1,
nothing pending, all four snapshots unchanged, temporary profiles gone
and both WWAN and device autoconnect enabled.

### LTE-only registration

The first script exited before changing settings. NetworkManager kept
retrying Google Fi through the 80-second wait. The second armed a
recovery timer, paused WWAN autoconnect and waited for an idle modem.
At 10:01:22 PST both ModemManager and QMI NAS reported LTE only.

| Operator selection | Attach profile | ModemManager timeout | QMI samples on Telekom LTE band 20 |
| ------------------ | -------------: | -------------------- | ---------------------------------: |
| Automatic          |              1 | 10:02:27             |                             1 of 7 |
| Telekom            |              1 | 10:03:31             |                             3 of 7 |
| Telekom            |              4 | 10:04:34             |                             1 of 7 |

Telekom samples showed limited service. During the manual trials the
serving-system query also reported 901-56 in 10 of 14 samples, even
though the selected network was 262-01. The serving network and band
queries ran in sequence, so a change between reads is possible.
None of the three attempts produced a new rejection code or reached
the cellular HTTPS check. Disabling 5G alone did not restore service.
The timeouts leave the APN sent to the network unknown.

At 10:04:37 ModemManager reported 4G and 5G with 5G preferred and QMI
confirmed both technologies. Automatic registration timed out, but
at 10:05:41 the script verified automatic selection, profile 1,
no pending selector, all four snapshots unchanged, both temporary
profiles gone and WWAN and device autoconnect enabled.

### Automatic retries and APN backoff

A wider ModemManager journal search found 136 code-27 reports on
O2 CZ, 20 on Telekom.de, 34 on Vodafone.de and 32 on O2 Germany
from December 22 through 10:09 PST on December 25. The only observed
transition to roaming in that interval was the brief profile 4 trial.
The reports can include duplicates. Even on the home network,
ModemManager logged code 27 on December 21 at 12:30:42, then home
registration and packet attachment at 12:30:44 and a connection at
12:30:47. A rejection alone cannot predict the outcome of a retry.

The [ModemManager 1.24.2 connection path](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-iface-modem-simple.c#L213-L218)
gives a 3GPP-only modem one 60-second registration attempt.
[Registration checks](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-iface-modem-3gpp.c#L580-L598)
can repeat every three seconds. These host timings do not measure
the interval between requests over the air.

The read-only batch left NetworkManager retrying normally. QMI PDC
listed 23 software configurations and showed T-mobile active
(`0xA010503`). None was labeled Google Fi or generic. The WDS
supported-message inventory failed with `InvalidQmiCommand` (71).
The separate [Get PDN Throttle Info](https://github.com/linux-mobile-broadband/libqmi/blob/1.38.0/data/qmi-service-wds.json#L2066-L2098)
request (`0x006c`, network type 3GPP) worked through libqmi over the
MBIM proxy. It reports IPv4 and IPv6 throttle flags and remaining
milliseconds per APN. An empty list is distinct from a missing result
or a failed query.

Between 10:16:29 and 10:20:09 PST, all 23 ten-second samples returned
empty lists. MBIM showed automatic selection, searching and detached
throughout. The LTE service readings comprised seven limited on
Telekom, seven limited on 901-56 and nine with no service. Two
Telekom samples paired with band 3 read −108 dBm RSRP and −0.4 and
−0.2 dB SNR. The queries were sequential. Automatic selection,
4G/5G with 5G preferred and profile 1 with no pending change remained
in place.

Three registration attempts timed out during observation. The first
was already in progress. No new rejection arrived. The most recent
code 27 was on Telekom at 09:49:03, over 27 minutes before sampling.
There was no evidence of persistent per-APN throttling in these
responses. A short timer after a rejection or a restriction outside
WDS could still be missed.

The wider journal shows a separate pause in host requests. After four
timeouts ending at 10:09:50, registration resumed at 10:14:50, then
timed out four more times by 10:19:02. Autoconnect remained enabled.
The profile uses `connection.autoconnect-retries=-1`, consistent with
[NetworkManager's default of four attempts](https://networkmanager.dev/docs/api/latest/settings-connection.html).
Allow for these gaps when timing future comparisons.

### Cellular HTTPS on Telekom

At 10:26:09 PST, QMI confirmed current profile 4 with nothing pending.
The trial kept automatic operator selection and 4G/5G with 5G preferred.
It paused device autoconnect and used an in-memory NetworkManager
connection with data APN `h2g2`, roaming allowed, MTU 1200 and IPv4 only.
A separate timer protected recovery.

- Four registration attempts timed out between 10:27:10 and 10:30:31.
  ModemManager reported code 15 (`no-cells-in-location-area`) with
  no operator ID. QMI sampled limited regional service on 262-02
  with the corresponding rejection on LTE band 20.
- At 10:30:48, during the pause after the fourth timeout, ModemManager
  reported code 27 on Telekom.de twice at the same timestamp. All 28
  QMI PDN throttle queries returned empty lists, including the one at
  10:30:49 and the one after the successful request.
- At 10:30:53 the modem registered for roaming before another activation.
  The script started the fifth activation at 10:30:54 and ModemManager
  reported connected within the same second.
- At 10:30:56, `curl -4` bound to `if!wwan0` with proxies disabled
  received HTTP 200 from `https://1.1.1.1/cdn-cgi/trace`. The source
  address matched the interface. MBIM reported attachment on `h2g2`
  and QMI confirmed an over-the-air attach with `h2g2` and IPv4v6
  support. The modem reported Telekom.de (262-01), LTE band 3,
  −97 dBm RSRP, −15 dB RSRQ and 2.2 dB SNR.
- At 10:30:58 the script verified profile 1, no pending change,
  four matching snapshots, automatic selection, original radio mode,
  removal of the temporary connection and device autoconnect enabled.
  At 10:31:02 ModemManager reported roaming → idle.

This confirms data service on the companion SIM in Germany during
the trial. The request used a numeric address and tested IPv4 only.
It leaves DNS, IPv6 and connection stability open. The observations
cannot isolate the effect of the attach selector from changes in
radio conditions or network selection.

### Profile cleanup

At 10:50 PST, after the fourth registration timeout on profile 1,
NetworkManager reported WWAN disconnected. The modem was detached.
No bearer referenced profiles 2 or 3. Both had first appeared after
the rejected MBIM write. The [original April configuration](https://github.com/agentydragon/ducktape/commit/27545d2c427)
set the NetworkManager data APN to `h2g2`. It did not create these
numbered profiles.

After saving the settings, we deleted QMI 3GPP profile 3 at 10:50:24
and profile 2 at 10:50:26 by ID. QMI, MBIM and ModemManager agreed on
IDs 1, 2 and 4 after the first deletion and **1 and 4** after the second.
At 10:50:29 the remaining QMI settings and all three MBIM attachment
contexts still matched the original readings. The QMI default and
current attach selector were both 1 with no pending change. WWAN
autoconnect remained enabled.

### First activation after the NixOS switch

After [the Fi configuration change](https://github.com/agentydragon/ducktape/pull/27836),
NetworkManager loaded both APNs as `h2g2`. ModemManager completed the
initial bearer update and readback at 12:08:58 PST. The first registration
attempt timed out after 60 seconds. During the automatic retry, Telekom.de
reported code 27 twice at 12:10:02. Five seconds later Rugged registered
for roaming and connected on the same operator (262-01).

At 12:10:08 MBIM reported automatic selection and all three attachment
contexts (home, partner and non-partner) set to `h2g2`, IPv4, source
`user`, no authentication. QMI confirmed an over-the-air IPv4 attachment
on `h2g2`. Its current attach list was `2, 2, 2` with nothing pending.

**Do not repeat the earlier cleanup.** ID 2 now identifies the active
IPv4 `h2g2` initial attach profile. IDs 1 (`fast.t-mobile.com` default)
and 4 (`h2g2` initial attach) were still present, both IPv4v6. Always
check the live inventory and selectors before interpreting profile IDs.

Wi-Fi remained preferred (metric 600, WWAN 1050). Four HTTPS requests
to the numeric address in [the verification steps](#activation-and-recovery)
returned 200 over about 73 seconds. Each used the IPv4 address
of `wwan0`. UDP sockets bound to that device queried both Fi DNS servers
for `example.com` A records. Each returned two answers. With Wi-Fi up,
`resolvectl status wwan0` showed no active DNS scope. Direct queries
do not establish whether the system resolver will work on Fi alone.

### Next checks

Check sustained service, system DNS when Wi-Fi is unavailable, reconnection
after resume and a cold boot, and US home registration. If service fails
again, collect the following evidence before changing the working profile.

1. Check [Fi's international service settings](https://support.google.com/fi/answer/6202294?hl=en)
   for **Service outside the US** and the homepage for suspension
   notices. [Fi supports data-only SIMs](https://support.google.com/fi/answer/6330195?hl=en-UM)
   on Flexible and Unlimited Premium with coverage in over 200 countries
   and regions. A [data speed limit](https://support.google.com/fi/answer/15938262)
   can affect an established connection. It does not explain a registration
   timeout by itself. Google's iPad instructions specify `h2g2` for both Cellular
   Data and LTE Setup.
2. [Read the three settings and current status](#read-the-lte-attachment-settings-locally)
   during a retry. `--ms-query-lte-attach-info` (older alias
   `--ms-query-lte-attach-status`) can return an empty APN after
   deregistration. Compare with `qmicli -p --device-open-mbim -d /dev/wwan0mbim0`
   using `--wds-get-lte-attach-parameters`, `--wds-get-lte-attach-pdn-list`
   and `--wds-get-profile-list=3gpp` separately. Keep credentials private.
3. Compare `mmcli -m <index> --3gpp-profile-manager-list` with the
   full QMI profile list, default profile number, current and pending
   attach lists and all MBIM contexts before and after any trial.
   Remove a profile only with authorization, evidence of ownership and
   confirmation that it is unused. Recheck both interfaces afterward.
4. Keep Wi-Fi as the default. Even a backup cellular default route
   can trigger [Rugged's Nebula restart](../../../nixos/hosts/rugged/nebula-underlay-refresh.nix).
   The [MBIM specification](https://learn.microsoft.com/en-us/windows-hardware/drivers/network/mb-lte-attach-operations)
   requires all three entries together. `restore-factory` loads SIM
   defaults and cannot guarantee recovery of the previous runtime state.

### Read the LTE attachment settings locally

On Rugged, use the MBIM proxy alongside ModemManager. These queries
work without internet. The filter keeps the fields needed to compare
the three contexts and omits usernames and passwords. The filtered
output is insufficient for rollback.

```bash
sudo -v && (
  set -o pipefail
  for query in --ms-query-lte-attach-configuration --ms-query-lte-attach-info; do
    echo "$query"
    timeout 20s sudo -n mbimcli -p -d /dev/wwan0mbim0 "$query" |
      grep -E '^[[:space:]]*(Configuration [0-9]+|IP type|Roaming|Source|Access string|Compression|Auth protocol|Attach state|Network error):' ||
        echo "Query failed or returned no matching fields" >&2
  done
)
```

### Separate train connectivity problem

In a simultaneous minute of pings, the train gateway lost 2/60 replies.
Google, Wyrm2 over Nebula and the mesh DNS server each lost 14/60. The
route watcher made 30 checks and requested zero restarts in the window above.
Nebula did stop at 04:56:35 and start again at 04:56:49. The cause is unknown.
At 05:09:45 Wi-Fi lost its default DNS route, Nebula logged network unreachable,
and Wi-Fi reconnected at 05:10:36. The loss extended beyond the mesh.

For an existing Wyrm2 session, `mosh 10.42.0.20 -- tmux attach` avoids a mesh
DNS lookup. An isolated Mosh/tmux session caught up after a ten-second client
pause. Wi-Fi handoff remains untested.

## GitHub SSH delay with Wi-Fi and Google Fi connected (2026-07-13)

### Symptom

`git fetch`, `git push`, and `git ls-remote` sometimes pause for many seconds
before doing useful work. When it happens, Git is waiting for the SSH TCP
connection, not for hooks, pack transfer, or GitHub ref negotiation.

### Baseline: both links connected

| Item                          | Observed state                                            |
| ----------------------------- | --------------------------------------------------------- |
| Wi-Fi (`wlp0s20f3`)           | Default IPv4 and IPv6 route, metric 600                   |
| Google Fi (`wwan0`)           | IPv4 default route, metric 1050; IPv6 disabled            |
| Wi-Fi resolver                | `github.com` has A, but no AAAA record                    |
| Google Fi resolver            | Returns DNS64 AAAA `64:ff9b::8c52:7403` for `github.com`  |
| Normal address ordering       | The DNS64 IPv6 address comes before GitHub's IPv4 address |
| Route to `64:ff9b::8c52:7403` | Wi-Fi IPv6 default route, not WWAN                        |

The resulting path is therefore mixed: WWAN DNS supplies an IPv6/NAT64
answer, but the kernel sends its connection over Wi-Fi. That IPv6 path timed
out in the baseline.

`wwan0` is the IP network interface. `wwan0mbim0` is the modem's MBIM control
port, which is why ModemManager and NetworkManager output can mention both
names. Use `wwan0` when binding an IP connection to the cellular link.

DNS64 is an IPv6-to-IPv4 compatibility service, not evidence that Google Fi
lacks IPv4. The resolver receives a request for an AAAA record, looks up the
ordinary A record when the destination has no real AAAA record, and embeds that
IPv4 address in the `64:ff9b::/96` well-known NAT64 prefix. In this case,
`64:ff9b::8c52:7403` embeds `140.82.116.3`, a GitHub IPv4 address. A correctly
matched NAT64 gateway would translate packets sent to that IPv6 address back to
the embedded IPv4 destination. Google Fi's IPv4 address, default route, and A
record resolution were all present in the baseline. The failure is that this
host receives Fi's synthesized answer while selecting Wi-Fi's unrelated IPv6
egress, not an absence of IPv4 service.

### Controlled probes

All results below were collected on 2026-07-13 with both links up.

| Probe                                                    | Result                                  | Interpretation                                     |
| -------------------------------------------------------- | --------------------------------------- | -------------------------------------------------- |
| Wi-Fi-bound `ssh` to `github.com:22`                     | Authenticated in 0.91 s                 | Wi-Fi GitHub SSH is healthy                        |
| Wi-Fi-bound `ssh` to `ssh.github.com:443`                | Reached host-key verification in 0.33 s | GitHub's SSH-over-443 endpoint is healthy on Wi-Fi |
| Fi-bound HTTPS to `www.google.com/generate_204`          | HTTP 204 in 0.46 s                      | Fi IPv4 HTTPS works                                |
| Fi-bound HTTPS to `github.com`                           | HTTP 200 in 0.84 s                      | Fi IPv4 HTTPS works                                |
| Fi-bound `ssh` to `github.com:22`                        | TCP connection timed out after 7 s      | Current Fi path cannot reach normal GitHub SSH     |
| Fi-bound `ssh` to `ssh.github.com:443`                   | TCP connection timed out after 7 s      | GitHub SSH-over-443 also fails over Fi             |
| Fi-bound Cloudflare DNS-over-HTTPS query for GitHub AAAA | Valid NODATA response (no AAAA answer)  | A public resolver avoids Fi's synthetic AAAA       |
| `nc -6 -z -w 7 64:ff9b::8c52:7403 {22,443}` via Wi-Fi    | Timed out                               | The selected IPv6/NAT64 path is unusable           |

This distinguishes two problems that can look alike:

1. Google Fi IPv4 supports ordinary HTTPS, but its current path to both
   GitHub SSH endpoints times out. This is independent of the DNS64 issue.
2. When both links are active, Google Fi's DNS64 answer can make applications
   prefer an IPv6 address that is actually routed through Wi-Fi and also fails.

The second problem explains intermittent Git SSH setup delays while Wi-Fi is
the preferred route: connection attempts can wait for the bad IPv6 path before
falling back to Wi-Fi IPv4. It does **not** show that WWAN carries that failed
IPv6 traffic.

### Reproduction commands (read-only)

Use the current link names and source addresses from `ip addr`; they may change
after reconnecting. `-b <source-address>` alone does **not** isolate egress in
this host's route table: while Wi-Fi has the better default route, a socket
bound to Fi's source address is still sent to the Wi-Fi gateway. Bind the
network interface instead.

```bash
# Compare each resolver without using resolved's cache.
resolvectl --cache=no -i wlp0s20f3 -6 -t AAAA query github.com
resolvectl --cache=no -i wwan0 -6 -t AAAA query github.com

# Show the addresses normal applications will try and the selected route.
getent ahosts github.com
ip -6 route get 64:ff9b::8c52:7403

# Device-bound probes isolate egress correctly.
curl -4 --interface if!wwan0 -I https://www.google.com/generate_204
ssh -4 -o BindInterface=wwan0 -o BatchMode=yes -o ConnectTimeout=7 \
  -T git@github.com
```

For a privileged, packet-level check of the two Fi-bound SSH attempts without
altering any network state, run:

```bash
bash nix/debug/rugged/network/fi-network-diagnose.sh
```

It prompts for `sudo` only to capture TCP headers for the two GitHub endpoints.
The capture distinguishes a local failure from SYN packets that leave rugged
without a reply.

### Deployed DNS stopgap (2026-07-13)

The selected mitigation is an explicit higher `ipv4.dns-priority = 200` on the
declarative Google Fi profile. NetworkManager's `dns=systemd-resolved`
integration uses that priority to select between equal `~.` DNS routing domains;
the lower numerical priority wins. This leaves the existing IPv4 route metrics
unchanged: Wi-Fi DNS wins when Wi-Fi is connected, and WWAN DNS remains usable
when it is the only active link. It must take effect through the NixOS profile,
not an imperative `nmcli` edit.

Post-activation, with both links connected, the active profile and actual
GitHub path were verified as follows:

| Check                                                                   | Observed result                                                                        |
| ----------------------------------------------------------------------- | -------------------------------------------------------------------------------------- |
| `nmcli -g ipv4.dns-priority connection show 'Google Fi'`                | `200`                                                                                  |
| `resolvectl --cache=no query github.com`                                | Wi-Fi link, GitHub IPv4 A record only                                                  |
| `getent ahosts github.com`                                              | No `64:ff9b::/96` synthetic IPv6 address                                               |
| `git ls-remote --symref origin HEAD`                                    | Completed in 1.53 s                                                                    |
| Five fresh SSH handshakes with multiplexing and authentication disabled | Reached GitHub in 0.49–0.63 s each; expected `Permission denied (publickey)` afterward |

The last row deliberately does not use an existing SSH control socket or an
SSH key. It proves a fresh TCP and SSH handshake completed quickly; the auth
failure is expected. This validates the fix for the recurring **Wi-Fi + Fi**
Git setup delay.

Do not treat a successful NixOS rebuild alone as proof that this setting is
live. A switch from a source tree that lacked this declaration left the active
profile at priority `0`. Always check the first command in the table after
activation.

### What this stopgap does not fix

This is intentionally not the full Google Fi solution.

1. **Fi-only Git SSH is still broken.** Direct, device-bound Fi IPv4 HTTPS to
   GitHub works, but Fi-bound SSH to both `github.com:22` and
   `ssh.github.com:443` timed out. The latter means merely moving SSH to port
   443 does not currently provide a Fi fallback.
2. **Native Fi IPv6 and NAT64 are still untested.** The active profile requests
   IPv4 only. The priority rule prevents Fi DNS64 from contaminating Wi-Fi; it
   does not establish that Fi's own DNS64 answer has a working Fi NAT64 egress
   path.
3. **This is a static preference, not health-aware DNS failover.** Test an
   associated-but-unusable Wi-Fi network (bad upstream, captive portal, or dead
   resolver) before assuming resolved will move queries to Fi at the desired
   point.
4. **Git-over-HTTPS has not been validated as a Fi-only Git fallback.** The
   GitHub web HTTPS probe succeeds, but a real Git HTTPS authentication and
   transfer path is a separate test.
5. **It does not change the Cilium/Nebula cellular MTU issue** described below.

Using a public resolver is still a possible complement: a Fi-bound Cloudflare
DNS-over-HTTPS query to `1.1.1.1` returned valid NODATA for GitHub's AAAA
record rather than Fi's synthetic answer. That alone cannot repair the
Fi-bound SSH timeout, and it has not been tested as a plain-DNS or failover
policy.

### Full solution work

A complete fix should make ordinary Git operations reliable while **Fi is the
only usable uplink**, not merely avoid Fi while Wi-Fi is present. Do these
experiments before choosing a permanent transport or DNS policy:

1. Run `bash nix/debug/rugged/network/fi-network-diagnose.sh` and preserve the filtered
   `tcpdump` output for both GitHub SSH endpoints. Repeated outbound SYNs with
   no SYN-ACK locate the current failure beyond rugged's TCP stack; a reply
   changes the next diagnostic layer. Do not use only `ssh -b <Fi address>`:
   it does not bind egress to Fi on this route table.
2. Run `bash nix/debug/rugged/network/fi-ipv4-mtu-probe.sh` to remeasure the direct Fi IPv4
   path with the temporary runtime MTU lift. This tells us whether the 1200
   cap is still necessary for direct traffic or only conservative protection.
3. Create a temporary, reversible IPv4v6 Fi profile and test its address,
   default route, minimum 1280-byte behavior, DNS64, and NAT64 access to an
   IPv4-only destination. This determines whether native Fi IPv6 can be
   enabled safely; it must not be inferred from the IPv4 probe.
4. Test the real Git HTTPS path over Fi if an HTTPS remote is to be considered
   as a fallback. Do not claim that a successful browser-style `curl` proves
   Git authentication, credential handling, or large transfers.
5. Decide and test the failure policy for connected-but-bad Wi-Fi. Static DNS
   priority may be the right default, but it is not a substitute for an
   explicit connectivity/failover design.

After the direct Fi SSH capture, either fix a local routing/firewall issue or
escalate evidence of the carrier/upstream failure. Until then, `dns-priority`
is a targeted workaround for the mixed-link stall, not a resolution of Fi
connectivity.

To re-verify the deployed stopgap with both links connected:

```bash
nmcli -g ipv4.dns-priority connection show 'Google Fi'
resolvectl --cache=no query github.com
getent ahosts github.com
git ls-remote origin
```

There should be no Fi-synthesized `64:ff9b::/96` address in the normal GitHub
answer, and the SSH connection should begin on Wi-Fi IPv4 without waiting for
the unrelated IPv6 path.

### Native Google Fi IPv6: unresolved, not disproven

The modem's initial bearer advertises `ipv4v6`, but the active bearer is
currently `ipv4` because the NixOS profile requests that explicitly. The
historical ~1256-byte ceiling was obtained with **IPv4** DF-ping probes. It
justifies the current IPv4 MTU 1200 workaround, but does **not** prove the
native Fi IPv6 path has the same ceiling.

That distinction matters: IPv6 requires every link to carry packets of at
least 1280 bytes, or to provide fragmentation/reassembly below IPv6. If Fi's
native IPv6 path truly could not do that, it would be a carrier or tunnel
misconfiguration that should affect ordinary devices too. A normal cellular
implementation can hide a smaller radio/tunnel payload below IPv6; Windows
devices need not experience the same failure merely because this host's IPv4
DF probe found a smaller path.

The current workaround was therefore conservative, not a conclusive native
IPv6 diagnosis. Before changing it, run a controlled, reversible test with
Wi-Fi kept up:

1. Revalidate the present IPv4 DF-ping ceiling after temporarily lifting only
   the runtime `wwan0` MTU, then restore 1200.
2. Activate a temporary IPv4v6 Fi profile and record its IPv6 address, default
   route, DNS64/NAT64 route, and 1280-byte packet behavior.
3. Restore the declared IPv4-only profile regardless of result.

Only that test can distinguish a current Fi/carrier defect from an obsolete or
overbroad local workaround. Do not claim that native Fi IPv6 is broken until
then.

### Nebula and Cilium: a separate, real cellular MTU problem

Rugged is a Kubernetes worker. Its cluster traffic is not direct Internet
traffic: pod packets use Cilium VXLAN, then the Nebula `nebula1` TUN, before
the encrypted Nebula UDP packet uses the current physical underlay. The live
routes make the boundary explicit:

| Path                       | Live route/MTU          | Relevance                     |
| -------------------------- | ----------------------- | ----------------------------- |
| Public Internet            | Wi-Fi/Fi default routes | Direct GitHub and DNS traffic |
| Nebula mesh `10.42.0.0/16` | `nebula1`, MTU 1420     | Cluster node traffic          |
| Pod CIDRs `10.244.0.0/16`  | Cilium routes, MTU 1370 | Pod and ClusterIP traffic     |

There is no overlay default route, and an explicitly `wwan0`-bound probe does
not traverse Nebula or Cilium. Thus the overlay cannot explain the direct
GitHub DNS64 selection or its Fi-bound SSH timeout.

It **can** explain large-packet failures to the cluster on cellular. On
2026-06-02, `tofu apply` from Rugged completed its resource changes but stalled
while writing a roughly 1.3 MB state to the in-cluster PostgreSQL pod; after
10–20 minutes TCP timed out and left the workspace lock row behind. During the
stall, `ss -tnpie` showed 64% retransmissions, an 84.7-second retransmit
timeout, 13 KiB unsent, and nearly 10 minutes waiting for ACKs. Linux's default
`tcp_retries2` can keep that socket alive for roughly 13–30 minutes.
Because state persistence also clears the lock row, a failed final write leaves
the workspace appearing locked. A `refresh-only` run that says "No changes" is
not proof of persisted state if the backend write failed.

The incident-era DF-ping ladder from Rugged to PostgreSQL pod `10.244.7.89`
used `ping -M do -s <payload-bytes>` while the pod route traversed Cilium VXLAN
and Nebula. The `-s` value is ICMP payload, excluding the 28-byte IPv4/ICMP
headers; VXLAN and Nebula add further encapsulation:

| Underlay and path                                  | ICMP payload           | Result           |
| -------------------------------------------------- | ---------------------- | ---------------- |
| Google Fi; Cilium-over-Nebula to pod `10.244.7.89` | 1200 bytes             | Passed           |
| Google Fi; same path                               | 1300 bytes             | 100% silent drop |
| Google Fi; same path                               | 1350, 1400, 1450 bytes | 100% silent drop |
| Home Wi-Fi; same pod path                          | 1300 bytes             | Passed           |

The apply completed after switching to Wi-Fi. These June observations cover
only the Cilium-over-Nebula path to that pod over the tested Fi connection;
they are not a direct-Fi PMTU or native-IPv6 measurement. The later Fi-only
Nebula remeasurement below is separate. The cluster's authoritative MTU model
is <../../../../cluster/docs/network.md>.

#### Fi-only Nebula remeasurement and mitigation (2026-07-13)

With Wi-Fi disabled, `wwan0` was the sole default route at MTU 1200 while
`nebula1` remained MTU 1420. Small mesh pings, mesh DNS, node TCP endpoints, and
a 6 MiB ClusterIP metrics response all worked. Full 1420-byte inner DF pings
also delivered 20/20 packets, but only because Linux fragmented each encrypted
outer IPv4 packet: the measured no-fragment inner ceiling was 1140 bytes, and
ten full-size pings added 22 outer fragments with no fragment failures. This
was not a blanket Nebula outage at measurement time; it was a fragile
dependency on Fi carrying outer fragments.

The reversible route probe then produced the expected kernel route (`mtu 1100
advmss 1060`) without changing the device. The ordinary-route phase had one of
three Wyrm2 node-exporter connections time out at three seconds; all three
route-MTU attempts and all three post-removal attempts completed. The 6.24 MiB
ClusterIP response completed in every phase, including in 1.61 seconds with the
route override. An inner 1100-byte DF ping passed 2/2, while an 1108-byte packet
was rejected locally with `Message too long`. Fragment counters increase when
Cilium VXLAN is deliberately split before Nebula, so counter volume alone is
not a success metric; the live post-activation capture must confirm that the
resulting encrypted Fi packets fit the outer MTU.

The mesh roster now declares `destination_mtu: 1100` for Rugged. Consumers turn
that single policy into symmetric exact kernel routes: Rugged uses `mtu 1100
advmss 1060` toward every peer, while each other managed Linux peer uses 1100
only for `10.42.0.30/32`. A direct Nebula packet involving Rugged is then at
most 1160 bytes on the outer IPv4 wire; a relayed packet is at most 1192 bytes,
fitting `wwan0`'s 1200 MTU. Routes between all other managed Linux nodes remain
at 1420; Pixel6 deliberately uses the global 1100 fallback for all of its mesh
traffic because Android exposes only one VPN-interface MTU.

For bulk IPv4 TCP, this changes wire efficiency by only about 2–3%, not 20–30%.
It does create roughly 30% more packets and Nebula crypto operations, so a
packet-rate- or CPU-bound transfer can lose more throughput than the byte
overhead alone suggests. The permanent conservative policy is acceptable for
one roaming node and avoids distributed signaling whenever Rugged changes
uplinks.

These routes are installed in Nebula's systemd `ExecStartPost`, not encoded as
Nebula `tun.routes`. Nebula 1.10.3 has an upstream Linux TUN initialization bug
that can otherwise lower the actual TUN device to the last smaller route MTU,
breaking the 1420-byte Cilium contract. The bug is visible in
[`overlay/tun_linux.go`](https://github.com/slackhq/nebula/blob/f573e8a26695278f9d71587390fbfe0d0933aa21/overlay/tun_linux.go#L185-L200)
and remains present upstream as of this investigation.

The symmetric routes size Rugged-originated traffic and remote-originated UDP,
ICMP, and Cilium VXLAN before Nebula encryption. Ordinary TCP also negotiates
the 1060-byte advertised MSS. Mobile Nebula cannot install Linux-style
per-destination MTUs, so its generated import uses 1100 as the phone's global
TUN MTU. Run `nix/debug/rugged/network/nebula-fi-mtu-probe.sh` on the Fi-only path to compare
repeated baseline, route-MTU, and restored phases, including a real ClusterIP
transfer and fragmentation counters. `nix/debug/rugged/network/nebula-fi-mtu-verify.sh`
checks the deployed route policy on the same path without changing routes or
interfaces (`sudo` is used only for `tcpdump`).

#### Live activation result

The Rugged NixOS generation was switched to this policy on 2026-07-13. The
live `nebula1` device stayed at MTU 1420, and systemd installed nine exact peer
routes with `mtu 1100 advmss 1060`. Both the Wi-Fi control run and the Fi-only
run passed 1100-byte inner DF pings, mesh DNS, a node HTTP endpoint, and a
6,263,649-byte ClusterIP response. The Fi-only response completed in 3.05
seconds.

The decisive `wwan0` capture contained 277 outbound Nebula packets. Full-size
direct packets were 1160 bytes and full-size relayed packets were 1192 bytes;
the maximum was 1192 on the 1200-byte underlay. Every captured packet had DF
set, with zero nonzero fragment offsets and zero more-fragments flags. Rugged's
outbound Nebula traffic therefore no longer relies on IPv4 fragmentation.

This activation covers Rugged's half of the symmetric policy. The repository
also renders the reciprocal `10.42.0.30/32` route for NixOS peers, Talos nodes,
and Atlas, plus a global 1100 fallback in the generated Pixel6 import. Those
peer configurations must be deployed before claiming that all
remote-originated UDP, ICMP, and Cilium traffic toward Rugged avoids outer
fragmentation. TCP is largely protected already by the 1060-byte MSS that
Rugged advertises, and the live inbound transfers succeeded, but that is not a
substitute for completing the peer rollout and re-importing the phone config.

Nebula's DNS configuration is also intentionally split: only
`*.nebula.allegedly.works` queries go to lighthouse DNS; it has no role in
resolving public names such as `github.com`.

### Related, but separate: cellular MTU

The profile currently applies an IPv4 MTU of 1200 after historical PMTU/PMTUD
reports. The preserved decisive failure involved Cilium-over-Nebula traffic,
so direct Fi IPv4 still needs the dedicated probe above. Either result is
separate from the DNS64/Wi-Fi IPv6 path failure.
