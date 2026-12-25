@README.md

## Provider boundary

Attendant core must remain provider-independent. Adding a platform or changing its API should require only provider code and deployment configuration.

- Put platform hosts, login URLs, account and connection names in deployment configuration. Enforce per-caller grants for connections, methods and paths at an external gateway. Keep those rules out of Attendant.
- Keep authentication exchanges, session checks and page interactions in provider modules. Reuse the authenticated fetch path for proxied requests. A new consumer or a different set of permitted endpoints should be a configuration change.
- Core owns browser and profile lifecycle, provider installation, generic request dispatch, caller authorization, cancellation and observability. Introduce a generic capability when needed. Deny access when a provider omits an optional capability.
- Exercise core with synthetic providers. Test real platform behavior alongside the provider. Check that a new provider can use the interface without adding a special case to the service.

## HTTP forwarding

Keep the proxy transparent. Check the dedicated fetch credential and reject ambiguous request targets before dispatch. Forward status, content type and body bytes without inspecting the payload, validating JSON, or reserializing data. Consumers own response schemas and interpretation. Providers should only inspect traffic when the platform requires it for authentication or session management.
