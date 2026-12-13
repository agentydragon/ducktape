# MCP edge

The standalone `mcp-edge` binary is the external MCP endpoint and Connection/OAuth authority. It
owns its PostgreSQL schema, serves the operator [`ConnectionService`](api/connection/connection_service.proto)
over gRPC and HTTP/JSON, and, when OAuth is configured, serves `/mcp` and the OAuth protocol routes.
It calls the Action Service over gRPC with its own service SVID (or a projected workload token where
`actions_token_file` is configured) and a method-scoped, Connection-backed Identity delegation.
The Action Service keeps upstream MCP linkage and CIMD, but does not serve external `/mcp`, OAuth,
or ConnectionService endpoints.

The HTTP listener serves the `/v1/` ConnectionService facade, `/mcp` and OAuth routes, plus
`GET /healthz` and `GET /readyz`. The generated facade registers against the in-process
ConnectionService; its wrapper runs the same admission interceptors without a loopback RPC call.

For a failed Action or an unknown execution outcome, `get_action_result` and direct Action tools
return `isError: true` and structured content containing `request_id`, `state`, and the retained
execution `error` object when present. These are the same error details included in the text
fallback and caller-authorized Action receipt; clients can inspect them without parsing text.
An unknown outcome still requires inspecting effects before requesting another execution.

## Identity claims

With `identity_claims.mode: "on"`, the edge registers a PolicyService claim for each bound Connection.
Its `spiffe://agentplane/mcp-edge` SVID owns the claim under kind `connection` and the Connection ID.
PolicyService refuses deletion of the Identity pinned by `bound_identity_uid` until unbind, even when
every grant is revoked. The grant's original Identity records consent history. The enrollment's caller
Identity records pending consent, which `Activate` rechecks at exchange. Neither creates a claim.

- Register before the row commits: consent activation (new Connection, or reconnect to another Identity) and
  operator rebind. A dead incarnation refuses the bind (`Identity is missing or no longer current`); an unreachable
  PolicyService refuses it `UNAVAILABLE` (fail closed). Other calls never touch PolicyService.
- Release after the commit that drops the old incarnation (rebind, reconnect, unbind), and after a failed commit
  for the claim just registered. A failed release is logged; the sync repairs it.
- `SyncClaims` runs at startup and every `identity_claims.sync_period_seconds`: it lists `external_connection`
  after opening the sync stream and replaces the edge's claims with that set. A bind holds the read side of a
  process-wide lock from its register to its commit; a sync holds the write side, so a sync never sweeps a claim
  whose row is about to commit. Multiple replicas each sync their own view; each sees every committed row.
- `mode: "off"` makes no claim call. All three `identity_claims` fields are required in both modes.
- Roll: the manifest and the image roll separately. A new pod with the new manifest on the old image crash-loops
  (unknown key), and one with the new image on the old manifest fails validation (required key); the rolling update
  keeps the old pods serving until the image carrying the setting rolls, which the operator accepts.

## Identity storage rollout

[Migration 7](migrations/mcp_edge/00007_typed_identity_references.sql) copies each stored name and UID
into a nullable text and UUID pair. A check requires both fields together. The migration fails if a
document cannot round-trip exactly or if any legacy ServiceAccount consent remains. Preserve that
history before retrying. Never resolve a historical account or Identity name to its current occupant.

During a rolling upgrade, the previous binary can still write JSONB. Triggers synchronize the old
and new fields in either direction, and constraints reject disagreement. Roll back by restoring the
previous binary with the upgraded database.

Migration 8 (`migrations/mcp_edge/00008_retire_identity_jsonb.sql`) is gated on the rollback window:
before applying it, every supported rollback binary must use the typed name and UID pairs. The v7
binary does so; integration coverage starts its migration set and exercises Connection reads and
updates on the v8 schema. Do not roll back below v7 after migration 8 applies.

Migration 8 locks the three tables and refuses to proceed if any of the four retired caller columns
contains consent, if any of the three JSONB Identity documents differs from its typed pair, or if a
document equality constraint or typed pair completeness constraint is absent or unvalidated. It then
drops all seven JSONB columns, the three document equality checks, the legacy caller checks,
synchronization triggers and functions, and `mcp_identity_document`. It retains
`bound_identity_complete`, `original_identity_complete` and `caller_identity_complete`, which keep
each typed name and UID present or absent together.

## Agent guides

`get_guide()` reads the workflow index; request `/actions/session_delegation.md` before launching
child Sessions, or another path only when needed. This generic read-only tool needs no shell,
HTTP client or execution environment and remains available when the Action catalogue cannot be read.
It creates no Action request and grants no authority. The guide is returned as `{path, markdown}`
in structured content with the same JSON text fallback.

The edge and CLI read the shared docs service; use `list_actions`, `get_action` and
`get_action_policy` for current operations, schemas and permissions. The MCP initialization
instructions point to the guide reader, while detailed workflows stay out of standing context.

## Authority

