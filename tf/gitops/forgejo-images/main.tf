# CLEANUP(added 2026-12-17): Remove this root, its Crossplane Workspace, the forgejo-images
#   Kustomization and the forgejo-images-creds Secret once the Workspace is Ready on the revision
#   that dropped `forgejo_user.images`: that apply deletes the retired `ducktape-ci` Forgejo user,
#   whose images all moved to GitLab. The provider and admin-password read stay until then.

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
