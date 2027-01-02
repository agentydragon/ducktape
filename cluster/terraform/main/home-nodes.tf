# Home bare-metal Talos workers.
#
# These machines are installed locally from a Talos ISO, unlike OVH nodes whose
# disk lifecycle is driven through rescue mode. Tofu owns the complete machine
# configuration; the initial delivery to maintenance mode remains an explicit
# operator step documented in cluster/docs/optiplex_provisioning.md.

locals {
  # Keyed by host name; the Nebula IP is the mesh roster's (local.nebula_hosts, nebula.tf).
  home_node_provisioning = {
    optiplex = {
      install_disk          = "/dev/disk/by-id/nvme-BC511_NVMe_SK_hynix_256GB_AS9CN54631CA0CT13"
      disk_serial           = "AS9CN54631CA0CT13"
      region                = "home"
      zone                  = "home-lan"
      host_firewall_profile = "home"
      # A fixed LAN address beside the DHCP lease, below the AT&T gateway's DHCP pool
      # (docs/home_lan.md). The home switch and gateway send their syslog here. Keep in sync with
      # HOME_LAN.optiplex and .network in cluster/cdk8s/home_lan.py.
      lan_address = "192.168.1.10/24"
      lan_mac     = "e4:54:e8:85:9f:b2"
    }
  }

  home_nodes = {
    for name, node in local.home_node_provisioning :
    name => merge(node, { hostname = name, nebula_ip = local.nebula_hosts[name].nebula_ip })
  }

  optiplex_system_volume_sizes = {
    EPHEMERAL = "16GiB"
    CRI       = "64GiB"
    KUBELET   = "32GiB"
    LOG       = "8GiB"
  }

  home_worker_storage_config_patches = {
    for name, node in local.home_nodes : name => concat(
      [for volume, size in local.optiplex_system_volume_sizes : yamlencode({
        apiVersion = "v1alpha1"
        kind       = "VolumeConfig"
        name       = volume
        provisioning = {
          diskSelector = { match = "disk.serial == '${node.disk_serial}'" }
          minSize      = size
          maxSize      = size
          grow         = false
        }
      })],
      [yamlencode({
        apiVersion = "v1alpha1"
        kind       = "RawVolumeConfig"
        name       = "piraeus" # Talos emits partition label r-piraeus.
        provisioning = {
          diskSelector = { match = "disk.serial == '${node.disk_serial}'" }
          minSize      = "112GiB"
          maxSize      = "112GiB"
          grow         = false
        }
      })],
    )
  }

  home_worker_machine_config_patches = {
    for name, node in local.home_nodes :
    name => yamlencode({
      machine = merge(
        local.worker_machine_base,
        {
          install = {
            disk  = node.install_disk
            image = local.drbd_installer_image
          }
          # haku-ci's rootless dind needs user namespaces. Scoped to OptiPlex rather
          # than all Talos workers because it is the only home worker approved for CI.
          sysctls = {
            "user.max_user_namespaces" = "1048576"
          }
          network = merge(local.worker_machine_base.network, {
            interfaces = [{
              deviceSelector = { hardwareAddr = node.lan_mac }
              dhcp           = true
              addresses      = [node.lan_address]
            }]
          })
          nodeLabels = {
            "network.allegedly.works/host-firewall-profile" = node.host_firewall_profile
            "topology.kubernetes.io/region"                 = node.region
            "topology.kubernetes.io/zone"                   = node.zone
            "storage.allegedly.works/tier"                  = "ssd"
            "storage.allegedly.works/piraeus-ready"         = "true"
          }
          kernel = {
            modules = local.drbd_kernel_modules
          }
          kubelet = merge(local.worker_machine_base.kubelet, {
            extraConfig = {
              imageGCHighThresholdPercent = 70
              imageGCLowThresholdPercent  = 55
              imageMaximumGCAge           = local.kubelet_image_max_age
            }
          })
        },
      )
      cluster = local.worker_cluster_config
    })
  }
}

data "talos_machine_configuration" "home_worker" {
  for_each = local.home_nodes

  cluster_name       = var.cluster_name
  cluster_endpoint   = local.cluster_endpoint
  machine_secrets    = local.machine_secrets
  machine_type       = "worker"
  talos_version      = var.talos_version
  kubernetes_version = var.kubernetes_version
  examples           = false
  docs               = false

  config_patches = concat(
    [
      local.home_worker_machine_config_patches[each.key],
      yamlencode({
        apiVersion = "v1alpha1"
        kind       = "HostnameConfig"
        auto       = "off"
        hostname   = each.value.hostname
      }),
    ],
    local.nebula_machine_patches[each.key],
    [local.talos_node_logging_patch, local.containerd_metrics_patch],
    local.home_worker_storage_config_patches[each.key],
  )
}

# The initial maintenance-mode installation is intentionally operator-driven, but once
# installed each home worker must receive subsequent machine-config changes through the
# same Tofu resource as the OVH nodes.  In particular, this applies the shared logging
# and node-vendor patch to OptiPlex without relying on an untracked local config file.
resource "talos_machine_configuration_apply" "home_worker" {
  for_each = local.home_nodes

  client_configuration        = local.client_configuration
  machine_configuration_input = data.talos_machine_configuration.home_worker[each.key].machine_configuration
  apply_mode                  = "staged_if_needing_reboot"
  node                        = each.value.nebula_ip
}
