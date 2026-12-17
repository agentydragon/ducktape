# Operator sessions and Action federation

## Implemented boundary

The app's existing routes remain unchanged. Its browser cookie now contains only a signed random
256-bit session handle. `operator_browser_session` in the **app database**, not the Action database,
stores [pending login attempts](../app/internal/auth/session/store.go) keyed by OAuth state.
Each attempt holds a nonce, PKCE verifier and expiry. After login, typed columns hold the
verified issuer, stable `sub`, display username, and (only when Action federation is
configured and the access token's lifetime is known) the access token, its expiry and the refresh
token. Check constraints keep a row from holding part of a login. ID tokens are not retained.
Neither identity nor OAuth/token material is encoded in the cookie. The row key is a SHA-256 digest
of the handle.

The table and its expiry index originated in the app's Alembic history. The Go app runs its
embedded Goose migrations before workers or HTTP serving begin. The baseline creates the current
schema or adopts a completed version-2 Goose database without changing its rows. Earlier databases
must first be upgraded with the previous image. The Action schema is unchanged.
Existing signed-payload cookies are deliberately invalid after rollout: log in again. Replicas
must use the same app database, OIDC configuration, public origin, and session signing secret.

Login requires a verified signature, the exact configured issuer, a single audience naming the
login client (string or singleton list), a matching `azp` when present, and valid state/nonce/expiry.
Pending login expires after at most ten minutes. Authentication rotates the handle, deletes the
pending row, and consumes all OAuth state. A login then lasts until the mounted `app-config` YAML's
`oidc.session_idle_seconds` (default a day) pass without a request presenting it, and at most
`oidc.session_max_seconds` (default a week) from login; token lifetimes do not bound it. The row's `expires_at` is the earlier
of the two deadlines, and the cookie lasts until the absolute one. A request moves the idle deadline
only when it would move by more than five minutes, so the idle timeout holds to within that and a
burst of requests costs one row write. A request never waits on the row's lock to move it: while
another transaction holds the row, a later request moves it instead.

The login asks for `offline_access`, so Authentik issues a refresh token beside its ten-minute access
token. When an exchange needs the access token and it expires within `oidc.token_renew_before_seconds`
(30 seconds by default), the app renews it
with the refresh token and stores the new tokens, holding the session row's lock across the renewal:
Authentik rotates the refresh token on every use and refuses the one it replaced, so a second replica
renewing with it would lose the session. Under the lock it re-reads the row first, and uses a token
another request or replica renewed meanwhile as it is. Each exchange counts as activity, so a stream
renewing its upstream token keeps the session alive up to the absolute deadline. A refused renewal
deletes the session and answers 401 `operator_reauthentication_required`; the SPA then logs in again,
silently while the Authentik session lasts. An access token without a known future expiry is
discarded; federation then returns 403 `operator_reauthentication_required`. Browser login alone does
not require an access token.

Requests presenting one session run concurrently, on one replica or several: none holds its row while
its handler runs. Each reads the row before its handler; before its response headers go out, it writes
what the handler changed in a short transaction that locks the row and applies the change, key by key,
to the payload as it is then, so a concurrent request's change stands. The renewal above is the only
lock held across a call upstream, and only a request writing the row waits for it. A write that finds
the row gone is dropped and the cookie cleared, so no request revives a session ended meanwhile. Of
the callbacks completing one pending login, only the first replaces its row; any other, and one
overtaken by a logout, answers 401 and creates nothing. Logout deletes the entire row; cookie replay
then fails on every replica. Deleting a row also invalidates that session administratively.
Expired rows are rejected immediately and deleted on access; successful logins additionally clean
up expired rows. There is no background retention scheduler. Backups may retain expired credentials:
restrict DB/backup access accordingly. The database and its backups now contain credentials; use the
existing encrypted storage and restricted app DB role, not a read-only analytics role. No new
encryption-key service is introduced.

Cookies remain HttpOnly, SameSite=Lax, and Secure with the `__Host-` name on HTTPS. Unsafe
session-authenticated requests, including logout, require an **exact** same-origin `Origin` header;
missing, trailing-slash, and foreign origins fail. Kubernetes-token callers keep their separate
non-ambient authentication and never enter the operator Action path. Responses are `no-store`,
except where a route states its own `Cache-Control`: Electric shapes are `private, no-cache`, stored
but served only after a request the app authorizes. The Go app uses structured JSON `slog` and does
not install HTTP request access logging. MCP callback failure metadata identifies
`LinkageService.CompleteCallback` without exposing an Action Service URL, callback state, code, or
provider error details.
Already-admitted requests are not retrospectively cancelled by logout; revocation gates the next
request. An Action facade watch under `/upstream/actions/v1/` is bound to the operator session row:
deleting the row notifies every replica, and the stream ends at its own row's deletion or expiry.
Upstream account disablement
is not polled: the browser identity lasts until its idle or absolute deadline. In Authentik 2026.8.2's
source the refresh grant checks the client and the refresh token (unexpired, unrevoked), not the
application's policy bindings, and a refresh token outlives the Authentik session it came from; the
Action target's policy, evaluated at every exchange, is what withdraws Action access sooner.

## Why the browser holds a handle and not a token

The boundary above is a choice against two alternatives a future author would reasonably
reach for, so the constraints that decided it are recorded here rather than re-derived.

**What is implemented** is a token-mediating backend: the browser gets an opaque signed
handle, the operator's access token stays in `operator_browser_session`. It costs a session
row read on every request, and it makes the credential ambient, so CSRF has to be answered
explicitly — which is what the exact same-origin `Origin` requirement on unsafe requests is
for. It buys two things no self-contained token offers. Nothing a script can read is a
credential, so an XSS cannot exfiltrate something that outlives the page; and revocation is
immediate, because deleting the row ends the session on every replica at the next request.

**Rejected: the browser holds its own JWT.** There is a standard mechanism for this that
needs no token-minting code from us — Authorization Code with PKCE against a _public_
client, the SPA talking to Authentik directly — and in an app starting from scratch it is
the obvious shape. It loses here because it undoes the paragraph above rather than
extending it: the token becomes exfiltrable by any XSS, and revocation degrades from
immediate to lifetime-bounded. It is also not a configuration tweak.
`tf/gitops/sso-providers/provider_agentplane_staging.tf` provisions a `confidential` client
whose only redirect URI is this app's `/auth/callback`, so a browser-held token means a
different client type and a second identity path beside the one that exists.

**Available, if a bearer is ever wanted: mint a short-lived RPC token from the session.**
One cookie-authenticated call trades the handle for a short-lived token the browser then
sends in RPC metadata. The handle stays the root credential, exposure is bounded to that
token's lifetime rather than the session's, RPC calls stop reading the session row, and
validation can move to the edge — Envoy's `jwt_authn` filter is in `cilium/proxy`'s build.
What it costs is a second credential lifetime to reason about, and a token in a header is
readable by script for as long as it lives, where a `__Host-` HttpOnly cookie never is.
This would be a third credential shape, not a reuse of either existing one: it is neither
the browser session handle nor the client-credentials-with-JWT-assertion exchange the
Action federation path uses below.

**None of this is a property of the transport.** Connect over `fetch` sends the session
cookie today for the same reason a REST call does, and bearer-versus-cookie is a header
decision Connect, gRPC-Web and REST carry identically — so an RPC transport choice neither
constrains nor is constrained by this. The transport decision is recorded separately in
<thread_view_sync.md> § RPC transport and generation.

## Explicit configuration required before deployment

**Staging GitOps wiring:** `tf/gitops/sso-providers/provider_agentplane_actions.tf` provisions the
Action-only Authentik target and its policy binding. The app's non-secret `oidc` and
`action_federation` sections are authored in `cluster/cdk8s/agentplane/staging.py` and rendered as
the mounted `app-config` YAML. The Action Service's `operator_oidc` JSON remains Git-owned in its
existing federation ConfigMap and is read through the Action Service's existing settings input.
Terraform still owns the
Authentik provider and the credential-bearing Secrets, but does not render this configuration. This
is configuration, not a credential or evidence of a successful live exchange. Never mount a shared
BFF operator bearer, forward a workload token, or invent a BFF signing authority.

The existing Haku hostexec Authentik pattern is the supported exchange shape:
`grant_type=client_credentials`, `client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer`,
and the current operator's login access token as `client_assertion`. No client secret is sent to the
exchange target. This is not RFC 8693 token exchange. Each request creates a fresh exchange client;
there is no mutable application-global operator-token cache.

To opt in, set the app's `action_federation` section in its mounted `app-config` YAML with these
fields. The same YAML's `oidc.issuer` configures the login provider and `oidc.public_base_url`
configures the app's public origin; the client ID, client secret, and session signing secret remain
Secret-backed runtime inputs. Token profiles default to Authentik; the pins below are descriptions, not
deployable defaults:

- `exchange: {token_endpoint: …}` for the staging Authentik provider boundary, where `token_endpoint` is
  Authentik's shared HTTPS token endpoint (loopback HTTP is accepted for tests only); `direct: {}` only
  when the login token already has the target issuer, audience, and subject format. Deprecated form:
  `mode: exchange|direct` plus a top-level `token_endpoint`.
- `service_url`: canonical Action Service base URL; use a trusted internal route or HTTPS.
- `login_jwks_uri`: pinned JWKS URI for the configured `oidc.issuer` login provider.
- `login_profile`: `TOKEN_PROFILE_AUTHENTIK` (default) or `TOKEN_PROFILE_DEX`; selected by reviewed configuration,
  never inferred from a presented token.
- `scope`: the exact reviewed federation scope set; no proxy-outpost `ak_proxy` scope by default.
- `target.issuer`: exact per-provider issuer of the new Action-only federation target.
- `target.audience`: that target's OAuth client ID, also required as `azp` for Authentik.
- `target.jwks_uri`: its pinned HTTPS JWKS URI.
- `target.profile`: the target issuer's access-token profile, `TOKEN_PROFILE_AUTHENTIK` by default.
  Configure the login and Action providers with the same Authentik `sub_mode`, so the exchanged
  token preserves the login token's subject. This is an identity-continuity invariant, not an
  operator authorization list.

Set the Action Service's `operator_oidc` YAML key to
the same `issuer`, `audience`, `jwks_uri`, and `profile` pins as the app's `target`. Authentik's target
application policy decides who can obtain the target token; the Action Service does not maintain a
second subject list.
Partial/invalid configuration fails startup. A configured app federation without OIDC login also
fails startup. Changing Authentik's target policy changes who can exchange without a configuration
rollout; existing short-lived target tokens remain valid until their normal expiry.

The Authentik target must explicitly trust only the Agentplane login provider through
`jwt_federation_providers`, use the same `sub_mode` as that provider, use a short token lifetime, and emit signed RS256 access tokens with
`iss`, `sub`, `aud`, `azp`, `iat`, and `exp`. The shared resolver enforces these pins with its existing
30-second clock-skew allowance and five-minute JWKS cache. The target application's Authentik policy
is the operator admission boundary; the Action Service only accepts a valid token issued for its
target audience. Configure network reachability for BFF-to-token/JWKS/Action and Action-to-JWKS
explicitly. No live cluster change or live-provider claim-mapping validation was performed here.

The isolated testing issuer is Dex, not Authentik. Its pinned
[v2.45.1 token implementation](https://github.com/dexidp/dex/blob/v2.45.1/server/oauth2.go#L249-L250)
issues access tokens using its ID-token claim builder, which
[omits `azp` for a single audience](https://github.com/dexidp/dex/blob/v2.45.1/server/oauth2.go#L363-L367).
The explicit `dex` profile permits this absence while still rejecting a supplied mismatched
`azp`. Both profiles require RS256, a pinned issuer/JWKS, a single string audience equal to the
configured client, a nonblank subject, and valid integral `iat`/`exp`. Multiple audiences and
cross-client Dex grants are not supported. Authentik's required `azp` contract is unchanged,
including for Haku and MCP enrollment callers. The profile logic lives in
[`agentplane/identity/operator/verifier.go`](../identity/operator/verifier.go) for the Action Service and MCP edge,
and in [`agentplane/app/internal/federation/verify.go`](../app/internal/federation/verify.go) for the app.

To activate Dex, first deploy app and Action Service images supporting the profile, then set
`login_profile`, `target.profile`, and Action Service `profile` to `TOKEN_PROFILE_DEX` in
the testing federation ConfigMap. Do not change staging's Authentik profile. Direct federation
also requires the retained token's issuer, audience and subject to match both sides; selecting
a profile does not grant a different caller access or bypass the Action Service's verification.

Before declaring staging acceptance, validate the real target's subject continuity and token claims
with Rai and a denied operator. Do not grant a second account merely for the test; the two-operator
identity-continuity case remains covered by signed offline fixtures. The signed mock tests prove our
request composition, verification, and audit continuity, not the deployed Authentik policy. The BFF
verifies the retained upstream access token matches the current session's **issuer and subject**,
then verifies the exchanged token has the same subject. Authentik authorizes the exchange; the Action
Service independently verifies the resulting token and records its actual target issuer/subject in
the existing Decision issuer field.

## Staging GitOps subject proof and rollout

### Authoritative subject mode (configuration proof, not live token observation)

The login and target application policy bindings are Authentik-managed (currently Rai alone).
Display names never enter authorization. Both providers explicitly
use `sub_mode = "hashed_user_id"`, which makes the same Authentik user's `uid` the `sub` claim on
both sides of the exchange:

- `data.authentik_user.agentplane_operator.pk = tonumber(authentik_user.agentydragon.id)` selects
  the already-managed account by primary key. The pinned
  [Terraform provider v2026.2.0 data source](https://github.com/goauthentik/terraform-provider-authentik/blob/v2026.2.0/pkg/provider/data_source_user.go#L149)
  calls `CoreUsersRetrieve(pk)` and its `mapFromUser` exposes API `uid` and `uuid` without deriving
  either. The [resource schema](https://github.com/goauthentik/terraform-provider-authentik/blob/v2026.2.0/docs/resources/provider_oauth2.md)
  supports the selected `sub_mode` value. No lookup by username is used for authorization.
- In the cluster's pinned Authentik 2026.2.1,
  [IDToken.new](https://github.com/goauthentik/authentik/blob/version/2026.2.1/authentik/providers/oauth2/id_token.py#L108)
  assigns `hashed_user_id` to `token.user.uid` directly. Native provider federation preserves the
  same database user, so the exchanged token retains the source `sub`; no provider-specific mapping
  or UUID derivation is needed.
- [Native provider federation](https://github.com/goauthentik/authentik/blob/version/2026.2.1/authentik/providers/oauth2/views/token.py#L414)
  finds the source AccessToken only within `jwt_federation_providers`, verifies its signature,
  and assigns its database user to the grant. The pinned implementation also calls
  `__check_policy_access` with that user: the target has a matching Rai-only Authentik application
  policy binding. This corrects the earlier documentation's assertion that target policy is skipped;
  Authentik, not the Action Service, decides whether the exchange is permitted.
  `create_client_credentials_response` calls
  `IDToken.new` for that user and the **target** provider. `to_access_token` stamps target `azp`;
  `IDToken.new` stamps target audience, issuer, `iat`, and `exp`.
- `jwt_federation_providers` names only the existing Agentplane login provider; external JWT
  federation sources are explicitly empty. The one-minute target uses the existing signing
  certificate, not an invented signing key. `openid` is its only property mapping/scope.
  Confirm the deployed certificate/JWKS still uses RSA/RS256 before live acceptance; the
  application and service fail closed for another algorithm.

Terraform binds the managed Authentik users to the target application, but does not serialize their
`uid` or `uuid` into Action Service runtime configuration. No credential-bearing plan or state
output, user token, password, or signing private key is needed in review. If the policy binding lookup
fails, reconciliation must fail; there is no placeholder fallback. Account deletion/recreation changes
the identity; review it as an Authentik authorization change. Future Authentik/provider upgrades must
preserve this source contract or update and revalidate the subject mode.

### Distribution and ordering

1. The `authentik-tf` Kustomization's health check waits for the `sso-providers` Terraform resource. The module
   creates the Authentik target, its policy binding, and credential-bearing Secrets. The
   `agentplane-action-federation` ConfigMap is a reviewed, non-secret resource in the Actions
   Kustomization; it contains only the two verification/federation JSON objects, **no target client
   secret, user list, or shared operator bearer**.
2. Action Service depends on the Terraform layer and Reflector for the Secrets it consumes. It reads
   `operator_oidc` from its required, Git-owned YAML settings ConfigMap and runs its embedded
   migrations before serving requests or starting workers. The required ConfigMap reference keeps
   pods from starting until the Actions Kustomization has delivered it. Reloader rolls both consumers when the
   configuration changes.
3. The app depends on the Action Service and retains its existing database, OIDC client, and session
   signing Secret. Its `action_federation` and static `oidc` settings come from the mounted
   `app-config` YAML; OIDC credentials remain Secret-backed runtime inputs. Existing ConfigMap and
   Secret reloader annotations restart the app when either changes.
   This federation configuration does not set replica counts; the control-plane deployment plan
   handles them separately. Runner ingestion supports replicas through database leases and shared
   event delivery.
4. Use app and Action Service serving images that include this implementation; each applies its
   embedded migrations during startup, before serving. Existing Flux image markers and policies
   remain enabled. Do not enable this configuration on the previous `5686ff8` app image (it lacks
   persistent sessions/federation). Existing cookies require a new login. The App's embedded Goose
   migration creates `operator_browser_session` and its expiry index; no separate DB or
   signing-secret rotation is introduced. Replica-profile changes are tracked separately in the
   control-plane deployment plan.

The BFF already reaches Action on the destination Pod port 8080, and Action admits it separately
from the workload proxy. Both now reach the public Authentik origin on host/remote-node TCP 443,
restricted by `serverNames: [auth.allegedly.works]`. This is end-to-end TLS SNI enforcement, not TLS
termination or a new proxy credential. See [Cilium's SNI policy](https://docs.cilium.io/en/v1.18/security/policy/language/#limit-tls-server-name-indication-sni)
and [the cluster's Gateway identity precedent](../../cluster/docs/cilium_network_policy.md).
The cluster enables Envoy/Gateway API and retains Cilium's default L7 proxy. A bare FQDN selector
cannot reach these node IPs with the current CIDR match mode. There is no world/all-egress rule.
DNS stays on the existing kube-dns endpoints/53; JWKS paths are pinned in each verifier, not enforced
by L7 HTTP inspection of encrypted TLS. A different Gateway/DNS/L7-proxy setup requires revalidation.

### Live acceptance after merge/reconciliation

- Confirm the Terraform resource and both Flux layers are ready, configuration ConfigMap references
  resolved, the intended image revisions running, both Action and app migrations healthy, and the
  app started successfully. Inspect status, not secret payloads or a credential-bearing Terraform plan.
- Verify public discovery/JWKS issuer and RS256 metadata against the configured login and target
  pins. Verify Hubble shows the BFF token/JWKS and Action JWKS connections admitted; a TLS connection
  with a different SNI on the same gateway must be denied. Do not weaken egress if this fails.
- Log in as Rai using the existing browser Authentik session. Through the normal UI, review a pending
  non-auto-allowed fixture Action with harmless arguments, approve it, and confirm the durable Decision
  records the target issuer and the managed user's uid subject.
  Deny a second fixture and confirm no executor dispatch. The exact `echo` fixture can auto-allow:
  choose a harmless fixture outside that bounded auto-allow path, not a production side effect.
- Confirm an existing non-authorized account cannot enter Agentplane or obtain a Decision. Do not add
  a second allowed user just to validate. Wrong issuer/audience/subject, two independent operators,
  and exchanged-subject mismatch are additionally covered by signed offline tests, not simulated live
  with copied tokens. No token, code, cookie, or credential-bearing request goes into logs/review.
- Log out, confirm old-session review access fails, and repeat login after expiry/restart. A service
  restart must retain the existing session's database authority; expiry/logout must not be undone.

## Offline validation

- `//tf/gitops/sso-providers:format` and `:validate`: real `rules_tf` formatting and schema validation
  using the repo-pinned Terraform/provider mirror, backend-free.
- `//cluster/validation:test_flux_build` and `:test_cluster_integration`: full offline Flux/Kustomize
  manifest rendering and dependency/health-check validation.
- `//agentplane/app:test_settings`: application Settings environment parsing and OIDC source coexistence.
- `//agentplane/action_service/cmd:config_test`: Go service Settings and catalog validation.
- `//agentplane/action_service/cmd:integration_test`: Go startup, workload and MCP execution, and OAuth edge composition.
- `//agentplane/app:test_action_api`, `//agentplane/action_service/internal/rpc:unit_test`, and
  `//agentplane/action_service/internal/rpc:integration_test`: signed app-federation flows, Go operator-token
  claim verification, and operator-only Action Service admission.
- `//agentplane/identity/operator:operator_test`, `//agentplane/app/internal/federation:unit_test`, and
  `//agentplane/app/internal/auth:session_integration_test`: strict shared verification, independently
  selected login/target profiles, serialized login-token renewal, and the signed OIDC login/session
  lifecycle across replicas.

Run through `bbr`/CI only. There is no parallel copied-literal HCL/manifest contract test: those
assertions detected edits rather than executing federation. Synthetic Settings JSON also did not
prove a real provider issued the target token. The Git-owned ConfigMap supplies both verifiers' pins;
the provider subject mode, Authentik policy, and network restrictions above remain explicit
configuration review obligations.

These checks cannot prove a real provider issued the expected subject, that the Git-owned
configuration reached both processes, or that Cilium admitted the actual TLS path. The live
acceptance above remains required even when every offline target is green.

## Failures are distinguishable and fail closed

- No browser session: 401. A workload caller asking for Action review: 403 with
  `operator_session_required`.
- Federation absent: 503 with `detail.code=operator_federation_not_configured`.
- Expired session: 401, re-login. An expired access token with no refresh token, or a refused
  renewal (which also deletes the session): 401 with `operator_reauthentication_required`, re-login.
  No retained access token: 403 with the same code.
- Token/session or source/target subject mismatch: 403 with `operator_federation_identity_mismatch`.
- Signature/issuer/audience/azp/expiry/required-claim rejection: 403 with `operator_federation_token_invalid`.
- Signing keys unusable with no HTTP failure to report: 503 with
  `operator_federation_verification_unavailable`.
- Exchange response rejected by the OAuth client or malformed: 502 with
  `operator_federation_exchange_failed`.
  These are intentionally fixed public codes; provider bodies/exceptions and tokens are not returned.
- An HTTP failure against either provider's JWKS, the token endpoint, or the Action Service re-raises
  with the upstream status (503 when no response arrived) and
  `detail={method, url, upstream_status, error_type}`; the URL is stripped of credentials, query,
  and fragment, and no body or token is echoed.

There is still one Action authority. Operator list/detail/decision receipts show the same request
view as the submitting caller.

## Evidence targets

- `//agentplane/app:test_action_api`: signed login, request-bound exchange, independent destination
  verifier, durable decisions, two app instances with distinct DB connection pools sharing PostgreSQL,
  callback on another replica, two operators with distinct subjects and no local subject mapping,
  logout replay rejection, wrong issuer/audience/expiry/subject rejection, real MCP single dispatch,
  and login-token renewal through the app, refused renewal included.
- `//agentplane/app/internal/auth:session_integration_test`: server-side PKCE/state, stable subject, idle and absolute
  expiry, logout and strict same-origin mutations, rejected signed login claims/signatures, state/nonce mismatch, handle
  rotation and callback replay; `//agentplane/app/internal/auth:unit_test` keeps the Kubernetes caller boundary.
- `//agentplane/action_service/internal/rpc:unit_test` verifies signed operator-token claims, including
  arbitrary subjects and rejected issuer/audience/azp/expiry/subject/signature combinations;
  `//agentplane/action_service/internal/rpc:integration_test` verifies operator-only HTTP and RPC admission.
- `//agentplane/action_service/internal/store:store_integration_test` preserves nested credential-looking
  arguments and results identically for owner, operator, and service-reader projections; the API
  integration tests cover each principal's read scope and shared receipt.

The single human-authored `decision_note` is shared unchanged with caller and operator through
canonical polling/BFF projections; a policy Decision carries its reason instead. There is no
private human-note path. [Caller cancellation](../action_service/README.md#cancellation) is available
before dispatch claim; the operator/BFF surface has no cancellation override. Approval Web Push is
handled by the app API (`/push/*`) and its separately served frontend worker (`/sw.js`); only the Event & Notification Hub is
deferred.
