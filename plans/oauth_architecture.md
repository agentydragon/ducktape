# OAuth and identity work

[Console authority and retained history](../haku/console/docs/agent_authority.md) ·
[Console backlog](../haku/console/TODO.md) ·
[Browser boundaries](../haku/console/docs/oauth_browser_surfaces.md)

## Haku product sequence

1. **H1 · Connected Agents.** Extend the [Operator-scoped API](../haku/console/identity/agent_routes.py)
   and trusted settings UI with client metadata, scopes, binding generation and
   reconnect history. Use canonical joins. Treat display data as untrusted.
   Show only provable registration provenance. Inactivity cannot establish disconnect.
2. **C1 · Simplify live identity joins** once H1 exposes their cost and before
   lifecycle mutations depend on them. Evaluate the [schema changes below](#authority-schema).
3. **H2a · Revoke and disable.** Scope public controls to the Agent. Distinguish
   revoking one binding/grant from disabling the Agent and all usable bindings.
   Cover Operator ownership, API, UI, audit and negative tests.
4. **H2b · Rename.** Atomically replace the globally unique normalized name.
   Add append-only history only if needed. Release retired names by default.
5. **H2c · Tombstones.** Define deletion, cleanup and reconnect history UI
   after revoke, disable and rename semantics settle.

Scope every read, event, cache and mutation by canonical Operator and applicable
Agent/binding. Recheck lifecycle state at commit. Reject stale or superseded
bindings. Keep tokens, secrets and raw OAuth data out of responses, logs,
traces and test artifacts.

### Authority schema

Review one forward migration from the [0138 baseline](../haku/console/migrations/versions/0138_final_schema.py)
with focused invariant tests. Preserve static Agent, grant and tool-call history.

- Move required display name and normalized unique key onto Agent. Remove
  deferred `AgentNameReservation` ownership cycle. If enrollment returns, Allow
  creates a draft. Exchange must prove the same Operator before binding.
- Evaluate replacing `ClientSoftware` with immutable client ID and optional
  display-name snapshot on interaction/grant. Leave software registration
  to FastMCP. Drop speculative DCR/CIMD provenance, write-only hashes and
  unused icon fields where safe.
- Keep Agent, binding and grant distinct. Preserve Agent-level controls
  until disable/delete semantics settle. Remove only redundant triggers.
  Retain ordinary constraints, one active binding, same-Agent predecessors
  and cross-row security rules.

## Independent work

- **R0 · Rollout compatibility.** Before coupling config, server and static
  frontend again, test current/next combinations in CI over one rollout
  window. Ship readers before writers, API additions before UI consumers
  and removals after the final old consumer. Test that failed readiness
  leaves a serving replica. On 2026-07-14 new config reached the old image
  first and `Recreate` left no serving replica.
  [Vocabulary rules](../haku/console/README.md#vocabularies-across-a-roll)
- **S1 · Typed roles.** Split [incoming and exchange config](../mcp_infra/authentik_auth/config.py)
  per consumer into discriminated models. Separate MCP, identity and delegated
  scopes, credentialed facades and identity-preserving exchange. Narrow via
  `match` or `isinstance`.
- **S2 · Browser login.** Extract shared Authlib/Starlette behavior from Haku
  and Props where identical. Migrate [Study Casino](../study_casino/store.py)
  from username authority to local UUID and verified issuer/subject.
- **I1 · Authentik ownership.** Inventory providers, applications and
  controllers. Give each shared mapping one owner and check drift. Check each client's
  [registration choice](../docs/mcp_remote_auth.md#client-identity) against
  issuer metadata and allowed callbacks. [Kubernetes integration](../cluster/docs/mcp_oauth_authentik_notes.md).
- **Airlock.** Migrate remaining grants separately. Keep [provider connections
  and token custody](../airlock/README.md) separate from MCP approval and execution.
  Test intended credential routes and reject anonymous provider initiation.

## If public MCP enrollment returns

- **D1.** Gate public registration and enrollment with rate limits and
  transaction quotas. DCR registers software only. Require Operator-authenticated
  enrollment separately from browser login and downstream connections.
- Keep issuance and exchange policy in Authentik. Let FastMCP own discovery,
  client metadata, PKCE, redirects, callback, codes, protocol TTLs and bearer
  checks. Guard mounted MCP routes directly. FastAPI dependencies cover
  parent routes. Keep browser sessions and CSRF in the web app, escaped
  product templates and interaction expiry in Haku. Isolate pinned private
  FastMCP APIs in one adapter.
- Check local lifecycle at access and refresh. Surface transient storage or
  network faults as retryable failures without invalidating grants.
