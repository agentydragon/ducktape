# CLEANUP(added 2026-12-17): Remove this root and its Crossplane Workspace once the Workspace is
#   Ready on the revision that dropped `forgejo_ssh_key.host`: that apply deletes the per-host
#   SSH keys from the agentydragon Forgejo account. The provider and admin-password read stay
#   until then, so the delete can run.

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
