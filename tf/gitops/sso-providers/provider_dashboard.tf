# The native OAuth client uses PKCE and a strict loopback callback. The
# confidential browser client has its own issuer and callback.

resource "authentik_application" "dashboard_desktop" {
  name              = "Dashboard Desktop"
  slug              = "dashboard-desktop"
  protocol_provider = authentik_provider_oauth2.providers["dashboard_desktop"].id
  meta_description  = "Native GNOME client for AI quotas and card spending"
  meta_launch_url   = "https://dashboard.allegedly.works/"
  open_in_new_tab   = true
}

resource "authentik_policy_binding" "dashboard_desktop_access" {
  target = authentik_application.dashboard_desktop.uuid
  user   = tonumber(authentik_user.agentydragon.id)
  order  = 0
}

# The web UI is a confidential server-side client. The browser keeps only the
# short-lived signed session cookie; the OIDC tokens and client secret stay here.
resource "random_password" "dashboard_web_session_secret" {
  length  = 64
  special = false
}

resource "authentik_application" "dashboard_web" {
  name              = "Dashboard"
  slug              = "dashboard-web"
  protocol_provider = authentik_provider_oauth2.providers["dashboard_web"].id
  meta_description  = "AI quotas and card spending"
  meta_launch_url   = "https://dashboard.allegedly.works/"
  open_in_new_tab   = true
}

resource "authentik_policy_binding" "dashboard_web_access" {
  target = authentik_application.dashboard_web.uuid
  user   = tonumber(authentik_user.agentydragon.id)
  order  = 0
}

# ESO grants plaid-mcp access to this one Secret only, then mirrors it into the
# service namespace for the web process.
resource "kubernetes_secret" "dashboard_web_oidc" {
  metadata {
    name      = "dashboard-web-oidc-config"
    namespace = "authentik"
    annotations = {
      description = "OIDC client and session signing keys for dashboard web login"
    }
  }

  data = {
    client_id      = authentik_provider_oauth2.providers["dashboard_web"].client_id
    client_secret  = authentik_provider_oauth2.providers["dashboard_web"].client_secret
    session_secret = random_password.dashboard_web_session_secret.result
  }
}

moved {
  from = authentik_application.plaid_spend_desktop
  to   = authentik_application.dashboard_desktop
}

moved {
  from = authentik_policy_binding.plaid_spend_desktop_access
  to   = authentik_policy_binding.dashboard_desktop_access
}

moved {
  from = random_password.plaid_spend_web_session_secret
  to   = random_password.dashboard_web_session_secret
}

moved {
  from = authentik_application.plaid_spend_web
  to   = authentik_application.dashboard_web
}

moved {
  from = authentik_policy_binding.plaid_spend_web_access
  to   = authentik_policy_binding.dashboard_web_access
}

moved {
  from = kubernetes_secret.plaid_spend_web_oidc
  to   = kubernetes_secret.dashboard_web_oidc
}

moved {
  from = authentik_provider_oauth2.providers["plaid_spend_desktop"]
  to   = authentik_provider_oauth2.providers["dashboard_desktop"]
}

moved {
  from = authentik_provider_oauth2.providers["plaid_spend_web"]
  to   = authentik_provider_oauth2.providers["dashboard_web"]
}
