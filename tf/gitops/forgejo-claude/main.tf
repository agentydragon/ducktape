# CLEANUP(added 2026-12-17): Remove this root, its Crossplane Workspace (cluster/cdk8s/forgejo/claude.py)
#   and that Workspace's Secret grants once the Workspace shows Synced/ReconcileSuccess on the revision
#   that dropped the `claude` Forgejo user and its credential Secrets: that apply deletes them. The
#   provider and the admin-password read stay until then, so the delete can run.

data "kubernetes_secret" "forgejo_admin" {
  metadata {
    name      = "forgejo-admin-password"
    namespace = "forgejo"
  }
}

provider "forgejo" {
  host     = var.forgejo_url
  username = data.kubernetes_secret.forgejo_admin.data["username"]
  password = data.kubernetes_secret.forgejo_admin.data["password"]
}
