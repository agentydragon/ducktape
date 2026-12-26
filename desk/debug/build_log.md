# Desk build log

[Wiring and recovery](../README.md) · [Original field notes](https://github.com/agentydragon/ducktape/blob/70523056c7d990dc5e8ee2f220127bace7ba1732/desk/debug/build_log.md)

## 2026-06-30 — Video, audio and USB over one cable

Rugged → short Thunderbolt cable → Sabrent SB-TB4K → 20 Gb/s USB-C
→ AORUS FV43U. Video worked, monitor volume changed audio output and
a Pixel 6 enumerated through the monitor hub. The link dropped intermittently
with the USB-C cable bent. Moving the TEX Shura from Rugged to KVM
USB-A worked. This trial omitted the camera and underdesk hub.

## 2026-07-01 — Laptop position

Rugged → Silkland cable through the right-drawer grommet → KVM host port.
Video, monitor audio, keyboard and charging worked with Rugged selected.

## 2026-07-01 — Atlas video isolation

| Connection to FV43U, in test order                  | Observation                                                                                                  |
| --------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| Top TB → tag 4 → KVM → 20 Gb/s USB-C                | BIOS, GRUB and early kernel output, then “USB-C no signal”                                                   |
| Top TB direct                                       | Gray screen, also reported at the previous apartment                                                         |
| Middle TB direct, 20 Gb/s                           | Atlas desktop and keyboard via monitor hub, then no signal on the same wiring. One cable end visibly damaged |
| Middle TB → tag 4 → KVM → 20 Gb/s                   | No Atlas signal. Rugged still worked on the other host port                                                  |
| Silkland direct, middle then top, no reboot         | Monitor sensed each connection but displayed no signal                                                       |
| Top TB direct, Shura on rear Atlas USB-A            | Keypresses did not restore video                                                                             |
| Another DP output on a 5090, separate from loopback | No signal                                                                                                    |

A Das Keyboard checked on Rugged also failed to restore input. The tests
did not isolate cable strain, port renegotiation or display blanking.

## 2026-07-01 — Reboot and greeter identification

Direct GPU DP → FV43U produced BIOS, GRUB, kernel output and a greeter.
After an unexplained reboot the display held
`EFI stub: Loaded initrd from LINUX_EFI_INITRD_MEDIA_GUID device path`
with purple/green lines for at least a minute. The full-resolution greeter
appeared a couple of minutes later. It belonged to Atlas (Proxmox).
This delay did not establish a wyrm2 autostart or VFIO handoff.

With the GPU → motherboard DP-IN loopback removed, the **top** TB port
drove the FV43U directly through the kernel mode switch. GRUB registered
Enter from the Das Keyboard on rear USB-A.

## 2026-07-01 — SSH via wyrm2

The Wi-Fi adapter passed through to wyrm2. Both interfaces were up without
IPv4. Assigning `192.168.100.1/24` to Atlas `vmbr0` and `192.168.100.2/24`
to wyrm2 `ens18` allowed ping and root SSH from wyrm2 with the existing key.
Persistence across reboot was unverified.

## 2026-07-01 — One-button switching

After an accidental power-button press and reboot, Atlas top TB → tag 4 →
KVM → Silkland → FV43U worked. The monitor hub carried the Shura and mouse.
The worn 20 Gb/s cable worked between Rugged and PC2. Video and mouse
followed the switch in both directions. Several variables changed between
this and the failed trials.

Rugged charged only while selected. Sabrent discussions on
[charging](https://sabrent.com/community/xenforum/topic/152900/thunderbolt-4-kvm-charging)
and [SB-TB4K power delivery](https://sabrent.com/community/xenforum/topic/128405/sb-tb4k-pd-power)
describe the same limit.

## 2026-07-02 — Atlas remote check

- `boltctl` — Sabrent authorized, 40 Gb/s each way.
- `lsusb` — SSI TBT4 KVM HUB, Realtek RTS5411, Holtek keyboard and Logitech C920 HD Pro.
- DRM — amdgpu iGPU `DP-1` at 3840×2160, 60 Hz. Both 5090s bound to VFIO.
  The observation did not distinguish a GNOME default from a link limit.

## 2026-07-02 — Direct DP locked but black

Ivanky 8K DP from wyrm2 GPU `02:00.0`, monitor USB-B → rear Atlas USB-A.
FV43U KVM Wizard paired USB-B with DP and USB-C with USB-C. Monitor
locked 4K but stayed black on the virtio-primary/NVIDIA-secondary Mutter
path. Hub stayed on USB-C. [GPU strategy at the time](https://github.com/agentydragon/ducktape/blob/c0a0206f1d/debug/atlas/gpu_strategy.md).

## 2026-07-05 — DP on the rendering GPU

Only the DP cable moved, from guest `02:00.0` to `01:00.0`. Sway on
`seat-game`, per-title gamescope, DP audio via `01:00.1` and Stellaris
under Proton worked. [Later seat design](../../nix/debug/wyrm2/direct_display_bringup/README.md).

## 2026-09-04 — Video switched but keyboard stayed on Atlas

FV43U switched video to wyrm2. Atlas still bound the keyboard with `usbhid`.
The USB A→B cable had changed sockets.

| Atlas log                    | Hub    | Keyboard | Result                                                                                    |
| ---------------------------- | ------ | -------- | ----------------------------------------------------------------------------------------- |
| Through 03:13:10             | `3-12` | `3-12.1` | Original QEMU pin. Port 12 had no SuperSpeed peer                                         |
| From 03:21                   | `3-5`  | `3-5.1`  | Old pin missed the device. After live repin, video, keyboard and trackpoint reached wyrm2 |
| Deliberate move to rear port | `3-2`  | `3-2.1`  | Live pin moved again. Both new sockets had bus-4 peers                                    |

Despite `hotplug: network,disk,cpu,usb`, deleting and re-adding via `qm set`
left `qm pending` at `cur usb3: host=3-12.1` and `info qtree` at
`hostport = "12.1"`. [Live QEMU recovery](../README.md#usb-passthrough-recovery)
worked without restarting VM 110.

## 2026-09-12 — Atlas front USB-C

Staged and attached host port `3-1` as `usb1` on running VM 110.

```bash
qm set 110 -usb1 host=3-1,usb3=1
qm monitor 110 <<< "device_add usb-host,bus=xhci.0,hostbus=3,hostport=1,id=usb1"
```

QEMU reported `YubiKey OTP+FIDO+CCID, ID: usb1` for `1050:0407`.
The guest exposed HID and smart-card interfaces.

## 2026-09-17 — Live webcam passthrough

DP/USB-B selected. The C920 replaced a stale `abcd:1234` placeholder.
All four guest xHCI root ports were occupied. The full-speed hub produced
a QEMU speed mismatch and no guest device. Used high-speed EHCI port 2.
Persisted both pins, correcting the keyboard path to match the live device.

```text
usb3: host=3-2.1,usb3=1
usb4: host=3-2.2,usb3=0
```

```bash
qm monitor 110 <<< "device_del usb4"
qm monitor 110 <<< "device_add usb-host,bus=ehci.0,port=2,hostbus=3,hostport=2.2,id=usb4"
```

VM 110 stayed running with the keyboard attached. QEMU reported 480 Mb/s.
wyrm2 saw `046d:0892`, `uvcvideo`, `snd-usb-audio`, `/dev/video0`, `/dev/video1`
and `/dev/v4l/by-id/usb-046d_HD_Pro_Webcam_C920_F2C986EF-video-index{0,1}`.
