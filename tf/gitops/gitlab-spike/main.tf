# Keep provider authentication until OpenTofu has removed the spike resources.
data "kubernetes_secret_v1" "bootstrap_token" {
  metadata {
    name      = "gitlab-bootstrap-token"
    namespace = "gitlab-spike"
  }
}

data "kubernetes_secret_v1" "forgejo_admin" {
  metadata {
    name      = "forgejo-admin-password"
    namespace = "forgejo"
  }
}

provider "forgejo" {
  host     = var.forgejo_url
  username = data.kubernetes_secret_v1.forgejo_admin.data["username"]
  password = data.kubernetes_secret_v1.forgejo_admin.data["password"]
}

provider "gitlab" {
  base_url = "http://gitlab-spike-webservice-default.gitlab-spike.svc:8181/api/v4/"
  token    = data.kubernetes_secret_v1.bootstrap_token.data["token"]
}

# The retirement plan needs the random provider for its existing state entries.
provider "random" {}
