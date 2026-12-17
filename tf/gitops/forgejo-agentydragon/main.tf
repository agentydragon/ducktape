# Forgejo user-level SSH keys for the human `agentydragon` account.
#
# The account itself is created by normal OIDC login and is intentionally not
# managed here. This module only attaches per-host SSH public keys so git over
# SSH can authenticate as the user's Forgejo account.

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

data "forgejo_user" "agentydragon" {
  login = "agentydragon"
}

resource "forgejo_ssh_key" "host" {
  for_each = var.public_keys

  user = data.forgejo_user.agentydragon.login
  # Type and key data only: the registered keys carry no comment field.
  key   = join(" ", slice(split(" ", trimspace(each.value)), 0, 2))
  title = "${each.key}-forgejo"
}
