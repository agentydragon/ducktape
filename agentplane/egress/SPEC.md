# Agentplane egress proxy

The central proxy [watches policy and credentials](#resources-and-status),
authorizes outbound requests and substitutes credentials outside the Environment.
See the [design decision](docs/adr_environment_proxy_gateway.md).

## Configuration

The non-secret deployment contract is the required YAML file named by
`AGENTPLANE_EGRESS_CONFIG_FILE`. It contains the complete static settings, including `log_level`;
unknown keys and additional YAML documents fail startup. Static settings cannot be overridden by
per-setting environment variables or CLI flags. The history database URL is supplied separately by
the Secret-backed `AGENTPLANE_EGRESS_DATABASE_URL` input and is excluded from the YAML decoder.

The forward listener is configured by `forward.listen_address`, serving `forward.tls`, and a
`forward.auth` list naming `spiffe` alone, with its trust roots. These structured settings are
file-only. The sidecar names its central proxy as `proxy.address` (`host:port`) and its
`proxy.transport`: `mode: tls` with the CA file and `auth.mode: spiffe` with its certificate and key
files. Unknown fields, unsupported or duplicate modes, any other `forward.auth` mode and incomplete
credentials fail startup.

The proxy and sidecar read `read_header_timeout` and `idle_timeout` for their
HTTP listeners. The central proxy also applies them to HTTP served inside an intercepted CONNECT.
An active response can outlast the idle timeout. The sidecar bounds the CONNECT exchange with
`proxy.connect_handshake_timeout` and buffers at most `proxy.max_connect_refusal_body_bytes`
of a refusal for forwarding. An established tunnel can outlast its handshake timeout.

The sidecar uses Go's `http.Server` parser and `httputil.ReverseProxy` for ordinary HTTP requests.
Malformed request lines receive the standard `400` response without the sidecar refusal header;
headers over the configured limit receive `431` or the connection closes before a request reaches
the handler. These parser outcomes do not use a fallback parser. `CONNECT` remains an opaque tunnel
after a successful response, and HTTP upgrades are relayed as protocol switches.

## Identity

- The single forward listener requires mTLS and authenticates SPIFFE alone, trusting the Agentplane
  workload CA alone; a leaf of the cluster's internal CA naming a Runtime URI does not
  authenticate. It presents `spiffe://agentplane/egress-proxy`, issued by the workload CA
  with serverAuth. The sidecar's `proxy.transport.ca_file` holds the workload CA alone; it verifies
  this SVID and the service SVIDs behind workload and platform routes. Clients require clientAuth and
  the canonical URI `spiffe://agentplane/<namespace>/<name>/<credential-id>` of a `WorkloadCredential`.
  Plaintext and a connection without a client certificate are refused. A request carrying
  `Proxy-Authorization` is refused, whatever certificate the connection presented.
- Each SVID-authenticated request, including requests inherited through a CONNECT tunnel, checks
  the leaf's validity and EKU again and resolves it through the shared resolver
  ([how a verifier resolves a peer](../docs/workload_authentication.md#how-a-verifier-resolves-a-peer)):
  one scoped PolicyService lookup of the current registration, whose credential ID and URI must
  match, and for an owned record an accepted binding equal to its current one. An Environment's deletion
  timestamp or stop stage does not revoke an otherwise accepted credential: the runner may need to
  stay authenticated while it quiesces and seals final Session history. Revocation takes effect when
  the record is removed, with its Environment or on stop, or its binding is cleared or replaced.
  Replaced or stale credentials fail before policy evaluation. There is no cached identity.
- The resulting policy subject is exactly the record's Identity in the proxy's policy namespace
  (`rules_namespace`), read live and fenced on the UID the record names. Neither a
  certificate subject DN nor a caller-supplied header selects the subject, and the proxy does not
  read Pods or Environments for it. A bound record that names no Pod yet does not authenticate. An
  Identity's Pod is provenance, never its subject. A subject no binding names reaches no rule.
- A standing record, with no owner and no binding, authenticates its subject and proves no Pod:
  every replica presenting its SVID is the same caller, and decisions record no source Pod. No
  projected Pod token participates in authentication or credential substitution. Deleting the
  record revokes it.
- The retired `X-Agentplane-Workload-Token` header is discarded by both the sidecar and central
  proxy. It cannot select the authenticated subject or supply a destination credential.
- A copied SVID proves only the live record named by that SVID and, for a bound record, its current binding.
  Each request, including one inherited through a tunnel, repeats validity and live-state checks.

## Decision

### PostgreSQL

- PostgreSQL egress is enabled only when the central proxy has a complete `postgres` settings
  block and the Environment relay has a PostgreSQL listener. The listener carries a reserved CONNECT
  over the relay's workload SVID; it never dials that CONNECT authority.
- Client TLS must name the upstream host with SNI. The proxy authenticates the client using the
  declared credential's placeholder, and independently authenticates upstream using the Secret
  password. It accepts PostgreSQL protocol 3.0 and preserves the requested database, user and
  ordinary startup parameters; replication startup is refused. The client verifies the interception certificate and the proxy verifies the
  upstream certificate against its configured roots.
- A `postgres` rule grants one exact hostname, upstream port and login role, and a set of database
  names. The credential must be Secret-backed and declare `postgresPassword`. HTTP rules cannot
  grant PostgreSQL. If matching rules disagree about the port, credential or private-address
  permission, admission fails. The proxy resolves and pins the authorized destination and records
  its redacted admission before dialing. SQL operations are governed by the upstream role; the
  proxy does not inspect queries or log their contents.
- Each session owns one upstream connection. Revoking its Identity or matching grant, or changing
  the substituted credential, closes the session under the existing live-policy watch semantics.
  Separate cancellation connections use identity-bound random handles, never the upstream key.
  An encrypted database notification routes cancellation to the owning replica, which checks
  the live grant again and sends the actual key only over verified TLS to the pinned upstream.
  Cancellation is best-effort during a notification listener outage or while replicas use
  different interception CA keys. A cancel notification expires after its original budget,
  including time queued on the receiving replica. No cancellation key or credential is persisted
  in history. Drain gives PostgreSQL sessions a separate grace period before closing them, even
  if a query is still active.

- Exact configured first-party TLS authorities use opaque CONNECT after hop authentication.
  Each destination terminates TLS, resolves the workload SVID and applies its own authorization.
  Central cannot read these calls or assert their caller. Other destinations retain normal rules
  and credential substitution.

- [PolicyService](../policy/SPEC.md#reference-resolution) pins the Identity and
  ordered PolicySets by UID. Environments acting as one Identity share its egress
  grants. Missing sets leave other sets effective. Readers enforce
  [expiry](../policy/SPEC.md#expiry) during controller outages. A same-name
  replacement cannot inherit a [standing workload's credential](../docs/workload_authentication.md#standing-workloads).
- Hosts admit exact names, `*.` suffix wildcards (not their apex), or `*` for any public
  destination. A blanket `*` rule cannot set `credentialRef` or `clusterInternal`, enforced by
  both CRD admission and runtime parsing. It grants no credential substitution or private-address
  exemption; combine it with separate, destination-scoped credential/internal rules as needed.
  Authentication and a live binding are still required. No default or preset opts in.
- A rule matches a request when its hosts, methods, and paths all admit it. One matching rule in
  any egress policy of any of the subject's bindings is enough to admit the request; nothing matching
  refuses with `no-rule`. A CONNECT is matched on host alone; each request inside the tunnel is
  decided on its own.
- A credential is an `EgressCredential`: where its real value comes from, and every exact location
  it may be presented in. Its placeholder is `agentplane-credential-<name>`, derived from the
  object's own name and written nowhere, so one placeholder means one credential by construction.
  A rule selects a credential by UID. The live definition supplies its name and targets.
  Its source is exactly one of
  `secretRef`, preserving the central-held Secret behavior, or `kubernetesServiceAccount`, naming
  an account the proxy acts as on its own API server.
  Each credential reference carries an EgressCredential UID pin. The proxy substitutes only when
  that nonempty, nonzero UID matches the live definition. Missing pins and the zero UUID fail
  closed, even when the name resolves; `agentplane egress rules` omits presentation details for
  an unresolved pin.
- **A Kubernetes account is acted as by impersonation.** A `kubernetesServiceAccount` credential
  names a namespace and a ServiceAccount on the API server the proxy's own credential reaches. A
  named API server is the intended extension for remote clusters, not modelled for lack of a use
  case and additive when one appears. Its only target is `schemeToken` `Bearer` on
  `Authorization`. Like a credential of any source the proxy cannot read, one
  that breaks these rules is dropped from its index, so its placeholder is unknown and reaches the
  API server inert. A request it decides gets the
  proxy's own bearer for that server in place of the placeholder, read from its token file once
  per request, and `Impersonate-User: system:serviceaccount:<namespace>:<name>` beside it, in one
  decision: the proxy's bearer is never forwarded without that header. The API server adds the
  ServiceAccount groups itself; the proxy never sends `Impersonate-Group`, `Impersonate-Uid` or
  `Impersonate-Extra-*`. A request decided by such a credential that carries any `Impersonate-*`
  header of its own is refused with `impersonation-forbidden`. The bearer goes only to the
  configured local API server host and port over TLS the proxy verifies; plaintext, another
  admitted host or another port refuses with `credential-unavailable`. No token is minted or cached
  for the account. What the proxy may impersonate is its RBAC: `impersonate` on `serviceaccounts`
  in one accounts namespace. [Account use](../policy/SPEC.md#kubernetes-access)
  requires a rule naming its credential. GitOps binds roles to the account.
  Several Identities may independently hold that use grant. Revocation
  of a subject's use rule also ends that subject's active requests that depend on it. Other holders
  continue acting as the account. The account's own roles are revoked when their RoleBindings go.
  The decision records the impersonated account beside the subject, and the API server's audit log
  names the proxy as the original user.
- A **target** is a header and a parse of that header's value: `wholeValue` (the value entire),
  `schemeToken` (`<scheme> <credential>`, the scheme declared and compared case-insensitively),
  `basicUsername` and `basicPassword` (the halves of a `Basic base64(username:password)` payload),
  or `basicWhole` (a `Basic` payload that is the credential entire). A request **presents** a
  placeholder when some target's parse of some value of that header yields a component **equal** to
  it. A placeholder that is merely a substring of a component, or sits in a header or a shape no
  target declares, is not presented — it is neither detected nor substituted, and reaches the
  upstream inert.
- **`jsonField`** presents a placeholder as the entire string value of a declared top-level
  JSON object field. It is substituted only by the same credential-authorized host/method/path
  decision as header targets. Rebuilding uses JSON encoding, not text interpolation, and changes
  no other field's value. A body credential's route accepts only uncompressed UTF-8
  `application/json` objects up to 64 KiB; duplicate keys, malformed JSON, non-finite numbers,
  unsupported media/encoding and oversized bodies fail closed with `invalid-body` (unless the
  credential was presented through a declared header target instead). Nested paths, arrays,
  query parameters, substrings and arbitrary templates are not supported. Other requests keep
  their existing body handling. Body values and rewritten bytes are excluded from evidence and repr.
- Which of the matching rules decides is directed by the placeholder the request presents. A
  placeholder is known when some `EgressCredential` in the namespace has it, whether or not the
  subject is bound to an egress policy naming that credential. A request presenting a known placeholder is
  decided by a matching rule naming exactly that credential; when none does — the matching rules
  name no credential, or another one, or the request presents two — it is refused with
  `placeholder-unresolved`. A request presenting no known placeholder is decided by the first
  matching rule and forwarded as it came. Granting a subject a broader binding therefore only
  widens what it may reach; it never takes a credential away from a call that asks for one.
- Where several matching rules would decide alike — two naming the same credential, two naming
  none — the first in walk order is the one recorded: bindings by name, their
  egress policies as listed, their rules in order. The proxy uses the deciding rule's
  `clusterInternal` flag for address pinning. Among matches with the same routing and credential
  behavior, order determines which rule the decision log names.
- Hosts match exactly (case-insensitive) or by `*.` suffix, which never matches the apex. Path
  globs match the path without its query: `*` stays within one segment, `**` crosses segments.
- Substitution rebuilds each presented value around the real credential, through the same parse
  that found it, at every target the request presents it in and no others — so a placeholder the
  proxy recognised is never one it forwards. A value of that header the request sent alongside and
  did not present the placeholder in is forwarded untouched. A credential whose Secret or key is
  absent, or whose authenticated workload context is unavailable or unbound, denies with
  `credential-unavailable` rather than forwarding. No token source copies a raw
  `Proxy-Authorization` value and never appends `Authorization`; the declared target and exact
  placeholder presentation remain the only substitution authority.
- Nothing else is forwarded: no binding, no rule, an unproven token, a Pod that does not match,
  or any failure to reach the API server all refuse. A refusal is `403`
  (`502` when the proxy itself could not decide) with
  `X-Agentplane-Egress: {"source":"egress","reason":"<reason>"}`, where reason is one of `token-missing`,
  `token-rejected`, `pod-mismatch`, `no-binding`, `no-rule`,
  `placeholder-unresolved`, `credential-unavailable`, `impersonation-forbidden`, `invalid-body`,
  `protocol-rule-forbidden`, `protocol-content-encoding-unsupported`,
  `git-push-invalid-commands`, `git-push-unsupported-capability`, `git-push-ref-not-allowed`,
  `git-push-operation-not-allowed`, `git-push-fast-forward-unverified`,
  `address-forbidden`, `host-unresolved`, `unavailable`. Git protocol refusals with one of the
  encoding or push reasons also include a short plain-text explanation. The HTTP relay removes any upstream
  `x-agentplane-egress` response header: an upstream 403 is not a proxy refusal.
- The single diagnostic header matches the [refusal schema](diagnostics/refusal.schema.json).
  A workload CONNECT failure can include additional fields, for example
  `{"source":"egress","reason":"unavailable","stage":"destination-connect","cause":"connection-refused"}`.
  Locally generated sidecar refusals use `"source":"sidecar"` in the same header.
  Proxy-generated refusals also carry a human-readable text body based on the diagnostic; HTTP
  HEAD responses have no body. CONNECT clients may discard it. Stages are `policy-check`, `destination-resolution`,
  `admission-or-identity-check`, `identity-check`, `destination-connect`, and `client-handoff`.
  Causes are `unavailable`, `failed`, `connection-refused`, `timed-out`, `canceled`, or
  `network-unreachable`. These describe only the attempted tunnel setup, before the proxy returns
  CONNECT success; raw errors, resolved addresses and credentials stay out of the response. The
  sidecar forwards the central proxy's headers and strips them from service responses.

## Upstream address

- **An Environment can read its effective egress rules** with `agentplane egress rules`. The CLI calls
  `EgressRulesService.GetRules` through the local sidecar gRPC route on shared platform port 3130 (the launcher relay for
  VM guests). The shared gRPC listener uses the forward listener's authentication policy,
  certificate and trust roots. The sidecar establishes destination
  TLS through an exact opaque CONNECT route; the destination verifies the actual peer and live
  Environment credential. No caller header selects the subject.
  The response contains only the caller -- its Identity by name and current UID -- and its
  redacted rules: hosts, methods, paths,
  credential descriptions, placeholders and presentation targets, never Secret names, keys or
  values. Missing, ambiguous, invalid or stale credentials fail before reading rules; unavailable
  verification returns gRPC `Unavailable`. The response is an informational snapshot of the
  answering replica's enforcement index.
  Rules uses the shared native gRPC port 8081. With forward TLS configured, authenticated Rules
  calls require TLS on that same port. Probes and independently authorized operator methods use
  the same TLS gRPC server. Operator callers verify the proxy service SVID and retain their bearer
  audience/account policy; an Environment SVID never authorizes an operator method. Plaintext is refused.
- `agentplane guide /egress/index.md` and `agentplane guide /egress/credentials.md` read Markdown workflow guides from the shared guide service. Effective access comes from the live
  authenticated rules response.
- The admitted host is resolved by the proxy, never by the Environment. A host with any address that
  is not globally reachable unicast — loopback, private, link-local, carrier-grade NAT, multicast,
  reserved, and the IPv4-mapped IPv6 forms of those — is refused whole with `address-forbidden`;
  a literal address in place of a host is held to the same rule.
- **A rule may declare its hosts cluster-internal**, which lifts that refusal for private unicast
  addresses — and only for the rules that say so, never for loopback or link-local, which are the
  Environment's own interfaces rather than the cluster. It is how an in-cluster service is reached
  through the proxy at all; without it the guard refuses every Service address. A pin is keyed by
  host and port alone, so the check runs again on a cached address: one pinned for a rule that
  declared its host internal is not served to a rule that did not. A host that does not resolve is
  refused with `host-unresolved` (`502`).
- **The destination's own certificate is verified**, against a bundle the deployment supplies and
  not against the interception root, which the proxy issues rather than trusts. That bundle carries
  the public roots plus this cluster's CA, which is what lets a `clusterInternal` rule reach the API
  server; a destination it does not cover fails the connection rather than being carried unverified.
- The deployment rolls proxy replicas when the public or upstream trust ConfigMap changes. The
  normal bounded drain applies; requests still active at its deadline may be interrupted.
- The connection is made to the address that was checked: a name is resolved once per admission
  window (30 seconds) and every dial in it goes to that address, so a name cannot be re-pointed
  between the check and the connect. A dial for a target the gate did not admit is not made. An
  upstream connection is reused only for a request whose admission pinned the same authority and
  address.
- The operator may exempt networks from the reachability rule (`exempt_networks`); production
  exempts none.

## Resources and status

- The proxy depends on policy/watch sources and the decision history database. The integration app is a viewer of the
  same resources, never a participant: no part of a decision passes through it, so an app that is
  down or broken changes nothing about what an Environment may reach.
- The proxy watches policy sets, policy bindings, identities and credential definitions through
  PolicyService. It watches Kubernetes Secrets in the configured credentials namespace; it reads no Pods at all, in any namespace. The rules namespace may be one
  of the workload namespaces, and in both deployments it is the only one; the credentials namespace
  is separate, so a workload is never in a namespace holding the Secrets the proxy substitutes. The proxy's picture is kept equal to the API server's, and a
  rotated Secret is substituted from the next request on without a restart. An authenticated
  workload source is request context, not a Secret or another watched object.
- The proxy does not write binding status. PolicyService's opt-in binding diagnostics use the same
  rule parser and set resolution as the proxy. Missing or invalid sets contribute no egress rules;
  valid sibling sets still contribute theirs. The diagnostics represent the catalog. Only the
  proxy can verify credential substitution and access for a particular request.
- Admission requires a synced, healthy policy index and a confirmed history commit. Readiness
  requires both the index and admission writes to be available. Existing inspected CONNECT and
  HTTP/2 connections do not bypass per-request admission. API/watch changes are independently
  observed; this is not linearizable revocation.
- Termination refuses new connections and requests/streams while already admitted responses drain
  for a bounded period. Unfinished streams can be interrupted; requests are never replayed and
  TCP connections are never migrated.

## Decisions

- Decisions are admissions, not upstream completions. CONNECT and HTTP requests are distinct
  events correlated by connection ID, with event time and stable producer/event IDs. The IDs
  support correlation, not global causal order.
- A record carries names, never values. It has no path, for denied requests too: query
  stripping cannot protect secrets embedded in arbitrary paths. Bodies, headers, query strings,
  raw exceptions, and Kubernetes object payloads are not recorded. An unauthenticated attempt has
  no claimed identity; a recorded Pod UID is a snapshot, not a reference to a live object.
- Recent history is shared PostgreSQL state, not a per-replica ring. Replacing a proxy does not
  remove committed history. `ListDecisions` and `WatchDecisions` accept a ServiceAccount,
  unauthenticated requests, or `identity_uid` with the authenticated UID; another incarnation of a
  same-named Identity never matches. `at` is decision time.
- `WatchDecisions` opens with an `upsert` of each decision in the window, then `caught_up`; as the
  bounded window changes it sends added decisions as `upsert` and dropped ones as `removed`, each
  change followed by `caught_up`. Records are immutable and ordered by decision time and event ID;
  removals include expiry and capacity eviction. A quiet, healthy history feed repeats `caught_up`;
  a lost feed or failed history read ends the stream with `UNAVAILABLE`, and a drain ends it with
  `reconnect_required`. A reconnect starts with a fresh window, not a replay cursor.
- The `EgressAdminService` gRPC service, when enabled, serves `ListDecisions`, `WatchDecisions`,
  `WatchCredentials`, and `GetHealth`. A nonempty `admin_grpc_service_callers` enables the API and
  admits only those exact service SPIFFE IDs over mTLS. It requires the forward listener's TLS and
  SPIFFE client CA. Service callers gain no Rules, Identity or ServiceAccount authority. Bearers
  are rejected, including when combined with a certificate. Decision and credential watches
  revalidate the admitted certificate without a forced lease and end on expiry or proxy drain. Credential watches open with one upsert per credential and `caught_up`, then send upserts and
  UID-fenced removals; they end with `reconnect_required` on proxy drain, and fail when informer health is unavailable. Their protobuf contains only public descriptions, placeholders and presentation targets;
  it never exposes sources or Secret values. The standard gRPC health service beside it reports
  readiness (the empty service) and liveness (`livez`) to any caller.
- Responses contain at most 200 recent records by default, ordered by decision time then event
  ID, oldest first within that window. This is not a global causal or insertion order.
- Before forwarding HTTP or accepting CONNECT, the proxy waits for PostgreSQL to confirm commit of
  the redacted admission record. Opaque CONNECT waits before dialing upstream; intercepted CONNECT
  waits before acknowledging the client, then each inner request needs its own commit. The write
  budget includes pool wait. A failure, timeout or unknown outcome refuses the attempt without
  contacting the upstream. The proxy does not retry the admission or bypass history. A committed
  record may remain even when the upstream never receives the request.
- Denial records still use a bounded asynchronous queue with finite retry and shutdown budgets.
  Retries reuse event IDs and insertion is idempotent on event ID. The counters describe producer
  knowledge: an event without a commit acknowledgement may still have been committed.
- History is not tamper-evident auditing: the database owner can insert and delete records.
- `GetHealth` reports `decision_history`: accepted and acknowledged events, losses by overflow,
  unavailability, expiry and shutdown, write and cleanup failures, queue depth, whether the denial
  writer is running, and admission write health (`available`, absent before first result).
  A failed admission write promptly marks the replica unready. Periodic committed write probes
  leave no visible history entry and allow a replica to detect or recover from an outage without
  traffic. Liveness remains independent. History reads fail `UNAVAILABLE` rather than returning
  empty success or falling back locally; successful reads may still lag queued denials.
- Retention defaults to seven days and is a visibility bound: queries exclude expired records, and
  bounded indexed cleanup deletes them eventually. Database outages delay physical cleanup, not
  the visible time window.
- Schema changes are Goose-managed in the serving binary and run before it opens listeners. Goose
  serializes concurrent migrations. The [history baseline](README.md#decision-history) preserves
  earlier decisions without inventing Identity UIDs. A startup probe gates readiness, while old
  replicas may continue enforcing, so every migration must support writer overlap.

## Actions

Annotated methods form two Action groups: `GetRules` is `egress_rules`, and `ListDecisions` and `GetHealth` are
`egress_admin`, offered only where the admin API is mounted. On them, the actors that `service_delegation` names may
send a [delegation envelope](../docs/delegated_authorization.md) for a live Identity; the settings refuse other
methods. Such a caller reads its own rules, its own `identity_uid` decisions and the health. An Action Service
call with Action provenance and a current [Egress admin grant](../policy/SPEC.md#admin-grants) can use
`ListDecisions` for any supported decision scope. Otherwise a foreign decision scope is
`PERMISSION_DENIED`. The grant does not change the subject of `GetRules` or admit the watches.
The Action Service reads both APIs' reflection as itself. As itself it gets no admin method unless
`admin_grpc_service_callers` lists it.

## Replica scope

Replicas enforce from independent local watch views and drain independently.
Committed diagnostic history is shared; informational rule/binding observations are not a
cluster-wide acknowledgement. A source change is not deployed evidence: image publication,
GitOps gates and live rollout acceptance remain separate operational requirements.

### Live revocation

Each replica rechecks admission after DNS and the durable history write. Before forwarding, it
subscribes to local policy changes and checks again. An update concurrent with this last check
either affects admission or wakes the check on the newly admitted traffic.

Deletion or replacement of an observed Identity incarnation, loss of a granting rule, and a known
binding's `expiresAt` trigger re-evaluation of active CONNECTs and requests. The proxy closes an
intercepted CONNECT that loses its host grant. If the tunnel remains authorized, the proxy resets
only the affected HTTP/2 streams. HTTP/1 requests and upgrades use a dedicated client connection
while in flight, so the proxy closes that connection on revocation. Opaque first-party CONNECTs
depend on the observed Identity and their configured authority. Their destinations authorize the
traffic inside them.

A surviving grant keeps the flow open if it permits the same forwarding, including the pinned
address, credential substitution and impersonation. Binding name and rule position are immaterial
to this check. Kubernetes RBAC changes inside the API server and changes to a WorkloadCredential
registration or leaf certificate validity are outside the live policy watch. New requests still
repeat the SVID checks.

Rechecks run on watch notification and on local binding timers, including during a watch outage.
An unavailable policy view still fails closed for admission under the existing watch-health rules.
Active traffic can use the last observed policy for at most `stale_policy_cutoff` after the
first watch failure. A known grant expiry or a revocation can end access sooner. Repeated failures
and overlapping outages share one deadline until all watches recover. A fresh snapshot clears
its feed's failure; once healthy, the proxy cancels the cutoff and resumes normal admission.
At the deadline, the proxy aborts still-active streams and connections through the same path as
revocation. Recovery does not reopen aborted connections. A quiet, healthy watch does not age out.

PolicyService currently rechecks open watches every five seconds to recover from missed database
notifications. A delivered notification triggers an immediate re-read. The proxy re-evaluates
when its local policy view updates and schedules local expiry from the binding's `expiresAt`.
Operators set that expiration when granting the binding. The shared production freshness policy
for capability use across services remains an architecture decision.

The [revocation test settings](internal/proxy/testdata/revocation.yaml) specify these test
budgets. To override the file, set `AGENTPLANE_EGRESS_REVOCATION_TEST_CONFIG_FILE` for the test
to a readable path in its execution environment.

- `policy_change_bound` defaults to five seconds. Two independently watched replicas share
  one deadline starting before the rule update, and a separate deadline starting before the Identity
  deletion. The test requires the idle impersonated Kubernetes watches to end at both ends and
  the replicas to refuse new traffic within each deadline. It checks that an equivalent grant
  keeps a watch streaming on the same HTTP/2 tunnel and that Identity deletion closes opaque CONNECTs.
- `known_expiry_bound` defaults to two seconds after the fixture binding's `expiresAt`. An idle
  CONNECT must close within that window during a watch failure. `binding_lifetime` sets the
  expiry the test puts on that binding, and `setup_timeout` bounds fixture readiness and the
  initial watch response.

The serving test runs the production watch readers with a Kubernetes-shaped upstream. Production
latency depends on watch delivery, local clock accuracy and replica scheduling. These tests
establish fixture bounds. Deployed worst-case latency and any partition cutoff remain open.
Notification bursts can coalesce to the latest observed view.

## What the proxy does not decide

- **Only HTTP(S).** Substitution reaches declared header components and exact declared JSON
  fields only. A placeholder elsewhere — a query parameter, an undeclared body field, another
  envelope — is inert and reaches the upstream unsubstituted. In particular, a URL-borne
  credential would travel through logs and referrers and is never substituted.
- **Intercepted gRPC uses the same header target model.** A TLS gRPC client through the real
  sidecar presents its initial metadata as HTTP/2 request headers; a `wholeValue` target on
  `x-buildbuddy-api-key` substitutes the placeholder before the upstream sees it. The black-box
  test (`test_interactive_grpc_before_eof`) drives a bidirectional Build Event Service-shaped
  stream through the built proxy: several messages, upstream trailers, a client deadline and a
  client cancel, each reaching the upstream. The client trusts the interception CA, the proxy
  verifies the upstream TLS certificate, and neither leg uses mTLS.
- **Only a JSON request body is held for the decision.** A request whose headers declare anything
  but an uncompressed `application/json` body is decided from its headers and its body streams to
  the upstream as it arrives, so an interactive stream such as plaintext gRPC inside a tunnel works
  (`TestInteractiveH2AndH2CTrailersCredentialAndCancellation` in `internal/proxy`). A refusal of such a request
  is sent once its body has been read.
- This proves local Bazel, remote-cache/execution, BES, and BuildBuddy API clients whose credential
  is request metadata. It does **not** make `bb remote` credentialless: the CLI authenticates its
  local Remote Runner control RPC with the metadata, then also serialises the API key into the
  Bazel command run on a BuildBuddy-hosted runner. That runner is outside this proxy, so a
  placeholder arrives there unsubstituted. The remote-runner boundary and candidate rewrite are in <docs/buildbuddy_remote_auth.md>.

## Sidecar platform routes

- The sidecar's local platform listener routes exact gRPC service prefixes to configured upstreams.
  Agentplane routes establish verified destination TLS through the central proxy's opaque CONNECT
  tunnel and present the workload SVID. The proxy authorizes the tunnel; each destination independently
  authenticates that certificate and authorizes its methods.
- The relay drops caller `authorization`, `proxy-authorization` and
  `x-agentplane-workload-token` metadata. SVID routes add no Authorization metadata; other application
  metadata, deadlines and statuses pass through. There is no bearer fallback after a TLS failure.
- Explicit plaintext routes remain available for destinations such as Alloy telemetry. The legacy
  plaintext transport can optionally read a configured token file per call; a missing configured
  token refuses `UNAVAILABLE`. Agentplane service routes use the certificate transport.
- Unknown services fail with `UNIMPLEMENTED`. Each configured route keeps one independent upstream gRPC
  connection, so a failing route does not take down the listener or other routes. With no routes, the
  sidecar opens no platform listener. While an RPC is active, the sidecar sends an
  HTTP/2 keepalive ping after 60 seconds without transport activity and gives its acknowledgement
  10 seconds. It sends no pings without an active RPC. A silent transport failure ends the affected
  call; later calls reconnect through the same route connection and use the service's current
  endpoint. Runner commands are never replayed by the sidecar.
- Route receivers accept active-call keepalive pings no more often than every 30 seconds: Gateway
  control, History ingress, and Alloy OTLP gRPC. They do not permit pings without an active RPC.
- An unexpected exit of the shared platform listener, HTTP proxy, or readiness listener makes the
  sidecar unready and stops the process. Its other listeners close before the process exits.
