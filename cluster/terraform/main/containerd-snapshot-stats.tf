# Trial on one hard-disk worker: containerd walks every image snapshot each 30 s instead of its
# default 10 s. On ovh-ns102453 that walk caused most of containerd's reads from disk
# (https://github.com/agentydragon/ducktape/issues/25665). Snapshot and writable-layer disk
# usage that containerd reports to the kubelet can then be about 30 s old.
#
# CLEANUP(added 2027-01-02): Extend to the other hard-disk workers or delete this file once
#   the trial's result is recorded in #25665.
locals {
  containerd_snapshot_stats_patches = {
    "ovh-ns102453" = [yamlencode({
      apiVersion = "v1alpha1"
      kind       = "CRICustomizationConfig"
      name       = "snapshot-stats"
      content    = <<-TOML
        [plugins."io.containerd.cri.v1.images"]
          stats_collect_period = 30
      TOML
    })]
  }
}
