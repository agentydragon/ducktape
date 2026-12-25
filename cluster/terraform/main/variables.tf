variable "cluster_name" {
  description = "Name of the Talos cluster"
  type        = string
  default     = "talos-cluster"
}

variable "cluster_domain" {
  description = "Cluster domain name"
  type        = string
  default     = "allegedly.works"
}

variable "talos_version" {
  description = "Talos version used by the provider to generate machine configuration"
  type        = string
  default     = "v1.12.3"
}

variable "talos_machine_secrets_version" {
  description = "Talos version contract used to generate the durable cluster machine secrets"
  type        = string
  default     = "v1.12.3"
}

# CLEANUP(added 2026-03-26): Reassess this incident-era pin after validating
# the target Talos release on Atlas. See debug/kvm_stalls/2026_03_atlas_guests.md.
variable "proxmox_talos_version" {
  description = "Talos version for Proxmox nodes, pinned during the Atlas guest stall investigation"
  type        = string
  default     = "v1.12.3"
}

# NixOS workers' kubelet (nix/nixos/modules/k8s-worker.nix) must not be newer than this minor and
# at most three minors older. Bump this first, then `apiServerMinor` there.
# Applying a change here upgrades the control plane and kubelets on the Talos nodes: one minor
# at a time, per node, following docs/runbooks/talos_kubernetes_upgrades.md; never a plain `tofu apply`.
variable "kubernetes_version" {
  description = "Kubernetes version"
  type        = string
  default     = "1.37.4"
}

variable "proxmox_api_host" {
  description = "Proxmox API host — VLAN IP so CSI pods can reach it"
  type        = string
  default     = "10.2.0.2"
}

variable "proxmox_node_name" {
  description = "Proxmox node name for VM deployment"
  type        = string
  default     = "atlas"
}

variable "storage" {
  description = "Proxmox storage for VM disks"
  type        = string
  default     = "local-zfs"
}

variable "rebuild_image" {
  description = "Rebuild NixOS bootstrap image (wyrm2)"
  type        = bool
  default     = false
}

variable "nixos_rebuild" {
  description = "Run nixos-rebuild on wyrm2 after apply"
  type        = bool
  default     = false
}

variable "kimsufi_service_name" {
  description = "OVH service name of the first Kimsufi KS-5 server"
  type        = string
  default     = "ns103656.ip-147-135-39.us"
}

variable "kimsufi_service_name_1" {
  description = "OVH service name of the second Kimsufi KS-5 server (empty = not yet provisioned)"
  type        = string
  default     = "ns103711.ip-147-135-39.us"
}

variable "kimsufi_service_name_cp0" {
  description = "OVH service name of the first Kimsufi KS-5 control plane server"
  type        = string
  default     = "ns102453.ip-147-135-37.us"
}

variable "kimsufi_service_name_ks_game_0" {
  description = "OVH service name of the first Kimsufi KS-GAME worker"
  type        = string
  default     = "ns104952.ip-147-135-104.us"
}

variable "kimsufi_service_name_ks_game_1" {
  description = "OVH service name of the second Kimsufi KS-GAME worker"
  type        = string
  default     = "ns104963.ip-147-135-104.us"
}

variable "kimsufi_service_name_sys1" {
  description = "OVH service name of the SYS-1 control-plane server"
  type        = string
  default     = "ns1001419.ip-51-81-245.us"
}
