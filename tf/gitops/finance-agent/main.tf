# Retain the Forgejo service identities after migrating the repository to GitLab.
# Keep the provider configured so Crossplane can destroy the old repository,
# collaborators, webhook and Secrets before we remove the Secret write grants.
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

resource "random_password" "finance_agent" {
  length  = 48
  special = false
}

resource "forgejo_user" "finance_agent" {
  login                = "finance-agent"
  email                = "finance-agent@allegedly.works"
  password             = random_password.finance_agent.result
  must_change_password = false
  visibility           = "private"
}

resource "random_password" "finance_agent_flux_reader" {
  length  = 48
  special = false
}

resource "forgejo_user" "finance_agent_flux_reader" {
  login                = "finance-agent-flux-reader"
  email                = "finance-agent-flux-reader@allegedly.works"
  password             = random_password.finance_agent_flux_reader.result
  must_change_password = false
  visibility           = "private"
}
