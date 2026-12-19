# Cilium CNI + Gateway API CRDs — deployed via helm CLI during bootstrap.
#
# Cilium's rendered manifest is large, so keep it out of Talos inline manifests
# and install it via helm CLI after the k8s API is reachable.

locals {
  # The agent probes eBPF helpers against each node's kernel at startup, so this version and the
  # NixOS workers' kernel series (nix/nixos/modules/kernel-series.nix) must be moved together.
  cilium_version      = "1.20.6"
  gateway_api_version = "v1.6.1"
}

resource "null_resource" "gateway_api_crds" {
  # A provisioner runs only when its resource is created: recreate it when the version moves.
  triggers = {
    gateway_api_version = local.gateway_api_version
  }

  depends_on = [
    null_resource.wait_for_k8s_api,
    local_file.kubeconfig,
  ]

  provisioner "local-exec" {
    environment = {
      KUBECONFIG = local_file.kubeconfig.filename
    }
    # Cilium 1.20 needs Gateway API >= v1.6.1 (TLSRoute v1). Keep the experimental
    # channel: it serves TLSRoute v1alpha2 beside v1, and the standard v1.6 CRD would make
    # existing TLSRoute objects unreadable from etcd.
    # Server-side apply required: HTTPRoute CRD exceeds 256KB annotation limit.
    command = <<-EOT
      set -e
      kubectl apply --server-side --force-conflicts \
        -f https://github.com/kubernetes-sigs/gateway-api/releases/download/${local.gateway_api_version}/experimental-install.yaml
      kubectl wait --for=condition=Established \
        crd/gatewayclasses.gateway.networking.k8s.io \
        crd/gateways.gateway.networking.k8s.io \
        crd/httproutes.gateway.networking.k8s.io \
        crd/referencegrants.gateway.networking.k8s.io \
        crd/tlsroutes.gateway.networking.k8s.io \
        --timeout=60s
    EOT
  }
}

resource "null_resource" "cilium_bootstrap" {
  # A provisioner runs only when its resource is created. Recreate this resource
  # for chart/value changes so a targeted apply performs the Helm upgrade.
  triggers = {
    chart_version = local.cilium_version
    values_sha256 = filesha256("${path.module}/cilium-values.yaml")
  }

  depends_on = [
    null_resource.gateway_api_crds,
    local_file.kubeconfig,
  ]

  provisioner "local-exec" {
    environment = {
      KUBECONFIG = local_file.kubeconfig.filename
    }
    # No --wait: agent rollouts are checked by hand, one node at a time
    # (cluster/docs/network.md).
    command = <<-EOT
      set -e
      helm repo add cilium https://helm.cilium.io/ && helm repo update cilium
      helm upgrade --install cilium cilium/cilium \
        --version ${local.cilium_version} \
        --namespace kube-system \
        --create-namespace \
        -f ${path.module}/cilium-values.yaml
    EOT
  }
}

# Wait for Kubernetes API to be accessible before installing Cilium
resource "null_resource" "wait_for_k8s_api" {
  depends_on = [
    talos_machine_bootstrap.cluster,
    local_file.kubeconfig
  ]

  provisioner "local-exec" {
    environment = {
      KUBECONFIG = local_file.kubeconfig.filename
    }
    command = "timeout 600 bash -c 'until kubectl get nodes --request-timeout=30s 2>/dev/null; do sleep 10; done'"
  }
}

# Wait for all nodes to be Ready
resource "null_resource" "wait_for_nodes_ready" {
  depends_on = [null_resource.cilium_bootstrap]

  provisioner "local-exec" {
    environment = {
      KUBECONFIG = local_file.kubeconfig.filename
    }
    command = "kubectl wait --for=condition=Ready node --all --timeout=600s"
  }
}
