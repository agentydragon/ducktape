# CLEANUP(added 2026-12-17): Remove this root, its Crossplane Workspace and its Secret grants
#   (cluster/cdk8s/forgejo/crossplane_roots.py) once the Workspace reports ReconcileSuccess on the
#   revision that dropped Haku's Forgejo resources: that apply deletes the `haku` Forgejo user, the
#   archived Forgejo copy of haku-state (GitLab holds its full history), its webhook and the
#   haku-forgejo-git, haku-forgejo-registry-pull and forgejo-webhook-token Secrets. The provider and
#   the admin-password read stay until then, so the deletes can run.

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
