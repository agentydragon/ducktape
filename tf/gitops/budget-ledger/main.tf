# CLEANUP(added 2026-12-17): Remove this root, its Crossplane Workspace and Secret grant once the
#   Workspace reports Ready on the revision that dropped the Forgejo users (their destroy applied).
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
