# Talos Cloud Controller Manager — inline manifest for bootstrap.
#
# Rendered from talos-ccm-release.yaml, which cluster/cdk8s/talos_cloud_controller_manager.py
# also reads for the Flux HelmRelease that manages the release afterwards, so the two
# cannot drift.
#
# Why inline manifest: The CCM removes the
# node.cloudprovider.kubernetes.io/uninitialized taint from nodes. Without
# it running before Flux, no workloads (including Flux itself) can schedule
# on Talos nodes.

locals {
  talos_ccm_release = yamldecode(file("${path.module}/talos-ccm-release.yaml"))
}

data "helm_template" "talos_ccm" {
  name       = local.talos_ccm_release.chart
  namespace  = "kube-system"
  repository = local.talos_ccm_release.repository
  chart      = local.talos_ccm_release.chart
  version    = local.talos_ccm_release.version
  values     = [yamlencode(local.talos_ccm_release.values)]
}
