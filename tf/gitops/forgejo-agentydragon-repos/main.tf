# CLEANUP(added 2026-12-17): Remove this root, its Crossplane Workspace and Secret grant once the
#   Workspace is Ready on the revision that dropped the Forgejo copies of
#   agentydragon/{ducktape,gaffer-private}: that apply deletes them. GitHub holds both repos.
#   The provider and the admin-password read stay until then, so the delete can run.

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
