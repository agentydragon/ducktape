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

**Verified cellular IPv4 HTTPS on Telekom.de twice.** The QMI profile 4
(`h2g2`) trial took almost five minutes and restored profile 1. After the NixOS
change, all three MBIM contexts read `h2g2`; four more requests returned HTTP
200 over about 73 seconds. See [the attach-selector trial](#cellular-https-on-telekom)
and [first activation after the NixOS switch](#first-activation-after-the-nixos-switch).
Reliable reconnection, sustained service, system DNS on Fi alone, IPv6, cold
boot, and US home service remain untested.

Earlier tests timed out with attach profiles 1 and 4 on Telekom.de, Vodafone,
and O2. Both roaming MBIM contexts initially read `DUMMY`. The APN sent during
failed requests is unknown; do not repeat the rejected manual MBIM write.

### Baseline and interpretation

At the start, NetworkManager used data APN `h2g2`, allowed roaming, and left
the initial LTE attach APN to the modem. Provider lookup was off; Rugged's
20240407 provider database had no `h2g2` entry. ModemManager 1.24.2 reported
carrier configuration `T-mobile` revision `0A010503`, with initial bearer
`fast.t-mobile.com` and `ipv4v6`. [April US observations](../hw/foxflss_wwan.md#sim-identity-confirmed-2026-04-30)
recorded the same APN and successful home registration.

NetworkManager logged 36 failed Google Fi activations and one failed train
Wi-Fi activation from 04:00–05:18 PST. ModemManager timed out during registration (step 6 of 10);
Telekom.de, Vodafone.de, and O2 reported code 27 (`missing-or-unknown-apn`) on
some attempts. No cellular default route appeared. From 06:40:40–06:47:24,
there was one more code-27 report on Telekom and eight on O2; 16 activations
then timed out through 07:29 without an explicit code-27 report. At 07:28:48
the modem was enabled and idle, with no operator and 0% recent signal. At
07:00, an unprivileged ModemManager query also found it powered on; an
unprivileged MBIM query timed out, but two hours of logs had no matching
permission or proxy errors. The timeout cause is unknown. A registration timeout
alone does not identify an APN problem. On modem 6, Telekom reported code 27
twice at 08:07:27, Vodafone once at 08:09:20, and 1&1 (262-23) reported code
11 (`plmn-not-allowed`) twice at 08:17:22. Keep that network-selection
failure separate from APN rejections.

`mmcli` exposes the **home** MBIM attachment entry, not the roaming entry, so
its value cannot establish what the modem requested in Germany. The
[ModemManager getter](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-broadband-modem-mbim.c#L4311-L4326)
reads home; its [setter](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-broadband-modem-mbim.c#L4678-L4695)
also targets home. The [default update mask](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-broadband-modem-mbim.h#L64-L67)
updates both roaming entries. The configured initial APN therefore applies to
home as well as roaming; see [initial LTE attachment](#google-fi-initial-lte-attachment).

### Attachment contexts and profile inventory

At 08:12 and 08:14:58 PST, privileged MBIM queries returned these three
contexts. All had source `modem` and no authentication; the second query also
showed no compression or credentials.

| Context     | IP type   | Access string       |
| ----------- | --------- | ------------------- |
| Home        | `ipv4v6`  | `fast.t-mobile.com` |
| Partner     | `default` | `DUMMY`             |
| Non-partner | `default` | `DUMMY`             |

During automatic search, MBIM reported detached service and no current attach
APN. QMI over MBIM showed one current LTE attach profile (ID 1), no pending
list, and one enabled 3GPP profile (`fast.t-mobile.com`, roaming allowed). Its
live attach-parameters query returned `InformationUnavailable`. The modem
provisioned that data context for all roaming. Neither interface showed what
went over the air. NetworkManager's data APN `h2g2` is a separate setting.

At 08:20:33, a timer-protected MBIM request changed only the non-partner entry
to `h2g2` (`source=user`). The modem returned `Failure`; readback showed all
three original contexts unchanged. At 08:22:21 QMI still showed profile 1 as
default and current, with no pending selector. QMI allowed up to 56 attach
PDNs and reported automatic selection and roaming on any network. At 08:24:58
the attach list was unchanged but the profile inventory had grown from one to
four. The 08:28:53
read saw profiles 2 and 3 in both MBIM provisioned contexts and QMI inventory;
the separate attachment contexts still matched the table above. The rejected
request may have partially contributed, but the observations do not establish
what created the profiles.

| QMI ID | APN                 | APN type  | MBIM provisioned IP | Roaming            | Source     |
| -----: | ------------------- | --------- | ------------------- | ------------------ | ---------- |
|      1 | `fast.t-mobile.com` | `default` | `ipv4v6`            | `allow-all`        | `modem`    |
|      2 | `h2g2`              | `ia`      | `default`           | `allow-all`        | `operator` |
|      3 | `fast.t-mobile.com` | `ia`      | `default`           | `home-and-partner` | `modem`    |
|      4 | `h2g2`              | `ia`      | `ipv4v6`            | `allow-all`        | `modem`    |

All four were enabled, had PDP type `ipv4-or-ipv6`, and allowed roaming. None
of the added profiles was selected in the sampled QMI attach list. At 08:25:29,
O2 (262-03) reported registration denied, detached service, and code 27. The
modem logged 11 code-27 reports through 08:28:22, then returned to searching.
These samples did not test `h2g2` for initial attachment.

### Missing modem after a NixOS switch

At 08:36:03 PST, a NixOS switch stopped `polkit.service`; ModemManager shut
down cleanly and stayed inactive after polkit restarted. NetworkManager then
reported missing WWAN hardware although `/dev/wwan0mbim0` still existed. A
second switch at 12:19:39 stopped polkit while WWAN was connected; ModemManager
hit its 10-second stop timeout and again stayed inactive. The two generations
had the same ModemManager override and polkit package; only polkit's
`X-Restart-Triggers` changed with the system path.

The [WWAN module](../../../nixos/hosts/rugged/foxconn-wwan.nix) adds
ModemManager to `polkit.service.wants`, and the watchdog pulls ModemManager in
at startup. A switch that restarts polkit still interrupts an active bearer.
Afterward, check ModemManager and polkit state before treating missing WWAN as a
hardware fault; restart ModemManager if needed, then check [registration and
data](#activation-and-recovery). This outage happened after the earlier code-27
reports and does not explain them.

### Temporary QMI attach selector

ModemManager returned as index 0. The 08:45:59 read still showed profiles 1–4,
with only profile 1 in the current attach list. A timer-protected trial selected
existing profile 4 (`h2g2`) through the QMI WDS LTE attach-PDN-list operation.
The script checked the SIM, device, profiles, Wi-Fi route, and AC power; it
compared the MBIM contexts, QMI inventory/default, and current and pending
selectors separately.

At 08:46:11, profile 4 was current with nothing pending. At 08:46:46 MBIM
reported attachment on `h2g2`; ModemManager connected at 08:46:48 and both
interfaces reported Telekom.de roaming at 08:46:53. The active bearer changed
all four saved snapshots, so the script stopped before HTTPS. After selecting
profile 1 at 08:46:57, the bearer dropped; registration timed out at 08:47:54.

At 08:48:24, selecting profile 4 again changed the MBIM **home** entry to
`h2g2`/`ipv4v6`; both roaming entries remained `DUMMY`. During search, the QMI
default stayed 1. After two more registration timeouts, profile 1 was requested
at 08:51:30, but readback at 08:52:17 still showed current 4 and pending 1.
With Wi-Fi connected, WWAN was turned off for six seconds and back on. At
08:53:24 the recovery timer verified current 1, no pending selector, and all
four snapshots restored. A successful selector write can leave the old profile
active; verify current and pending lists plus all contexts after recovery.
Profile 4's effect on US service is untested.

### Manual Telekom selection

A temporary NetworkManager profile requested Telekom.de (`26201`) with the
saved `h2g2` data APN, IPv4, and MTU. Both profile 1 and profile 4 trials timed
out at registration after 60 seconds. MBIM samples showed manual selection of
262-01, deregistered and detached, with no network error. Neither trial reached
HTTPS. The first sample had RSRP −106 dBm, RSRQ −12 dB, and SNR 1.6 dB; no
comparable sample was captured on the second.

Recovery restored automatic selection, profile 1, no pending selector, all
four snapshots, the saved profile, and WWAN/device autoconnect. The request to
restore automatic selection used a D-Bus call without waiting for a reply, so
its exit status alone did not prove acceptance.

### Visible networks after recovery

A scan with WWAN disconnected (09:19:23–09:20:17 PST) listed Telekom.de
(262-01), Vodafone.de (262-02), and O2 (262-03); 1&1 (262-23) was forbidden,
matching code 11. The other available ID, 901-56, is specified for broadcast
use by [ETSI](https://www.etsi.org/deliver/etsi_ts/103700_103799/103720/01.02.01_60/ts_103720v010201p.pdf#page=32); leave it out of carrier trials.

All five scan entries showed `gprs`. The [ModemManager 1.24.2 decoder](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-modem-helpers-mbim.c#L374-L394)
passes a provider class to the [libmbim cellular-class decoder](https://github.com/linux-mobile-broadband/libmbim/blob/1.34.0/src/libmbim-glib/mbim-enums.h#L44-L124),
where bit 0 means 3GPP in one enum and GPRS in the other. The scan does not
establish that only 2G is available.

### Vodafone and O2 registration

A 09:30:23 PST QMI LTE-only scan found Telekom, Vodafone, and O2 available;
only Telekom was preferred and listed in the SIM's German operator preference
list. The forbidden list had no German network. The primary phone also had slow
Telekom data at that location; companion-SIM eligibility remains open.

Two temporary NetworkManager profiles tried Vodafone and O2 with `h2g2`. All
four attempts timed out. All 65 MBIM samples showed the requested manual
operator, deregistered and detached, without a network error. None reached
HTTPS, DNS, or MTU checks. Matching QMI radio samples were limited to 5G; the
16–17-second sampling could miss LTE.

| Operator | Attach profile | Timeout  | Matching network bands |
| -------- | -------------: | -------- | ---------------------- |
| Vodafone |              1 | 09:31:26 | NR n3, n28             |
| O2       |              1 | 09:32:31 | NR n28                 |
| Vodafone |              4 | 09:33:34 | NR n3                  |
| O2       |              4 | 09:34:37 | NR n78                 |

Recovery at 09:35:41 restored automatic selection, profile 1, no pending
selector, the four saved snapshots, temporary-profile removal, and WWAN/device
autoconnect.

### LTE-only registration

The first script exited before changing settings; NetworkManager kept retrying
for 80 seconds. The second paused WWAN autoconnect and armed a recovery timer.
At 10:01:22 PST, ModemManager and QMI NAS both reported LTE only. All three
attempts timed out; samples showed limited service, and no new rejection code
or HTTPS result. Disabling 5G did not restore service.

| Operator selection | Attach profile | Timeout  | Telekom LTE band 20 samples |
| ------------------ | -------------: | -------- | --------------------------: |
| Automatic          |              1 | 10:02:27 |                      1 of 7 |
| Telekom            |              1 | 10:03:31 |                      3 of 7 |
| Telekom            |              4 | 10:04:34 |                      1 of 7 |

During manual trials, the serving-system query also reported 901-56 in 10 of
14 samples while selection was Telekom. Network and band queries ran
sequentially, so the network may have changed between reads. At 10:05:41 the
script verified automatic selection, profile 1, no pending selector, all four
snapshots unchanged, temporary profiles gone, and autoconnect enabled.

### Automatic retries and APN backoff

From December 22 through 10:09 PST on December 25, ModemManager logged 136
code-27 reports on O2 CZ, 20 on Telekom.de, 34 on Vodafone.de, and 32 on O2
Germany. Reports may be duplicates. Only the brief profile-4 trial was observed
to reach roaming. On the home network, code 27 at 12:30:42 on December 21 was
followed by registration and attachment two seconds later, then a connection
at 12:30:47. A rejection alone does not predict retry outcome.

The [ModemManager 1.24.2 connection path](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-iface-modem-simple.c#L213-L218)
allows one 60-second registration attempt for a 3GPP-only modem;
[registration checks](https://github.com/linux-mobile-broadband/ModemManager/blob/1.24.2/src/mm-iface-modem-3gpp.c#L580-L598)
can repeat every three seconds. Host timings do not measure over-the-air request
intervals.

The read-only QMI batch left NetworkManager retrying. PDC listed 23 software
configurations with `T-mobile` (`0xA010503`) active; none was labelled Fi or
generic. The WDS supported-message query failed with `InvalidQmiCommand` (71).
A separate [Get PDN Throttle Info query](https://github.com/linux-mobile-broadband/libqmi/blob/1.38.0/data/qmi-service-wds.json#L2066-L2098)
worked through the MBIM proxy. It reports per-APN IPv4/IPv6 throttle flags and
remaining milliseconds; an empty list is distinct from a missing result or a
failed query.

All 23 ten-second queries from 10:16:29–10:20:09 returned empty lists. MBIM
remained automatic, searching, and detached. Of 23 LTE service samples, seven
were limited on Telekom, seven on 901-56, and nine had no service. The two
Telekom/band-3 samples read −108 dBm RSRP and −0.4/−0.2 dB SNR. Three
registration attempts timed out; no new rejection appeared. The last code 27
was on Telekom at 09:49:03, over 27 minutes earlier. These results found no
persistent PDN throttle but could miss a short timer or a restriction outside
WDS.

After four timeouts ending at 10:09:50, host requests paused until 10:14:50,
then four more timed out by 10:19:02 while autoconnect remained enabled. The
profile has `connection.autoconnect-retries=-1`, consistent with
[NetworkManager's default of four attempts](https://networkmanager.dev/docs/api/latest/settings-connection.html).
Account for these gaps in future timing comparisons.

### Cellular HTTPS on Telekom

At 10:26:09 PST, QMI showed profile 4 current and nothing pending. The
trial kept automatic operator selection and 4G/5G with 5G preferred, paused
device autoconnect, and used a temporary `h2g2` data profile with roaming,
MTU 1200, and IPv4. A recovery timer was armed.

- Four registration attempts timed out from 10:27:10–10:30:31. ModemManager
  reported code 15 (`no-cells-in-location-area`) without an operator ID; QMI
  sampled limited service on Vodafone (262-02), LTE band 20.
- At 10:30:48, ModemManager reported code 27 twice on Telekom. All 28 QMI PDN
  throttle queries were empty, including 10:30:49 and the query after success.
- At 10:30:53, the modem registered for roaming before another activation.
  The fifth activation started at 10:30:54 and connected within the same
  second.
- At 10:30:56, a proxy-free `curl -4` bound to `if!wwan0` received HTTP 200
  from `https://1.1.1.1/cdn-cgi/trace`; its source address matched the device.
  MBIM showed attachment on `h2g2`; QMI confirmed an over-the-air `h2g2`
  attachment with IPv4v6 support. The modem reported Telekom (262-01), LTE
  band 3, −97 dBm RSRP, −15 dB RSRQ, and 2.2 dB SNR.
- At 10:30:58, cleanup verified profile 1, no pending selector, four matching
  snapshots, automatic selection, original radio mode, removal of the
  temporary connection, and device autoconnect. ModemManager reported roaming
  to idle at 10:31:02.

This confirms IPv4 data service on the companion SIM during the trial. It used
a numeric address and does not establish DNS, IPv6, sustained service, or why
profile 4 attached successfully. Radio conditions and network selection may
also explain the change.

### Profile cleanup

At 10:50 PST, with WWAN disconnected and no bearer referencing profiles 2 or 3,
we removed both by ID after saving their settings. They had appeared after the
rejected MBIM write; the April NetworkManager `h2g2` data-APN setting did not
create them. After cleanup, QMI, MBIM, and ModemManager agreed that IDs 1 and 4
remained; profile 1 was default and current, with no pending selector. The
three attachment contexts still matched the baseline and autoconnect remained
enabled.

**Do not reuse those profile IDs as current inventory.** After the NixOS
configuration changed, ID 2 identified the active IPv4 `h2g2` initial-attach
profile. IDs 1 (`fast.t-mobile.com`, default) and 4 (`h2g2`, initial attach)
were also present. Always read live inventories and selectors before changing
or deleting a profile.

### First activation after the NixOS switch

After [PR #27836](https://github.com/agentydragon/ducktape/pull/27836),
NetworkManager loaded `h2g2` as both data and initial-attach APN. ModemManager
completed the initial bearer update and readback at 12:08:58 PST. The first
60-second registration attempt timed out; Telekom then reported code 27 twice
at 12:10:02. Five seconds later, Rugged registered for roaming and connected
on Telekom (262-01).

At 12:10:08, MBIM showed automatic selection and all three attachment contexts
(home, partner, and non-partner) set to `h2g2`, IPv4, source `user`, and no
authentication. QMI confirmed an over-the-air IPv4 attachment on `h2g2`; the
current attach list was `2, 2, 2`, with nothing pending.

With Wi-Fi preferred (metric 600; WWAN 1050), four numeric-address HTTPS
requests returned 200 over about 73 seconds, each sourced from `wwan0`. UDP
queries bound to WWAN received `example.com` A records from both Fi DNS
servers. With Wi-Fi up, `resolvectl status wwan0` had no active DNS scope, so
system DNS on Fi alone remains unverified.

### Next checks

Check sustained service, system DNS without Wi-Fi, reconnection after resume
and cold boot, and US home registration. If service fails, capture settings and
inventory before changing the profile:

1. Check Fi's [international service settings](https://support.google.com/fi/answer/6202294?hl=en)
   and suspension notices. Fi supports data-only SIMs on Flexible and Unlimited
   Premium in over 200 countries and regions ([plan details](https://support.google.com/fi/answer/6330195?hl=en-UM)).
   Its [data speed limit](https://support.google.com/fi/answer/15938262) can
   affect an established connection but does not explain a registration
   timeout by itself. Google's iPad instructions specify `h2g2` for both
   Cellular Data and LTE Setup.
2. During a retry, compare the three MBIM settings with QMI's
   `--wds-get-lte-attach-parameters`, `--wds-get-lte-attach-pdn-list`, and
   `--wds-get-profile-list=3gpp`. `--ms-query-lte-attach-info` (older alias
   `--ms-query-lte-attach-status`) may return an empty APN after deregistration.
   Keep credentials private.
3. Compare ModemManager's profile list, full QMI inventory, default profile,
   current and pending attach lists, and all MBIM contexts before and after a
   trial. Delete a profile only with authorization, evidence of ownership, and
   confirmation that it is unused; verify both interfaces afterward.
4. Keep Wi-Fi as the default. Even a backup cellular default route can trigger
   [Rugged's Nebula restart](../../../nixos/hosts/rugged/nebula-underlay-refresh.nix).
   The [MBIM specification](https://learn.microsoft.com/en-us/windows-hardware/drivers/network/mb-lte-attach-operations)
   requires all three entries together. `restore-factory` loads SIM defaults
   and cannot guarantee restoration of prior runtime state.

### Read the LTE attachment settings locally

On Rugged, query the MBIM proxy; internet access is not required. This filter
keeps the fields needed to compare contexts and omits credentials. Its output
is not enough for rollback.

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

During one minute of simultaneous pings, the train gateway lost 2/60 replies;
Google, Wyrm2 over Nebula, and mesh DNS each lost 14/60. The route watcher made
30 checks and requested no restarts. Nebula stopped at 04:56:35 and started at
04:56:49. At 05:09:45 Wi-Fi lost its default DNS route; Nebula logged network
unreachable, and Wi-Fi reconnected at 05:10:36. The cause is unknown.

For an existing Wyrm2 session, `mosh 10.42.0.20 -- tmux attach` avoids mesh DNS.
An isolated Mosh/tmux session caught up after a 10-second client pause; Wi-Fi
handoff remains untested.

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
