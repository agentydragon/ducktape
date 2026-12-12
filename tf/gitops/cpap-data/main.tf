# Retain the Forgejo service identities after the GitLab migration. Keep the
# provider and Secret grants until the retirement apply has reconciled.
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

resource "random_password" "writer" {
  length  = 48
  special = false
}

resource "random_password" "reader" {
  length  = 48
  special = false
}

resource "forgejo_user" "writer" {
  login                = "cpap-data"
  email                = "cpap-data@allegedly.works"
  password             = random_password.writer.result
  must_change_password = false
  visibility           = "private"
}

resource "forgejo_user" "reader" {
  login                = "cpap-data-reader"
  email                = "cpap-data-reader@allegedly.works"
  password             = random_password.reader.result
  must_change_password = false
  visibility           = "private"
}
