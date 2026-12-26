# Desk wiring

[Schematic](wiring_schematic.svg) · [Graphviz source](wiring_schematic.dot)
· [Dated tests](debug/build_log.md) · [USB recovery](#usb-passthrough-recovery)

| Use                 | FV43U input and hub uplink     | Switch                                    |
| ------------------- | ------------------------------ | ----------------------------------------- |
| Atlas or laptop     | USB-C for video, audio and USB | Sabrent SB-TB4K button selects host       |
| wyrm2 local `seat0` | DP 1.4 and USB-B               | FV43U dual-KVM button switches both paths |

The Shura and C920 follow the monitor hub. The underdesk hub stays on
the Sabrent. Only its active host charges. Use the laptop's AC adapter
to keep charging while Atlas is selected ([test and vendor notes](debug/build_log.md#2026-07-01--one-button-switching)).

## Cable map

PC1/PC2 and downstream port numbers follow the drawing. Verify the
physical labels before marking. Any downstream TB4 port can feed USB-C
video. The Sabrent has no dedicated DP output.

| From → to                                | Cable and route                                                                                                           |
| ---------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| Atlas top motherboard TB4 → Sabrent PC1  | ~2 ft USB-C, tag “4”, possibly bundled. [Top-port test](debug/build_log.md#2026-07-01--reboot-and-greeter-identification) |
| Laptop (Rugged) → PC2                    | USB 3.2 Gen 2×2, 20 Gb/s, 8K USB-C via right-drawer grommet. Worn end at laptop. Intermittent on monitor leg              |
| Sabrent TB4 A → FV43U USB-C              | Silkland 40 Gb/s, 200 W USB-C via back-right grommet                                                                      |
| Sabrent USB-A 1 → underdesk hub          | Direct to left underside                                                                                                  |
| FV43U upper USB-A → TEX Shura            | Untagged A→C via back-right grommet, under desk to keyboard slot                                                          |
| FV43U lower USB-A → Logitech C920 HD Pro | Direct to camera atop monitor                                                                                             |
| wyrm2 display GPU → FV43U DP             | Ivanky 8K DP male-male                                                                                                    |
| FV43U USB-B → Atlas rear USB-A           | A→B cable, bus 3 port 2. [Repin both devices if the cable moves](#usb-passthrough-recovery)                               |

**Spare ports.** Sabrent TB4 B/C and USB-A 2–4, both monitor HDMI inputs.

**Spare cables.** One DP male-male from the removed motherboard loopback,
one passive Ivanky DP ↔ USB-C, one USB-A extension and two A→C cables
(one tagged green “keyboard”). For an Atlas network outage, the
shielded Ethernet spare is only ~1 ft. USB Wi-Fi adapter model unknown.

**Fallback if the combined monitor link fails.** Sabrent TB4 → FV43U DP
via the Ivanky adapter, Sabrent USB-A → FV43U USB-B via the A→B cable.
This displaces both wyrm2 links. Keyboard and camera stay on the monitor.

## Hardware

- **SB-TB4K** (`2eb9:0123`, SSI TBT4 KVM HUB). Two host ports, three
  downstream TB4 (40 Gb/s, 60 W PD), four USB-A 3.2 Gen 2 (10 Gb/s, 5 V / 2.4 A).
- **AORUS FV43U** (43″ 4K@144). DP 1.4, two HDMI 2.1 (24 Gb/s), USB-C
  with DP Alt Mode, hub and PD, 3.5 mm headphone and line outputs.
  Realtek RTS5411 hub, two USB-A downstream ports.
- **Atlas** (Proxmox). iGPU → top TB4 → KVM for console and SPICE.
  Both RTX 5090s pass through via VFIO to wyrm2 VM 110.

| Atlas PCI | GPU      | IOMMU group | VM slot    | Guest PCI | Role                                                                 |
| --------- | -------- | ----------: | ---------- | --------- | -------------------------------------------------------------------- |
| `01:00.0` | ZOTAC    |          14 | `hostpci0` | `01:00.0` | Display `card0-DP-1`. Whole `0000:01:00` includes DP audio `01:00.1` |
| `03:00.0` | Gigabyte |          16 | `hostpci1` | `02:00.0` | Headless compute                                                     |

[wyrm2 display and session recovery](../nix/debug/wyrm2/direct_display_bringup/README.md)
covers the GNOME seat and the historical multiseat tests.

## USB passthrough recovery

**Video switches but input stays on Atlas.** Check the FV43U KVM Wizard
pairing (DP ↔ USB-B, USB-C ↔ USB-C). The uplink can revert to USB-C.
Use the OSD Input menu to test video independently. If the hub switched,
compare Atlas enumeration with QEMU's **physical port paths**.
Pinning by keyboard ID would also capture it over USB-C during Atlas use.

| Device                                    | Atlas path | VM 110 | Guest controller      |
| ----------------------------------------- | ---------- | ------ | --------------------- |
| TEX Shura, trackpoint, Holtek `04d9:0532` | `3-2.1`    | `usb3` | xHCI                  |
| C920 `046d:0892`                          | `3-2.2`    | `usb4` | EHCI port 2, 480 Mb/s |
| Any front USB-C device                    | `3-1`      | `usb1` | xHCI                  |

1. Select USB-B. On Atlas, find the hub (`0bda:5411`) and both children
   in `lsusb -t` and kernel logs. Without switching, the SuperSpeed half
   (`0bda:0411`) stays on bus 4. Follow
   `/sys/bus/usb/devices/usb4/4-0:1.0/usb4-portN/peer` to the high-speed
   port if paired. The [old USB2-only socket](debug/build_log.md#2026-09-04--video-switched-but-keyboard-stayed-on-atlas)
   had no peer.
2. Check persisted and live paths separately. On September 4, `qm set`
   only staged changes despite USB hotplug. Compare `qm pending 110`
   with QEMU `info qtree`. Keep independent access before detaching input.
3. For the keyboard, set `bus` and `port` from the observed hub path
   (e.g. `3` and `2` for `3-2`). From a root shell on Atlas, update the pin.

   ```bash
   qm set 110 -usb3 "host=${bus:?}-${port:?}.1,usb3=1"
   ```

   Recheck `info qtree`. Only if the persistent update succeeded and
   the running VM still has a stale `usb3`, replace that device live.
   Confirm the old device is gone before adding the replacement.

   ```bash
   qm monitor 110 <<< "device_del usb3"
   qm monitor 110 <<< "device_add usb-host,bus=xhci.0,hostbus=${bus:?},hostport=${port:?}.1,id=usb3"
   ```

4. If the cable moved, also update the [C920 path](debug/build_log.md#2026-09-17--live-webcam-passthrough)
   for the same socket. Keep EHCI port 2. The full-speed hub failed and
   xHCI was full. Verify keyboard, trackpoint and camera in wyrm2, then
   switch back and check input on Atlas. [Front USB-C](debug/build_log.md#2026-09-12--atlas-front-usb-c)
   is independent.

## Remaining work

- Check tag 4 for TB4 marking, confirm host and accessory port labels,
  measure reach and record DP and USB-B routes. Check underdesk extension
  needs after choosing the KVM position.
- Mount the Sabrent (temporarily atop Atlas) on the desk or underside grid.
  Consider magnetic tape on steel, otherwise Velcro or Command strips.
  Mount the ferromagnetic button within thumb reach beside the keyboard.
  Move the PSU brick from the rear underside power strip to the Underware grid.
- When the paper markers leave storage, tag both ends by port group or
  numbered key. Keep schematic colours distinct per cable.
- Check whether monitor pairings survive power cycles. If the greeter
  blanks and USB reverts, revisit [`kvm-no-blank`](../nix/nixos/hosts/wyrm2/default.nix).
- Harden session teardown. See [display recovery](../nix/debug/wyrm2/direct_display_bringup/README.md#recovery--diagnostics).

Power distribution, surge protection and audio routing remain separate.
