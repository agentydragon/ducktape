resource "random_password" "attendant_session_secret" {
  length  = 64
  special = false
}

resource "authentik_application" "attendant" {
  name              = "Attendant"
  slug              = "attendant"
  protocol_provider = authentik_provider_oauth2.providers["attendant"].id
  meta_description  = "Owner-operated Chrome desktop"
  meta_launch_url   = "https://attendant.allegedly.works/"
  open_in_new_tab   = true
}

resource "authentik_policy_binding" "attendant_owner" {
  target = authentik_application.attendant.uuid
  user   = tonumber(authentik_user.agentydragon.id)
  order  = 0
}

resource "kubernetes_secret" "attendant_oidc" {
  metadata {
    name      = "attendant-oidc"
    namespace = "attendant"
  }
  data = {
    ATTENDANT_ISSUER          = "https://auth.allegedly.works/application/o/${authentik_application.attendant.slug}/"
    ATTENDANT_CLIENT_ID       = authentik_provider_oauth2.providers["attendant"].client_id
    ATTENDANT_CLIENT_SECRET   = authentik_provider_oauth2.providers["attendant"].client_secret
    ATTENDANT_SESSION_SECRET  = random_password.attendant_session_secret.result
    ATTENDANT_ALLOWED_SUBJECT = tostring(authentik_user.agentydragon.id)
  }
}