The MCP edge's admission gate protects the nine `ConnectionService` methods with the configured
operator OIDC issuer. Native gRPC and the HTTP facade both require one valid operator bearer.
When `rpc_tls.client_ca_file` and `operator_services` are configured, the listener admits only those
service SVIDs as an additional peer check. Calls still require a valid operator bearer, which supplies
the operator authority. Certificate-only calls, other service SVIDs and all delegation metadata are
refused. `Health.Check`, `Health.List` and `Health.Watch` remain registered on the TLS listener;
kubelet probes use the HTTP health routes. The gate
re-verifies the bearer for a watch and requires the same operator. Its drain context ends active watches
and refuses new protected calls. Each MCP request resolves its issued bearer through
the current grant and Connection binding. Consent and operator rebind choose a live Identity from
PolicyService and pin its exact Kubernetes UID. Resolution checks that UID through PolicyService; an
unavailable, deleted or replaced Identity refuses the request. The operator-facing picker also
requires a current Identity watch.

For each admitted Action RPC the edge either presents its `spiffe://agentplane/mcp-edge` service SVID,
pinning `spiffe://agentplane/actions` as the server, or sends the audience token named by
`actions_token_file`; `actions_tls.ValidateCaller` refuses both at once. It adds typed Connection ID, grant
ID and effective Identity provenance. The edge resolves the external
bearer against its live grant and Connection binding and checks the exact Identity UID before
dispatch. Action middleware separately admits the configured edge actor, accepts typed Connection
provenance only on explicitly configured methods, and validates the effective Identity; it does not
re-resolve the edge's grant or Connection. The delegation IDs do not grant authority by themselves.
The edge does not request or cache tokens for other ServiceAccounts. It rechecks the grant, binding
and Identity on each call and every five seconds while a stream is active; revocation latency is
bounded by that interval plus the direct UID lookup. The operator watch bounds waiting for each
stream write to clear transport backpressure at five seconds; an exceeded bound ends
`DEADLINE_EXCEEDED`. An idle drain sends `reconnect_required`; a drain during a write ends that
stream without another frame. This bound does not guarantee when a queued frame reaches the peer.
Tool arguments never name the caller Identity.

## Deployment contract

`AGENTPLANE_MCP_EDGE_CONFIG_FILE` names the complete YAML settings file. It is the only environment
input for static settings; `AGENTPLANE_MCP_EDGE_DATABASE_URL` is read explicitly from the PostgreSQL
Secret and is not part of the file model. `actions_target` is the internal Action Service gRPC
endpoint; `docs_url` is the internal static docs service HTTP base URL, and `docs_timeout_seconds` bounds reads. `policy_service` is required: the PolicyService
endpoint and mutual-TLS caller (the edge's SVID) that supply live Identities. `actions_tls` verifies the Action Service SVID and can also present the edge's service
SVID. When that client certificate is configured, `actions_token_file` must be absent; there is no
bearer fallback if the certificate is unavailable. Otherwise, `actions_token_file` selects a
mounted projected Action audience token. Staging configures the edge's service SVID and has no Action
audience token mount.
`operator_oidc` requires the
issuer, audience, JWKS URI and token profile used by the app's operator tokens. `oauth` is an
optional typed inline object for synthetic deployments. Staging instead sets `oauth_file` to the
provider-owned settings file projected from the existing Authentik Secret, keeping its user and
provider bindings in Terraform. Inline and file-based OAuth settings cannot be combined. When both
are absent, the Connection API remains available and external protocol routes are absent. The
provider settings' `upstream_client_secret_file` names the separately mounted OAuth client Secret
file. `rpc_tls` is required and configures the gRPC listener's `listen`, `cert_file` and `key_file`.
Staging serves it on `0.0.0.0:8443`. The HTTP listener (`http_port`: the facade, `/mcp`, OAuth, health and metrics)
defaults to `0.0.0.0:8081`. Setting `operator_services` requires `rpc_tls.client_ca_file`; those exact service
SVIDs are checked in addition to the operator OIDC bearer. A configured client CA also requires a nonempty
`operator_services` allowlist. The HTTP health routes map `GET /readyz` to the empty gRPC health service and
`GET /healthz` to `livez`; gRPC health is also available on the TLS listener. Readiness requires PostgreSQL,
its notification listener and a synchronized live Identity view.

The published image is `agentplane-mcp-edge`, built from `//agentplane/mcp_edge:service_image`.
The same binary embeds Goose migrations and applies them before serving. `mcp-edge --migrate-only`
uses the same lifecycle for explicit initialization; both modes read `AGENTPLANE_MCP_EDGE_DATABASE_URL`.

## Connection and OAuth storage

The MCP edge owns Connection and external OAuth state in its `mcp_edge` database. Its serving
tables are independent of the Action Service database. Actions migration 9 retired the old copies
after the operator approved deleting their eight historical records, and the Actions baseline refuses a
database that still holds them. Reverting the Actions image cannot restore the deleted rows: recover
only by restoring a pre-drop Actions backup into an isolated database and copying out the needed state.
Never overwrite new writes in either live database, and never restart the retired integrated
Connection/OAuth writer. Actions still owns upstream MCP server linkage and OAuth token state for
configured Actions.

The operator accepts database-stored secrets without application-level encryption; issued opaque
tokens are stored only as hashes.
