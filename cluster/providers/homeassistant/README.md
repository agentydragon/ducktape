# Home Assistant Crossplane provider

One namespaced `Installation` reconciles an HA instance, including its local owner,
HTTP settings, time zone, location and token consumers. Its `ProviderConfig` references
the owner's password in the installation namespace, the in-cluster `serverURL` and
the public UI `clientID` (a URL with trailing slash). Only administrators trusted
with the owner's credentials should configure these resources.

## Adoption

Start with `managementPolicies: [Observe]`. Check `status.atProvider` for the owner ID,
pending onboarding steps and drift. The controller authenticates, but does not configure
HA or write token Secrets in this mode. If login fails or the authenticated user isn't
the owner, fix the credentials; the provider never replaces or transfers ownership.
Before enabling `[Observe, Create, Update]`, remove other writers, including the
onboarding Job and token CronJob. Deletion leaves the HA installation and Secrets intact.

On a blank installation Create makes the first local user. Reconciliation resumes from HA's
remaining onboarding steps. HTTP settings are compared on the declared fields only.
After a restart the provider promotes a matching active pending config; it stops on
a conflicting pending config. Location comes from a local Secret with `latitude` and
`longitude` keys. Omitting the reference leaves location alone.

Each token names a client and a local output Secret (key `token`). Omit `readOnlyUser`
for an owner token. Otherwise the named local login is dedicated to the provider: it
enforces local-only read-only membership and sets a random password when minting.
The provider checks the token's user ID and client name before adoption. A missing or
rejected token causes replacement of the matching long-lived token; a network error or
a valid token with the wrong identity blocks reconciliation instead. Removing a token
from the spec stops managing it without revoking it.

Run `bbr test //cluster/providers/homeassistant/...` to exercise reconciliation and
the bootstrap and adoption test. The API registration and ProviderConfig scaffolding
are adapted from Ducktape's Attic provider and Crossplane's provider template (Apache 2.0).
