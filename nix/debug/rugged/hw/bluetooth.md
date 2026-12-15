# Bluetooth — Intel BE201 PCIe

**Status**: Intermittent. The controller initialized on 7.3.4 after repeated `btintel_pcie` probe failures on earlier boots; sustained reliability is unverified.

**Device**: Intel BE201 PCIe (`8086:a876`, subsystem `8086:000e`), driver `btintel_pcie`.

## 2026-11-29: boot on 7.3.4

After a reboot at 15:04 PST, kernel 7.3.4 bound `btintel_pcie` to
`0000:00:14.7`, loaded both Intel firmware stages and DDC parameters, and
reported Fseq success. BlueZ shows `hci0` powered on and discovering. The
prior boot on 7.2.9 had failed probe with `-62`. An actual device connection
and suspend/resume have not been tested. This single success does not prove
that the new probe reset fixed the intermittent failure; firmware also changed
(the new boot reports firmware build 62, timestamp 2026.33).

## 2026-11-29: kernel fix assessment

The 7.3.4 [probe reset change][reset] is a plausible match for the repeated
boot-time `-62` failures: it resets shared Bluetooth hardware before setting
up interrupts to clear stale state. The logs do not establish that stale state
caused this machine's missing alive interrupt. One successful 7.3.4 boot is
weak evidence of a fix because older kernels also sometimes initialized, and
Bluetooth firmware changed at the same time.

A later [power-management series][pm] fixes D-state handling, interrupt
acknowledgment, and sleep/hibernate transitions in the same driver. The
October hybrid-sleep reprobe failure is consistent with a recovery problem in
that area, but does not identify one of these bugs as its cause. The [7.3.4
source][source-734] still has the older suspend/hibernate handling; the
[7.3.6 release][release-736] includes all four fixes from the series. In
particular, its sleep-mode patch changes S3 and failed-hibernation recovery;
it does not demonstrate a fix for Rugged's specific failure.

As of this first 7.3.4 boot, a rough subjective estimate was **50%** that
Bluetooth would remain usable through one month of normal use, including
several reboots and sleep/wake cycles, without disappearing or requiring
intervention. A plausible uncertainty range for that estimate is 20–80%:
prior boots are not independent trials, peripheral use was not tested, and
one successful boot does not isolate the changed kernel from firmware. This is
a forecast, not a measured reliability rate. Test a real peripheral across
ordinary sleep and hybrid sleep; if failures recur, 7.3.6 or later is a
relevant candidate because it includes the sleep fixes.

[source-734]: https://github.com/gregkh/linux/blob/v7.3.4/drivers/bluetooth/btintel_pcie.c
[release-736]: https://lkml.indiana.edu/2611.2/22490.html

## 2026-11-29: reboot baseline

At baseline the running kernel was 7.2.9 (booted October 27); its probe failed with `-62`.
The PCI function was visible without a bound driver, BlueZ was running, and
`bluetoothctl show` reported no controller. The default boot entry was NixOS
system generation 242 with kernel 7.3.4; a one-time EFI override was not
observable from this environment.

The retained journal contains 28 boots from June 4 through November 29 with a
recognizable Bluetooth outcome: eight loaded firmware and 20 logged probe
failure. Both outcomes occurred on 7.0.11, 7.1.13, and 7.2.9. Most recently,
7.2.9 loaded firmware on October 20 but failed on October 21 and October 27.
Firmware loading establishes initialization, not successful pairing or audio.
The October 20 boot also recorded a reset and firmware reload on October 21
during recovery from hybrid suspend/hibernate; see the sleep history below.
These observations do not establish a single kernel regression or whether
cold power-off changes the outcome.

Linux 7.3.4 adds a [shared hardware reset during PCI probe][reset], before
interrupt setup, to clear stale device state. This is relevant to the failure
but has not been tested on this machine and does not establish its cause.
A later [power-management fix series][pm] addresses suspend/resume; its
presence in 7.3.4 has not been established.

### Sleep and resume history

The original June note reports that Bluetooth disappeared after several sleep
cycles, but that boot had already logged a probe failure at startup; it does not
establish that a working controller disappeared on resume.

