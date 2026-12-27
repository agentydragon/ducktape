# Home Assistant Crossplane provider

Each namespaced resource has its own reconciliation status and management policies:

- `Installation` handles onboarding and the declared settings of one server.
  Set `ownerDisplayName` to allow first-owner creation on a blank server. On an
  existing server the controller verifies the owner and resumes pending onboarding.
  It never replaces or transfers ownership.
- `User` manages a dedicated local-only, read-only login by `username`.
- `LongLivedAccessToken` manages one `clientName` and writes key `token` in the
  local Secret named by `secretName`. Set `owner: true` or `userRef.name` pointing
  to a User in the same namespace with the same provider config.

The provider config specifies `serverURL`, the public UI `clientID` (a URL with
trailing slash), `ownerUsername` and a password Secret in the resource namespace.
Only administrators trusted with these credentials should configure resources.

## Adoption

Start each resource with `managementPolicies: [Observe]`. Check readiness and
`status.atProvider` for identity, pending steps and drift. Observe authenticates
but does not configure HA or write token Secrets. Remove other writers before
enabling `[Observe, Create, Update]`. Deleting a resource leaves HA and Secrets intact.

Declare only the settings to manage. Omit `timeZone`, `locationSecret` (a local
Secret with latitude and longitude), or any field under `http` to leave that value
alone. For example, `http: {ipBanEnabled: false}` changes only IP banning. HA replaces
the HTTP document on writes, so the provider copies unmanaged fields from the
current configuration. After restart it promotes a matching active pending
configuration and stops on a conflict.

The controller checks the token holder ID and client name before adoption. A
missing or rejected token triggers replacement for that client only. A network
error or valid token with a different identity blocks replacement.

For a managed reader, set `User.spec.forProvider.passwordSecretRef` to
`{name: reader-login, key: password}` in the same namespace. Use a dedicated,
stable Secret. Omit the reference to observe an existing login without
managing its password. Creating a login or minting a reader token requires it.

With Update enabled, the User controller sets the password on adoption and
when the referenced Secret version changes. HA does not expose passwords,
so status records only the applied Secret name, key and resource version.
To correct an out-of-band password change, update the Secret. Token repair
waits for the User to apply that version, signs in as the reader and checks
its identity before revoking a stale token. It never changes the password.

## WebSocket compatibility

Bazel runs `internal/haws/generate.py` against the pinned Home Assistant package
to generate Go requests for access-token authentication and every command used
by the controller. The generator reads HA's private decorator metadata. When
upgrading HA, check the generator and the wire-format test together. Optional
fields use pointers to distinguish omission from false, zero or an empty list.
Core updates expose only managed options. The nested HTTP document stays a map
so existing settings survive replacement.

Run `bbr test //cluster/providers/homeassistant/...` for reconciliation, bootstrap,
repair and adoption tests. The API registration and ProviderConfig scaffolding
are adapted from Ducktape's Attic provider and Crossplane's provider template (Apache 2.0).
