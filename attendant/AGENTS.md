@README.md

## Provider boundary

Attendant core must remain provider-independent. Adding a platform or changing its API should require only provider code and deployment configuration.

- Put platform hosts, login URLs, account and connection names, and credential assignments in deployment configuration.
- Keep API paths, request allowlists, authentication exchanges, session checks, page interactions and response parsing in provider modules. Keep consumer-specific interpretations in the consumer.
- Core owns browser and profile lifecycle, provider installation, generic request dispatch, caller authorization, cancellation and observability. Introduce a generic capability when needed. Deny access when a provider omits an optional capability.
- Exercise core with synthetic providers. Test real platform behavior alongside the provider. Check that a new provider can use the interface without adding a special case to the service.