On October 20, kernel 7.2.9 initialized Bluetooth and the system completed two
`s2idle` sleep cycles. On October 21, during recovery from hybrid
suspend/hibernate, the kernel reset the PCI function and logged `BT reprobe
failed for BDF:0000:00:14.7`. It then reloaded firmware and recreated `hci0`;
a userspace service briefly reported no adapter. The next boot, roughly half
an hour later, failed the initial probe with `-62`. This is evidence of a
sleep-related recovery problem, not proof that it caused the next boot failure
or that the restored adapter worked with a peripheral.

On the June 13 boot, Bluetooth initialized and the journal recorded 40 suspend
entries and exits without a matching kernel Bluetooth error. That shows the
system resumed, not that Bluetooth connections survived each cycle. Check a
real peripheral across repeated sleep cycles as well as subsequent boots.

Local journals inspected on November 29 reached back to May 25. Loki also has
Rugged journal messages (September Bluetooth records were retrieved), with a
configured 90-day retention; a broader October query disconnected, so cluster
coverage and completeness were not established.

On the next boot, record whether it was a reboot or cold power-off, then run:

```bash
uname -r
bluetoothctl list
journalctl -k -b --no-pager --grep='btintel_pcie|Bluetooth: hci0|0000:00:14.7'
```

If the controller appears, test an actual device and suspend/resume. One
successful boot is not proof of a fix given the intermittent history. Compare
several subsequent boots and capture any probe or resume errors.

[reset]: https://github.com/torvalds/linux/commit/1465494e8d07426fa41c0021530cccb2a1ac38fa
[pm]: https://lists.openwall.net/linux-kernel/2026/09/29/2107

## 2026-06-11 follow-up note

After several suspend/resume cycles, Bluetooth disappeared from userspace. This is
not a BlueZ or rfkill-level failure:

- `systemctl status bluetooth --no-pager`: `bluetooth.service` is active.
- `bluetoothctl list`: no controllers.
- `rfkill list`: only `0: phy0: Wireless LAN`; no Bluetooth rfkill entry.
- `lspci -nnk`: `00:14.7 Bluetooth [0d11]: Intel Corporation Device [8086:a876]`
  is still visible, but has no `Kernel driver in use`.
- `/sys/class/bluetooth` contains no `hci*` device.
- `/sys/bus/pci/devices/0000:00:14.7/uevent` reports
  `PCI_ID=8086:A876` and `MODALIAS=pci:v00008086d0000A876...`.
- Current boot (`7.0.11`) logged:
  `btintel_pcie 0000:00:14.7: probe with driver btintel_pcie failed with error -62`.
- Previous boot (`7.0.10`) did work: it logged `Bluetooth: hci0: Found device
firmware: intel/ibt-0190-0291-iml.sfi`, then
  `intel/ibt-0190-0291-pci.sfi`, then DDC load success.
- Firmware files are present under `/run/current-system/firmware/intel/`, so the
  current failure happens before firmware selection/download.
- The previous boot ended uncleanly (`last -x` shows the June 4 login ending in
  `crash` when the June 8 boot started), so a stuck device power state is still
  plausible.

Historical next-boot triage (superseded by the 2026-11-29 baseline above):

1. First check whether a true cold power-off restored Bluetooth on kernel
   `7.0.11`:

   ```bash
   uname -r
   bluetoothctl list
   rfkill list
   journalctl -k -b --no-pager --grep='btintel_pcie|Bluetooth: hci0|0000:00:14.7'
   ```

   If `hci0` returns after cold power-off, the likely cause was a wedged PCIe BT
   function/device power state across an unclean warm reboot.

2. If still broken on `7.0.11`, boot the previous working NixOS generation:
   `/nix/var/nix/profiles/system-148-link` (`linux-7.0.10`,
   `nixos-system-rugged-25.11.20260526.25f5383`). Re-run the commands above.

   If `7.0.10` works and `7.0.11` fails, treat this as a kernel regression and
   pin rugged away from `pkgs.linuxPackages_latest` until a fixed kernel lands.
   The latest-kernel selection currently comes from
   `nix/nixos/hosts/rugged/ipu7-camera.nix`.

3. If both kernels fail after a cold power-off, continue with the BIOS/MSI-X
   diagnostics below.

**What we know**:

