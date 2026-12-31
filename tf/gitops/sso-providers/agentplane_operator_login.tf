# Publish only the identity pair. The staging Identity has a separate Workspace
# because GitLab waits for this Workspace, and GitLab hosts the Identity provider image.
resource "kubernetes_secret_v1" "agentplane_actions_operator_login" {
  metadata {
    name      = "agentplane-actions-operator-login"
    namespace = "authentik"
  }

  data = {
    issuer  = local.agentplane_actions_issuer
    subject = data.authentik_user.agentydragon.uid
  }

  lifecycle {
    precondition {
      condition     = data.authentik_user.agentydragon.uid != ""
      error_message = "The Actions operator must have an authoritative Authentik UID."
    }
  }
}
