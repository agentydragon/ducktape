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

resource "random_password" "budget_ledger" {
  length  = 48
  special = false
}

resource "forgejo_user" "budget_ledger" {
  login                = "budget-ledger"
  email                = "budget-ledger@allegedly.works"
  password             = random_password.budget_ledger.result
  must_change_password = false
  visibility           = "private"
}
