# Authentik audits

- Set minimal explicit `grant_types` per OAuth2 client. Check the
  [shared provider map](sso-providers/providers.tf) for entries falling back
  to `null` and audit standalone `authentik_provider_oauth2` resources.
  Verify plans and live token flows, including desktop refresh.
- Audit internal `authentik_application` resources for `meta_hide = true`.
  Start with [Agentplane actions](sso-providers/provider_agentplane_actions.tf)
  and [OTLP](alloy-otlp-bearer-token/main.tf). Verify only launcher visibility
  changes and user-facing apps stay visible.
