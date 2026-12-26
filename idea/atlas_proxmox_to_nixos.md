# Atlas on NixOS

Unscheduled. Replace [Ansible-managed Proxmox](../ansible/atlas.yaml) with
a rollback-capable host configuration and fewer [per-host exceptions](../nix/TODO.md).

**2026-11-17 inventory.** PVE 9.1.7 on Debian trixie, kernel 7.0.14-17-pve.
Only wyrm2 ran (workstation and GPU worker, two RTX 5090s via VFIO). Stopped
guests/templates included wyrm, win11, windows11-test, linux-desktop-01
and Ubuntu cloud-init. ZFS `rpool` 3.6T and `tank` 58T. No Talos guests,
LXC, Ceph, PBS or active PVE firewall. Recheck before sizing a migration.

## Decisions

- **Console.** Preserve VM lifecycle and SPICE console access. Compare
  virt-manager, Cockpit Machines and `virsh`. Repoint or retire the
  [Authentik route](../cluster/cdk8s/authentik/proxy_routes.py) for
  `atlas.allegedly.works`. Replace [PVE screenshots](../cluster/skills/proxmox_vm/SKILL.md)
  via `virsh screenshot` or QMP.
- **VM ownership.** Port [VM 110](../cluster/terraform/main/proxmox-vms.tf)
  from `bpg/proxmox` to `dmacvicar/libvirt` or declare guests through NixOS
  and systemd. Account for disks, bridges, provisioning, ZFS clones,
  cloud-init, SPICE audio and USB. Single-node HA and Corosync were unused.

## Feasibility checks

1. Model ZFS boot and pools, bridges/VLANs, kernel parameters, hugepages,
   ARC, zram, VFIO and udev rules in the host module.
2. Prove GPU reset across guest restarts (RTX 5090 D3cold), display-device
   ordering, passthrough and [virtiofs memory safeguards](../docs/atlas_vm_memory.md).
   Preserve `cache=never` on both shares.
3. Establish recovery for both pools and guest storage before a root swap.
   Verify console, guest devices and storage under the replacement before
   retiring PVE-specific automation.
