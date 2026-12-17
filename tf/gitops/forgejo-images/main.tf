# Forgejo registry tenant for ducktape CI-built in-cluster images.
#
# Creates a dedicated `ducktape-ci` Forgejo user that owns CI-pushed images
# (git.allegedly.works/ducktape-ci/<image>, e.g. codex-pod). Its password is the
# shared value in the SOPS-provisioned `forgejo-images-creds` Secret. The
# github-secrets-sync module publishes it as GitHub Actions secrets for CI push;
# ESO distributes the same credential into kubelet/Flux pull namespaces. All
# consumers authenticate as this user. Deliberately no proxy (unlike props): clients
# talk to Forgejo directly.

data "kubernetes_secret" "forgejo_admin" {
  metadata {
    name      = "forgejo-admin-password"
    namespace = "forgejo"
  }
}

data "kubernetes_secret" "images_creds" {
  metadata {
    name      = "forgejo-images-creds"
    namespace = "forgejo-images"
  }
}

locals {
  images_user = "ducktape-ci"
}

provider "forgejo" {
  host     = var.forgejo_url
  username = data.kubernetes_secret.forgejo_admin.data["username"]
  password = data.kubernetes_secret.forgejo_admin.data["password"]
}

resource "forgejo_user" "images" {
  login                = local.images_user
  email                = "ducktape-ci@allegedly.works"
  password             = data.kubernetes_secret.images_creds.data["password"]
  must_change_password = false
  visibility           = "private"
}

# CLEANUP(added 2026-12-17): Remove this provider once an apply has destroyed the retired
#   `restapi_object.package_webhook` (the ducktape-ci package webhook) and dropped it from state:
#   OpenTofu needs the provider to destroy it. Check `tofu state list` in the Workspace no longer
#   lists it, then drop the provider and its `tf_providers_versions` entry.
provider "restapi" {
  uri                  = var.forgejo_url
  username             = local.images_user
  password             = data.kubernetes_secret.images_creds.data["password"]
  id_attribute         = "id"
  write_returns_object = true
}
