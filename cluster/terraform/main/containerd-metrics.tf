# Serve containerd's own Prometheus metrics on host loopback, at
# http://127.0.0.1:11234/v1/metrics. They are the only record of how long its metadata
# garbage collection holds the lock that pod creation waits for (`containerd_gc_*`).
#
# The endpoint has no authentication, so it must stay on loopback. Host-network pods can
# read it. Scope: OVH workers with a hard disk. Talos restarts containerd when this document
# changes, and on a control-plane node etcd runs under that containerd.
locals {
  containerd_metrics_patches = {
    for name, server in local.active_kimsufi_servers : name => [
      yamlencode({
        apiVersion = "v1alpha1"
        kind       = "CRICustomizationConfig"
        name       = "metrics"
        content    = <<-TOML
          [plugins."io.containerd.server.v1.metrics"]
            address = "127.0.0.1:11234"
        TOML
      }),
    ] if server.role == "worker" && server.storage_tier == "hdd"
  }
}
