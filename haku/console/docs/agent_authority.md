# Canonical Agent authority

The Console owns canonical Operator and Agent identity for its browser-managed Agent catalog. The
browser login remains at `/auth/*`; `/api/agent-enrollment/agents` lists Agents for the authenticated
Operator and permits profile changes only for eligible Agents. Static Agent rows are history: their bindings are
revoked.

Alembic revision `0141` is the forward-only database baseline. The retained identity graph is:

```text
Operator -> IdentityAnchor -> OidcIdentity
Operator -> Agent -> AgentNameReservation
Agent -> CredentialBinding -> AuthorizationGrant | StaticCredential
```

## Durable identity rules

- `Operator`, `Agent`, and authority-bearing relationships use local immutable UUIDs. An exact
  verified `(issuer, subject)` identifies an OIDC identity; the configured Authentik trust domain
  determines how that identity maps to an Operator. Username is presentation only.
- OAuth `client_id` describes client software or registration metadata. It is never the Agent,
  Operator, grant, or credential binding.
- Every Agent has a normalized non-empty display name, globally unique by its normalized key. The
  name is presentation owned by the canonical Agent; it is never a credential or identity key.
- A `CredentialBinding` owns credential kind, generation, predecessor, and lifecycle. An OAuth
  `AuthorizationGrant` owns client software, authorizing identity, scopes, and token-family evidence.
  OAuth reconnect creates successor bindings instead of mutating Agent identity. Static credential
  rows remain only as immutable history; no runtime path creates or rotates them.
- An Agent stores a nullable `access_profile_id`. The deploy catalog validates profile IDs; a
  profile is an identity label only and does not enable tool execution, auto-approval, or a
  Console-held server.

## Credential boundary

Client-side credential deletion is generally invisible to Haku. `last_seen_at` is observation, not
connection state, and must not be treated as an implicit revoke or disable signal. Postgres, Valkey
for generic consumers, Kubernetes Secrets, and their backups/admin readers are the accepted private
credential boundary. Extra application encryption is optional defense-in-depth, while tokens,
codes, secrets, callback queries, and raw OAuth forms must never enter logs or API models.
