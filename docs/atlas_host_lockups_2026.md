# Atlas host lockups, Feb–Mar 2026 (historical)

**Status: historical.** Atlas (Proxmox, ASUS ProArt X870E-CREATOR WIFI, 2x RTX 5090
via VFIO to wyrm2) hung 16 times between Feb 28 and Mar 20, 2026. After the
mitigations below, it ran 28 days with zero chipset, SATA or VFIO crashes (checked
Apr 17). Later GPU lockups are inside the wyrm2 guest, not the host. See
`debug/atlas/gpu_lockup_*`. The full incident log, with boot IDs, timelines, PCIe
topology, sensors and EFI variables, is
[`debug/atlas/black_screen_lockup.md` at its last commit](https://github.com/agentydragon/ducktape/blob/e4fa01c3d9/debug/atlas/black_screen_lockup.md).

## Three independent failure modes

| Mode                     | Signature                                                                                                                                                                                                 | Cause                                                                                                                                                                                           | Mitigation                                                                                                                                        |
| ------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| Slow-onset chipset death | Hours after boot, `ata7` SError, then the second AHCI controller, xHCI and the Atlantic NIC all read `0xFFFFFFFF`. A soft lockup in `pci_pm_runtime_resume` → `pci_mmcfg_read` follows, then a hard hang. | Kernel 6.17's AHCI driver defaults this controller to `min_power` (`lpm-pol 3`). That enables SATA DIPM, which destabilises the AMD 800 Series chipset PCIe fabric. Kernel 6.8 did not do this. | `ahci.mobile_lpm_policy=1` (`max_performance`) in the kernel cmdline, plus ASPM cleared on every device and runtime PM off on bridges. See below. |
| VFIO instant crash       | Freeze 30–120 s after boot, right after the VFIO FLR of the RTX 5090s. No SATA errors.                                                                                                                    | Known Blackwell FLR bug: after reset, config space reads `0xFF`, header type reads `0x7F`. See the links below.                                                                                 | No single fix was isolated. It stopped together with the other mitigations, BIOS 2102, and wyrm2 at 96 GiB.                                       |
| Memory-pressure freeze   | journald logs `Under memory pressure, flushing caches`. ZFS zvol threads block on `dbuf_read → cv_wait`. ARC `memory_available_bytes` goes negative and load average climbs past 100.                     | VM memory overcommit: wyrm2 was at 112 GiB on a 128 GiB host. virtiofsd with `cache=auto` reached 6.6 GiB RSS. Swap on a ZFS zvol deadlocks, because ZFS needs memory to write the swap pages.  | zram swap instead of zvol swap, wyrm2 memory cut, an ARC cap, virtiofs `cache=never`. See [Atlas VM memory](atlas_vm_memory.md).                  |

## Mitigations still in effect

Keep these when changing Atlas. Each site carries a comment.

- [`ansible/atlas.yaml`](../ansible/atlas.yaml) kernel cmdline: `pcie_aspm=off ahci.mobile_lpm_policy=1`.
  - **Gotcha:** `pcie_aspm=off` does not disable SATA DIPM. DIPM is SATA-level, ASPM is PCIe-level. It also does not clear ASPM that the BIOS has already enabled.
- [`ansible/files/99-disable-chipset-aspm.rules`](../ansible/files/99-disable-chipset-aspm.rules): clears ASPM L1 with `setpci` on every device. BIOS 2102's Native ASPM "Disabled" setting still leaves L1 on 27+ devices.
- `ansible/atlas.yaml`: VFIO `disable_idle_d3=1` and a no-D3cold udev rule for the GPUs. These did not prevent incident 12 by themselves, but they are part of the stable configuration.
- `ansible/atlas.yaml`: zram swap with `swappiness` 150, replacing the zvol swap (`/dev/zd0`). Also the ZFS ARC cap.
- BIOS 2102 (AGESA 1.3.0.0a), with Native ASPM set to "Disabled". This lives on the machine, not in the repository.
- wyrm2 `nvidia-drm` modeset: see the history comment in
  [`nix/nixos/hosts/wyrm2/default.nix`](../nix/nixos/hosts/wyrm2/default.nix). The
  host-stable streak actually ran with `modeset=1`.

## Red herrings

- **SATA cables.** A reseat on Mar 6 changed nothing. USB and the NIC failed too.
- **Thunderbolt bridge `pcieport 18:00.0` D3cold failures.** They appear on every boot, stable ones included. The Thunderbolt subsystem controls that power state, so PCI sysfs settings have no effect on it.
- **`vfio-pci ... resetting` log lines on 6.17.** These are logging only, from kernel [`a3151e6daaec`](https://git.kernel.org/pub/scm/linux/kernel/git/torvalds/linux.git/commit/?id=a3151e6daaec171b7d46ac79170ec420ad874cae) (v6.13). Kernel 6.8 also reset the GPUs; it just didn't log it.
- **The ~06:30 crash time.** No timer explains it. Boots happened overnight, and the chipset failed after about 5–6 hours of uptime.
- **Kernel 6.8.** It is not a reliable fix: incident 13 crashed on 6.8 too.
- **Short-uptime "hard lockups".** Some were recoverable stalls that a held power button cut off early. Incident 15 recovered after about 16 minutes.

## If it comes back

Recognise the mode by its signature in the table above. Then try these options,
which were never needed:

- Update the GPU UEFI firmware with NVIDIA's GPU UEFI Firmware Update Tool. Community reports say this fixes the FLR bug at the source.
- Fit a dedicated SAS/SATA HBA in IT mode, which takes SATA off the chipset.
- Check the chipset heatsink and airflow, or file an ASUS ticket.
- Stop the host HDA driver probing the GPU audio functions, with `snd_hda_intel` denylisted or the audio functions bound to `vfio-pci`.
- Add a kernel-log watch that alerts on `ata.*SError|AHCI.*unavailable|soft lockup|xHCI.*not responding`.
- If GPU passthrough cannot be made stable, alternatives are a slim GPU-only VM, a single GPU, LXC passthrough, or running a kubelet on the host itself.

Blackwell FLR reports:
[Proxmox forum](https://forum.proxmox.com/threads/passthrough-rtx-6000-5090-cpu-soft-bug-lockup-d3cold-to-d0-after-guest-shutdown.168424/),
[Level1Techs](https://forum.level1techs.com/t/do-your-rtx-5090-or-general-rtx-50-series-has-reset-bug-in-vm-passthrough/228549),
[NVIDIA forums](https://forums.developer.nvidia.com/t/proxmox-gpu-passthrough-crashes-host-rtx-pro-6000-and-rtx-5090/339038),
[CloudRift bounty](https://www.cloudrift.ai/blog/bug-bounty-nvidia-reset-bug).

## Loose ends when the note was retired

Nobody has checked these on Atlas since March:

- The old swap zvol on `rpool` was swapped off but never destroyed, which leaves about 128 GiB unreclaimed.
- `smartd` alerts were set up through `postfix` but did not reach a real mailbox.