- Error -62 is `ETIME` (not `ETIMEDOUT`/-110). In the driver source, this comes from
  `btintel_pcie_enable_bt()`: the driver sets `MAC_INIT` on the controller and waits
  3000ms for a GP0 "alive" MSI-X interrupt. That interrupt never fires.
- **The failure is pre-firmware.** The device never boots to ROM stage, so firmware
  name construction (from TLV data) never happens. The `ibt-*-pci.{sfi,ddc}` files
  on disk are not relevant to this failure.
- After probe failure: PCI device `enable=0`, `BusMaster-`, no driver bound.
- `rfkill list` shows only `phy0: Wireless LAN` — Bluetooth is not listed at all,
  meaning rfkill never gets a chance to register it (probe fails before that).
- Wi-Fi (`00:14.3`, same CNVi silicon) works fine. The BT function is independently
  gated.
- All known kernel fixes (6.13 recovery mechanism, handshake sync, DSBR) are present
  in 6.19. No new `btintel_pcie` patches in kernel 7.0.
- The driver has zero module parameters — no way to increase timeout without patching.
- No physical wireless kill switch on this tablet (confirmed via Dell documentation).
  The Pro Rugged 12 has programmable buttons (P1/P2/P3) but no hardware radio slider.

**Possible causes** (not yet confirmed):

1. **BIOS has Bluetooth disabled** — Dell Rugged BIOS has independent WLAN and
   Bluetooth toggles under the Connection/Wireless menu. If BT is disabled, the
   PCI function may be powered down and unable to fire the GP0 interrupt.
2. **MSI-X delivery failure** — the interrupt vector is allocated but the platform
   isn't routing it (ACPI/IOMMU issue).
3. **Device stuck in bad power state** — the BT function never completes power-on.
4. **Firmware on the device itself is bad** — the BT controller's onboard ROM is
   corrupt or incompatible (would require fwupd/Dell firmware update).

**Diagnostic steps** (in order):

1. **Check BIOS**: Reboot → hold Volume Down (or F2 with keyboard) → look under
   "Connection" or "Wireless" for an independent Bluetooth enable/disable toggle.
   Enable it if disabled.

2. **After BIOS check, re-probe the driver**:

   ```bash
   # Remove and rescan PCI device to re-trigger probe
   sudo sh -c 'echo 1 > /sys/bus/pci/devices/0000:00:14.7/remove'
   sudo sh -c 'echo 1 > /sys/bus/pci/rescan'
   dmesg | tail -20
   ```

3. **Check MSI-X state** (requires root):

   ```bash
   sudo lspci -vvv -s 00:14.7 | grep -A5 'MSI-X\|Capabilities'
   cat /proc/interrupts | grep btintel
   ```

   If interrupt count is 0 after a probe attempt, MSI-X is not being delivered.

4. **Enable dynamic debug** (if available) for verbose probe logging:

   ```bash
   sudo sh -c 'echo "module btintel_pcie +p" > /sys/kernel/debug/dynamic_debug/control'
   sudo sh -c 'echo "module btintel +p" > /sys/kernel/debug/dynamic_debug/control'
   # Then re-probe as above
   ```

5. **Check Dell firmware updates**:

   ```bash
   fwupdmgr get-devices | grep -A5 -i bluetooth
   fwupdmgr update
   ```

6. **If all else fails** — build kernel with increased timeout
   (`BTINTEL_DEFAULT_INTR_TIMEOUT_MS` in `drivers/bluetooth/btintel_pcie.h`,
   default 3000ms → try 15000ms) to rule out a slow-boot scenario. Or file
   upstream bug with full `lspci -vvv` output for the device.

**References**:

- [btintel_pcie.c probe flow](https://github.com/torvalds/linux/blob/v6.14/drivers/bluetooth/btintel_pcie.c) — `btintel_pcie_enable_bt()` is the failing function
- [Ubuntu Bug #2085485](https://bugs.launchpad.net/ubuntu/+source/linux/+bug/2085485)
- [Dell Pro Rugged 12 Service Manual — BIOS](https://www.dell.com/support/manuals/en-us/dell-pro-ra02260-rugged-tablet/dell-pro-ruggedtab-12_ra02260_sm_a00/entering-bios-setup-program)
