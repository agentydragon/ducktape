# The Linux kernel series every NixOS Kubernetes worker (rugged, wyrm2, iguana) runs, pinned in
# one place.
#
# Why one series, tied to Cilium: each of these hosts runs a Cilium agent, and the agent probes eBPF
# helpers against the running kernel at startup. A new kernel minor can break a probe (7.2 tightened
# the verifier for `bpf_set_retval`; the agent crash-looped until Cilium 1.19.8,
# <../../../cluster/docs/lessons_learned/2026_07_16_cilium_set_retval_probe_kernel_7_2.md>).
# `linuxPackages_latest` let a routine flake update move a roaming node onto an untested kernel, so
# the series is pinned and changed on purpose. Point releases within the series still arrive with
# `nix flake update`.
#
# Cilium's version is pinned in <../../../cluster/terraform/main/cilium.tf> (`cilium_version`). The
# Talos nodes run their own 6.18 kernel, so Cilium has to work on 6.18 and on this series.
#
# Changing the series:
#   1. Read the Cilium release notes for the pinned `cilium_version` and any newer patch release for
#      the target kernel (1.19.11 added support for newer verifier logs).
#   2. `nixos-rebuild boot` one host and check `cilium-agent` is Ready there before the others.
#   3. Re-check the floors below and `drbdPackage` in `piraeus-host.nix` (out-of-tree DRBD lags new
#      kernels).
#
# Floors from this fleet's hardware (the series must be at least all of these):
#   >= 7.1.8  rugged: drm/xe TTM `beneficial_order` fix `ba7fd1634228`; without it the host hits a
#             kswapd/Xe-shrinker swap storm (<../../debug/rugged/stalls/README.md>).
#   >= 6.17   rugged: IPU7 camera driver (`ipu7-camera.nix`).
#   >= 7.3.6  rugged (wanted, not required): `btintel_pcie` power-management fixes
#             (<../../debug/rugged/hw/bluetooth.md>).
{ pkgs, ... }:
{
  boot.kernelPackages = pkgs.linuxKernel.packages.linux_7_3;
}
