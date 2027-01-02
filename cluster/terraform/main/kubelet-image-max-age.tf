# Remove images that no container has used for a week, on every Talos node (OptiPlex sets it in
# home-nodes.tf). By default the kubelet removes images only when the disk fills, and
# ovh-ns103656 had collected 12,375 image names. containerd checks every image at once when it
# starts, and with more than 10,000 on a slow disk it can hit Go's 10,000-thread limit and crash.
#
# Gotcha: the kubelet forgets image use when it restarts. It removes nothing until it has run
# for the whole period, then removes every image no container used since it started, one after
# another. The first removal can keep a hard disk busy, so apply those nodes on different days.
locals {
  kubelet_image_max_age = "168h"

  # CLEANUP(added 2027-01-02): Drop this exception once #25665 records the result of the
  #   containerd-snapshot-stats.tf trial, which fewer images on the node would distort.
  kubelet_image_max_age_held_back_nodes = toset(["ovh-ns102453"])

  kubelet_image_max_age_patches = {
    for k in setsubtract(keys(local.kimsufi_servers), local.kubelet_image_max_age_held_back_nodes) :
    k => [yamlencode({
      machine = { kubelet = { extraConfig = { imageMaximumGCAge = local.kubelet_image_max_age } } }
    })]
  }
}
