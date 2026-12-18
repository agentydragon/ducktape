# Ship Talos service and kernel logs off-node to the in-cluster Alloy receiver.
#
# Talos has no journald; machine.logging.destinations streams newline-delimited JSON to a
# local endpoint. The node-local `alloy-talos` DaemonSet (cluster/cdk8s/monitoring/alloy.py)
# joins the host network and binds only host loopback on :13333, which forwards the logs to
# cluster Loki (NixOS nodes ship their journal via `alloy-nixos` instead). The
# node-vendor=talos label scopes the Talos host firewall policy (`host-ingress-canary`).
#
# machine.logging and machine.nodeLabels are non-reboot fields, applied live. Land the
# DaemonSet before applying this so the endpoint has a listener (see
# debug/atlas/gpu_lockup_20260718/followups.md and the plan deploy order).
#
# Merged (RFC 7386) into every Talos node's config_patches, so node-vendor is added to the
# per-node nodeLabels map rather than replacing it.
locals {
  talos_node_logging_patch = yamlencode({
    machine = {
      nodeLabels = {
        "node-vendor" = "talos"
      }
      logging = {
        destinations = [
          {
            endpoint = "tcp://127.0.0.1:13333"
            format   = "json_lines"
          }
        ]
      }
    }
  })
}
