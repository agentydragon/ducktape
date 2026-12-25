# kube-apiserver audit policy (replaces Talos's default of Metadata for every request).
#
# kube-apiserver writes it to /var/log/audit/kube/kube-apiserver.log on each control plane
# (Talos rotates at 100 MB, 10 backups), where the node-local `alloy-talos` DaemonSet tails it
# into Loki (cluster/cdk8s/monitoring/kube-audit.alloy).
#
# Records who did what to which object, never request or response bodies. It drops the
# RequestReceived stage, which duplicates each ResponseComplete event, and the highest-rate
# noise: routine lease renewals (leader election, node heartbeats), self access reviews, and
# health/metrics probes. On 2026-12-25 those were about 40% of requests.
#
# A policy kube-apiserver rejects keeps that node's API server from starting: apply it one
# control plane at a time and confirm the API server is Ready before the next.
locals {
  kube_audit_policy = {
    apiVersion = "audit.k8s.io/v1"
    kind       = "Policy"
    omitStages = ["RequestReceived"]
    rules = [
      {
        level     = "None"
        verbs     = ["get", "list", "watch", "update", "patch"]
        resources = [{ group = "coordination.k8s.io", resources = ["leases"] }]
      },
      {
        level     = "None"
        resources = [{ group = "authorization.k8s.io", resources = ["selfsubjectaccessreviews", "selfsubjectrulesreviews"] }]
      },
      {
        level           = "None"
        nonResourceURLs = ["/healthz*", "/livez*", "/readyz*", "/metrics", "/version"]
      },
      { level = "Metadata" },
    ]
  }
}
