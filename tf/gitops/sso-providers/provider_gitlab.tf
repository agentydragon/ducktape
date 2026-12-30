# GitLab's OIDC subject uses Authentik's stable user UID; the GitLab module
# reads the same UID from the reflected identity Secret before linking it.

resource "authentik_application" "gitlab" {
  name              = "GitLab"
  slug              = "gitlab"
  protocol_provider = authentik_provider_oauth2.providers["gitlab"].id
  meta_description  = "GitLab source hosting"
  meta_publisher    = "GitLab"
}

resource "authentik_policy_binding" "gitlab_agentydragon" {
  target = authentik_application.gitlab.uuid
  user   = tonumber(authentik_user.agentydragon.id)
  order  = 0
}

# The chart consumes `provider`; the Terraform GitLab module consumes the
# actual stable subject and account attributes from the same reflected Secret.
resource "kubernetes_secret_v1" "gitlab_oidc" {
  metadata {
    name      = "gitlab-oidc"
    namespace = "authentik"
    annotations = {
      "reflector.v1.k8s.emberstack.com/reflection-allowed"            = "true"
      "reflector.v1.k8s.emberstack.com/reflection-allowed-namespaces" = "gitlab"
      "reflector.v1.k8s.emberstack.com/reflection-auto-enabled"       = "true"
      "reflector.v1.k8s.emberstack.com/reflection-auto-namespaces"    = "gitlab"
    }
  }

  data = {
    provider = yamlencode({
      name  = "openid_connect"
      label = "Authentik"
      args = {
        name               = "openid_connect"
        scope              = ["openid", "profile", "email"]
        response_type      = "code"
        issuer             = "https://auth.allegedly.works/application/o/${authentik_application.gitlab.slug}/"
        discovery          = true
        client_auth_method = "query"
        uid_field          = "sub"
        client_options = {
          identifier   = authentik_provider_oauth2.providers["gitlab"].client_id
          secret       = authentik_provider_oauth2.providers["gitlab"].client_secret
          redirect_uri = "https://gitlab.allegedly.works/users/auth/openid_connect/callback"
        }
      }
    })
    subject  = data.authentik_user.agentydragon.uid
    username = data.authentik_user.agentydragon.username
    email    = data.authentik_user.agentydragon.email
    name     = data.authentik_user.agentydragon.name
  }
}
