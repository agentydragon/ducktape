# Wyrm2 stuck at the OVMF logo, 2026-12-04/05

Times are atlas local (PST). Wyrm2 (VM 110) did not get past the Proxmox OVMF
splash after a guest reboot, again after a `qm stop`/`qm start`, and booted
normally after atlas was rebooted. The evidence puts the stall in OVMF's
`VirtioFsDxe`, waiting on the `tankshare` virtiofs device. It does not establish
why that device stopped answering. The atlas reboot is a **workaround**, not a
verified fix.

## Timeline

- 2026-12-04 ~23:53: the user rebooted wyrm2 from inside the guest to activate
  a new NixOS generation. The QEMU process (PID 93441, started 2026-11-09 09:54,
  the [previous wedge](../2026_11_09_wyrm2_wedge.md) recovery) survived the
  reset. `vfio-pci` reset both RTX 5090s cleanly at 23:53:50–51.
- Screen (physical GPU output and the `virtio-gl` console) stayed on the
  Proxmox logo. Guest agent: `QEMU guest agent is not running`; no Nebula
  reply.
- 00:03: pressed `esc` via the QEMU monitor; no reaction. OVMF never reached
  console input.
- 00:04: hot-unplugged `usb3` (TEX Shura keyboard, which also exposes a USB
  mass-storage interface). No change. The USB hypothesis was based only on
  timing; see [Rejected leads](#rejected-leads).
- 00:04:52–55: `qm stop 110 && qm start 110`. New QEMU PID 1251941, fresh
  `virtiofsd` processes. The guest stalled at the same address.
- 00:06: hot-unplugged `usb4` (C920 webcam). No change.
- 00:07–00:09: identified the spinning firmware module (below).
- 00:09:54: `systemctl reboot` of atlas (25 days 14 h of uptime).
- 00:14:21: `onboot` started wyrm2. The guest agent answered within ~25 s, and
  the vCPUs were in kernel text (`RIP=ffffffff905b944f`).

## Where the firmware was stuck

Sampled with `info registers -a` through `qm monitor 110` (same result before
and after `qm stop`/`start`):

```text
CPU#0    RIP=000000007b059058 RFL=00000202 CPL=0 SMM=0 HLT=0
         CR0=80010033 CR3=000000007b801000 CR4=00000668 EFER=0000000000000d00
         RSP=000000007bb6c108 RBP=000000007bb6c130 RSI=0 RDI=0000000000fc80f6
CPU#1-31 RIP=000000007ac14151 RFL=00000046 HLT=1   (APs parked by firmware)
```

- `CR3` is a firmware page table, and every RIP is below 4 GiB. The guest
  never left OVMF, and no bootloader or kernel EFI stub ran.
- 19 of 20 samples on CPU 0 were exactly `0x7b059058`; one was `0x7b068314`.
  Host side, only `CPU 0/KVM` was runnable (~90% of one core), and the other 31
  were in `kvm_vcpu_block`.
- Bytes at `0x7b059040` (`xp/32bx`) decode to `…mov edx,ecx; in eax,dx; ret`.
  RIP is the `ret` after a 32-bit port read. A port read exits to QEMU, so
  samples land there. It is a timer-polling delay loop.

### Owning modules

Firmware is `/usr/share/pve-edk2-firmware/OVMF_CODE_4M.secboot.fd` from
`pve-edk2-firmware-ovmf 4.2026.08-1`, sha256
`b03272564aa77b25935fdce4d4311dc612f77fca8665afa3d2bd39d91a417321`. Images
carry no debug directory (release build). Each was identified by walking back
from the address to the `MZ` page and matching entry point, `SizeOfImage` and
section headers against the PEs extracted with `uefi-firmware-parser -e`:

| Address              | Image base   | Offset    | Module (FFS GUID)                                                     |
| -------------------- | ------------ | --------- | --------------------------------------------------------------------- |
| `0x7b059058` (RIP)   | `0x7b058000` | `+0x1058` | `Metronome` (`c8339973-a563-4561-b858-d8476f9defc4`)                  |
| `0x7b05908c` (ret)   | `0x7b058000` | `+0x108c` | `Metronome`                                                           |
| `0x7b0590f0` (ret)   | `0x7b058000` | `+0x10f0` | `Metronome`                                                           |
| `0x7bb6e041` (ret)   | `0x7bb6d000` | `+0x1041` | `DxeCore` (`d6a2cb7f-6a18-4e2f-b43b-9920a733700a`)                    |
| `0x7a5be83b` (ret)   | `0x7a5bd000` | `+0x183b` | `VirtioFsDxe` (`7bd9ddf7-8b83-488e-aec9-24c78610289c`)                |
| `0x7a5bf1fa` (ret)   | `0x7a5bd000` | `+0x21fa` | `VirtioFsDxe`                                                         |
| `0x7a8b3918` (stack) | `0x7a8b2000` | `+0x1918` | `PciHostBridgeDxe` (`128fb770-…`); not on the RBP chain, likely stale |

Return addresses come from the RBP chain at RSP `0x7bb6c108`: frames
`0x7bb6c130 → 0x7bb6c150 → 0x7bb6c190 → 0x7bb6c1d0 → 0x7bb6c260 → 0x7bb6c410`.
A frame-pointer walk is a heuristic, but the chain is self-consistent.
`Metronome` implements `WaitForTick` for `gBS->Stall()`. So: **`VirtioFsDxe`
was polling a virtqueue with `Stall()`, waiting for a `virtiofsd` reply that
never came.** Whether that wait has any timeout is unchecked; it lasted at least 10 minutes.

The offsets within `VirtioFsDxe` have not been mapped to a function; the
`4.2026.08` OVMF source, or a debug build of it, would show which FUSE request
it was.

## Which share

Wyrm2 has two `vhost-user-fs-pci` devices: `virtiofs0` = `tankshare`
(`/tank/share`) and `virtiofs1` = `code` (`/tank/code`), both `cache=never`.

- During the fresh-process stall, the `code` daemon (PID 1251936) had a
  `vring_worker` thread idle in `do_epoll_wait`. The `tankshare` daemon (PID 1251932) had **no** `vring_worker`, only the main thread (`futex_do_wait`)
  and `virtiofsd-backe` (`unix_stream_read_generic`, the vhost-user socket).
  With no worker, nothing services the request queue. Neither daemon logged
  anything after `Client connected, servicing requests` at 00:04:55.
- When the first QEMU was stopped (00:04:52), QEMU logged
  `vhost VQ 1 ring restore failed: -22` and `vhost_set_vring_call failed 22`.
  The `tankshare` daemon (93434) logged `Error in vring worker: Any { .. }`, and
  `code` (93437) shut down cleanly. Full excerpt: [`host_journal.txt`](host_journal.txt).
- Nothing about virtiofs was logged at the ~23:53 guest reset itself.
- `ls /tank/share` and `ls /tank/code` on the host returned promptly at 00:05.

So the `tankshare` request queue was dead across both QEMU processes, and only
an atlas reboot cleared it. It is unknown what host state outlived
`qm stop`/`start`.

## Host state at the time

- 25 days uptime. 117 GiB of 126 GiB used, 33 GiB swap used, ~7 GiB free.
  Swap-out ran at ~100 MB/s during sampling, and I/O PSI `full avg10≈10`.
  Wyrm2's 96 GiB is 1 GiB hugepages (`HugePages_Total: 96`), shared via
  `memory-backend-file … share=on` for vhost-user.
- `__vm_enough_memory: … python3.14 … 4398046511104 not enough memory` at
  00:06:41 (4 TiB reservation attempts; the process was not identified).
- No package changes since the last cold boot. Last upgrades were on
  2026-09-17: `pve-qemu-kvm 11.0.3-3`, `qemu-server 9.2.8`,
  `pve-edk2-firmware* 4.2026.08-1`, `virtiofsd 1.13.2-1+deb13u1` (2026-02-24).
- VM config changes since 2026-11-09: `virtio1` resized 500→600 GiB live
  (#21984, `resize:110` task) and the Piraeus disk expansion (#18613). Neither
  touches virtiofs.

## Rejected leads

- **USB passthrough** (`usb3` keyboard with a mass-storage interface; `usb4`
  C920 logging `device descriptor read/64, error -75` on every guest reset).
  Hot-unplugging either one left the spin unchanged. The webcam's `-75`
  errors are real but separate.
- **NixOS generation**: firmware never handed off to the ESP, so the new
  generation was never loaded.

## Open questions

- Is the 2026-11-09 wedge, also recovered only by rebooting atlas, the same
  failure? That report has no OVMF-stage evidence.
- What host state kills `tankshare`'s vring worker? Candidates: hugepage or
  shared-memory state under memory pressure, or something in `/tank/share`
  (e.g. its many submounts with `--announce-submounts`). Unverified.
- Next time, before rebooting atlas, try these in order, recording each result:
  1. `kill` only the `tankshare` virtiofsd, then `qm stop`/`start`.
  2. Boot once without `virtiofs0`, to show the VM boots without it.
  3. Capture `/proc/<virtiofsd>/task/*/stack` for both daemons.

## Reproducing the module identification

```bash
# On atlas: find the image base (walk back to "MZ"), then dump it.
echo 'xp/2bx 0x7b058000' | qm monitor 110          # expect 0x4d 0x5a
echo 'pmemsave 0x7b058000 0x20000 "/var/lib/vz/img.bin"' | qm monitor 110
# The filename must be quoted; pmemsave into /tmp fails silently (PrivateTmp).
# Locally: extract the firmware volume and match PE headers.
nix shell nixpkgs#uefi-firmware-parser -c uefi-firmware-parser -e -o ext OVMF_CODE_4M.secboot.fd
# Match (AddressOfEntryPoint, SizeOfImage, section headers) of img.bin against
# ext/**/*.pe; the module name is the sibling *.ui section.
```
