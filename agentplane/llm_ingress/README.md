# Agentplane LLM workload ingress

This is the authenticated Environment-facing hop in front of the existing LiteLLM deployment. Its runtime is a Go binary; Python models remain for deployment
authoring and the runner-facing model-config contract. Inference HTTP and native ModelConfig gRPC
share one TLS HTTP/2 listener for Environment and backend callers. Environment requests arrive through an exact-origin
sidecar route over opaque proxy CONNECT; the listener resolves the verified Runtime SVID against the
live accepted credential before deriving its Identity and optional Pod. Backend peers present service
SVIDs from explicit method allowlists. Certificate and bearer combinations are rejected, and a failed
certificate never enables another authentication mode. Caller identity headers are never trusted.
Only inference requests forward provider-native traffic to LiteLLM with one server-held virtual key.

The forwarded byte body, status, error body, and streamed chunks are not translated. Verified
identity is attached through LiteLLM's documented `x-litellm-spend-logs-metadata` JSON header
(the deployed `tana-litellm-proxy` image, `tana/litellm_proxy/BUILD.bazel`, layered on the
`litellm_upstream` pin in `devinfra/bazel/oci.MODULE.bazel`). That version consumes the header
(`_get_spend_logs_metadata_from_request_headers`) in its common request setup used by both native
`/v1/messages` and `/v1/responses`, including their streaming paths. The authoritative metadata
object is:

```json
{
  "agentplane.identity": "...",
  "agentplane.identity_uid": "...",
  "agentplane.environment_uid": "..."
}
```

`attribution` maps literal output keys to verified caller fields, each a `claim` (`VERIFIED_CLAIM_` + `NAMESPACE`, `SERVICE_ACCOUNT`,
`POD_NAME`, `POD_UID`, `IDENTITY`, `IDENTITY_UID`, `ENVIRONMENT_UID`, `SESSION_ID`, `STEP_ID`, `ATTEMPT_ID` or `ATTEMPT_NO`). Identity callers have no `namespace` or
`service_account` claims; only a delegated central-sampler call has a `session_id`, `step_id`, `attempt_id` or `attempt_no`. A field the caller lacks is omitted, never sent empty. The default includes a verified `environment_uid` for an Environment runner, independent of its Pod or VM. It sends available caller and Session fields as `agentplane.*` JSON members in
`x-litellm-spend-logs-metadata`. Staging also configures
the `litellm.metadata.spend_logs_metadata.agentplane.*` W3C baggage members, which
LiteLLM places on its normal request span before the upstream call. For example, a custom
JSON field can be configured as:

```yaml
attribution:
  json_headers:
    - name: x-litellm-spend-logs-metadata
      fields:
        - key: agentplane.pod_name
          claim: VERIFIED_CLAIM_POD_NAME
  baggage:
    - key: litellm.metadata.spend_logs_metadata.agentplane.pod_name
      claim: VERIFIED_CLAIM_POD_NAME
```

`attribution.headers` entries set one plain `x-` header per verified claim, for headers LiteLLM reads
directly. For example, `{key: x-litellm-session-id, claim: VERIFIED_CLAIM_SESSION_ID}` makes the Langfuse exporter report the
Session on each trace (it writes `session.id` from that header; the JSON and baggage members only become
`litellm.metadata.*` span attributes). The ingress removes a caller's copy of each configured plain or JSON header, logs a warning naming it, and counts it in `agentplane_llm_ingress_caller_attribution_headers_stripped_total{header}`.

`attribution.strip_headers` lists further caller headers to remove from every request, as lowercase tokens, such as
`x-litellm-trace-id`. LiteLLM reads that header before `x-litellm-session-id` to choose a request's trace and Session,
and its other session headers (`x-<vendor>-session-id`, Codex `session-id` and `thread-id`, `x-session-id`) too. It
is warned about and counted like the configured headers. It covers headers only: a request body's `metadata.session_id`
reaches LiteLLM untouched. Known open paths: [agentplane/TODO.md](../TODO.md).

Keys are literal, including dots and case. The ingress removes caller copies of configured
JSON headers and all caller baggage, then constructs the configured values from its
authenticated principal. It preserves trace context headers so the request stays linked
to its caller's trace.

Incoming LiteLLM metadata/customer/agent headers and Agentplane/Environment/Pod/Agent/Thread (including legacy Sandbox) identity
headers are removed before this object is stamped. Request bodies remain provider-native and are
never identity evidence; a caller's body `metadata`, Agent, Session, Pod, or Environment fields cannot
replace the server-stamped object.

The LiteLLM virtual key is sent only on the internal LiteLLM hop. It is never logged, placed in
errors, returned to callers, or mounted into a runner or harness container. Ingress does not call
TokenReview or admit Kubernetes bearers.

The `rpc` setting uses the shared listener schema: `listen_address`, serving `tls`, and `spiffe`
roots. Both are required, so a listener without client trust fails validation instead of starting an
unauthenticated receiver.

The complete non-secret service settings, including `log_level`, come from the required YAML file
named by `AGENTPLANE_LLM_INGRESS_CONFIG_FILE` and checked against [`config.proto`](config.proto). Static
settings have no per-setting environment or CLI overrides; unknown keys, including the retired
`resolve_workloads_via_policy_service` and `kubeconfig`, are logged and ignored, and additional YAML documents
fail startup. The server-held LiteLLM virtual key is supplied separately through the Secret-backed
`AGENTPLANE_LLM_INGRESS_LITELLM_KEY` environment input; a `litellm_key` in the settings file is ignored.

The required `policy_service` block (mutual TLS to the Policy Controller) supplies live Identities through
`WatchIdentities`, with a read-through `GetIdentity` on a miss. An SVID whose
`WorkloadCredential` (in an `allowed_service_account_namespaces` namespace) names an `Identity` is
served only while that live Identity is the incarnation the credential names. Its [route grants](#route-grants) decide which LLM routes it may call. Its attribution includes `identity`, `identity_uid` and the
credential's Pod when one is recorded. Only configured service actors with typed delegation may
claim a central Session. TLS is required because inference HTTP and
native gRPC share the listener. Kubernetes exec probes use `/healthprobe` against its verified TLS
health service without a client certificate. HTTP `GET /healthz` is also public.
Protected HTTP and gRPC methods require verified client proof; a bearer never grants access.

## Route grants

A call reaches LiteLLM only on an LLM route its Identity holds an `llm_route` grant for
([`routeaccess`](../policy/client/routeaccess/policy.go)); no route is granted by default. A route is a
LiteLLM model name, such as `basalt/oai-chat/<model>`: two providers serving one language model are two routes. The Identity is the
effective caller: a delegated sampler call's, else the workload's. The ingress follows the PolicySets and
PolicyBindings of `route_grants.policy_namespace` through PolicyService (`WatchPolicySets`, every-binding
`WatchPolicyBindings`); readiness waits for their first snapshot.

- **HTTP:** the route is the body's top-level `model`, read as LiteLLM reads it: exact key; a repeated `model`, a non-string,
  trailing data or a non-identity `Content-Encoding` makes the body unreadable. Enforcing, the ingress
  checks the entire body before contacting LiteLLM and forwards accepted bytes unchanged. Requests over
  `route_grants.max_body_bytes` get 413. Pending uploads share 128 MiB of buffer space (or enough for
  one maximum-size body plus a byte if greater). When full, new reservations get 503 (`buffer_full`).
  Observing, the body streams to LiteLLM while the ingress checks it.
- **WebSocket:** each client message is held until whole. A `response.create` must name a granted route.
  `response.interrupt` and `response.steer` pass through without selecting a route; they refer to the response
  on the route already checked for that socket. Any other message is refused. Control frames pass at once.
  The handshake drops `Sec-WebSocket-Extensions`, so no frame is compressed.
- **`mode`:** `ROUTE_GRANT_MODE_ENFORCE` refuses: 403 (`not_granted`, `no_route`, `unknown_message`), 400
  (`unreadable`), 413 (`too_large`), 503 (`grants_unavailable`: not yet synced, or a watch failing). A refused
  WebSocket message closes the socket. `ROUTE_GRANT_MODE_OBSERVE` forwards everything and logs
  `route grant would refuse call`; an unreadable WebSocket frame ends inspection of that socket.
  Both count `agentplane_llm_ingress_route_refusals_total{reason,enforced}`.

The Session Dispatcher refuses a Session or model change on an ungranted route up front where `route_grant_check` is
enabled ([SPEC](../controlplane/session_dispatcher/dispatcher/SPEC.md#llm-route-grants)).

## Per-model client configuration

The native `agentplane.llm_ingress.v1.ModelConfigService.GetModelConfig` gRPC method exposes the
same configuration to authenticated workloads. The response omits `total_context_budget_tokens`
for an unknown model; a configured budget is positive. The SVID TLS listener authenticates
Environment Runtime callers from the verified TLS peer and live credential state; exact
`model_config_service_callers` also receive model configuration. Environment Runtime
uses the SVID route for Claude model budgets. For an unconfigured model, the Runtime uses harness
defaults. Lookups are answered locally and never forwarded to LiteLLM; a gRPC error fails the lookup.

Configuration is authored as a list in ingress settings, for example:

```yaml
models:
  - model: chatgpt-sub/oai-responses/gpt-6-luna
    total_context_budget_tokens: 131072
```

`total_context_budget_tokens` is the configured **input + output total** budget
for the harness, not separate maximum input or output tokens, an output request
cap, or verified provider capacity. Harness-specific reserves and compaction still
apply. Changing this policy should use a new route ID so retained sessions keep
matching their persisted budget. More client configuration fields can be added
when needed; no speculative options map is defined.

TODO(#9574): support an exposed model ID distinct from the LiteLLM model ID, e.g.
expose `x` to satisfy a harness's model-name expectations while forwarding inference
as `y`. Review request/response translation (including streaming), lookup identity,
authorization and accounting together. Current inference remains pass-through;
this TODO does not enable aliases or infer budgets/capabilities from a model name.

## Codex model catalog

When `codex_model_catalog_file` is set, the authenticated `GET /agentplane/codex/models` endpoint
serves that JSON file with an `ETag` that is a hash of its bytes. The file is `{"models": [...]}`
with entries in Codex's `ModelInfo` form; the ingress refuses to start on what Codex would refuse (unique
non-empty slugs, at most 1 MiB); Codex also needs instruction text in every entry, which the cdk8s test checks
by parsing the generated file with the pinned Codex. It reads the file once at startup and answers from memory, never from
LiteLLM, so a LiteLLM outage cannot make a Codex refetch fail. Without the setting the endpoint answers 404
and is not forwarded.

Every `/v1/responses` reply then carries the same value as `X-Models-Etag`. A running Codex that sees
a value different from the `ETag` it holds refetches the catalog before its next turn, so an edited
catalog (a new file, a restarted ingress) reaches running Sessions without restarting their
harnesses. The runner sets the Codex provider's `model_catalog_url` to this endpoint and passes no context window of its own. cdk8s generates the file for each environment
(`cluster/cdk8s/agentplane/codex_models.py`): a ChatGPT route takes the pinned Codex's upstream entry, another
route an entry only where a context window is configured. The pinned Codex must not be older than the runner image's
(nixpkgs' `codex`, `agentplane/env/images/image.nix`). Codex behavior behind this endpoint, with source citations and test
results: [`debug/codex_model_catalog.md`](../debug/codex_model_catalog.md).

For targeted debugging, set `log_llm_requests: true` in the ingress settings file and restart the
ingress. The ingress logs the first 1 MiB of each request body (with its
total size) and every raw response chunk with a per-request ID and chunk number, plus whether the stream completed. This can
include prompts, reasoning, generated text, and tool arguments; keep it disabled by default and
restrict access and retention while enabled. Authorization and other request headers are not logged.

Backend transport failures and forwarding-slot acquisition timeouts also emit warnings when request
body logging is disabled. Each warning carries the request `id`, method, path without its query, and
verified subject kind and name (plus namespace for a ServiceAccount) and Pod when available. Transport warnings include the inner error text, such as a
DNS lookup or connection failure; the `url.Error` wrapper is unwrapped so its URL, credentials, and
query are not logged. The caller's request query, body, and headers are omitted. A request canceled
while waiting for a forwarding slot exits without writing a gateway error.

### Responses WebSockets

With `websockets` set, an admitted caller may open OpenAI's Responses WebSocket mode
(`GET /v1/responses` with `Upgrade: websocket`). The handshake is admitted and attributed like the
caller's HTTP calls, so LiteLLM keeps that attribution for every turn on the socket: a delegating
central sampler's Identity and Session, or an Environment workload's Identity and Pod. Native Codex
serves every Session of an Environment from one process, so its sockets are attributed to the
Environment, not the Session. A handshake naming a step or attempt is refused (400): one socket
carries many provider calls. After the switch LiteLLM's frames pass unchanged, the client's pass as
[route grants](#route-grants) allow, and `log_llm_requests` logs neither. `websockets.max_connections` bounds open sockets apart from
the HTTP slots (`forwarding.http_slots`). A handshake that exhausts `forwarding.slot_wait_timeout` gets 502, and Codex
then falls back to HTTP for the Session after its reconnect attempts. Without `websockets`, every
caller's `Upgrade` is removed, so its handshake reaches LiteLLM as a plain request. An ingress restart closes its sockets.

The required `forwarding` settings also control the LiteLLM dial, TCP keepalive, TLS handshake, per-write
timeout and HTTP idle connection pool. No overall deadline is imposed on a streaming response.

Each environment projects its Claude routes through the explicit runner budget map
into `LlmIngressProps.models` (Codex budgets are catalog entries, above), then `settings.py`'s configuration schema. `models.py` owns the lightweight
`ModelConfig` API contract shared by ingress, runner, and config generation.
These are configured harness overrides, not a catalog of every known model capacity.

## Contract tests

The Go ingress tests exercise verified mTLS, live credential revocation, delegated Identity and
Session attribution, caller denial, mixed-credential refusal, proxy errors, streaming, cancellation,
the WebSocket relay, route grants, and native gRPC authentication. A smoke test starts the Bazel-built binary with static YAML and the
explicit provider Secret, envtest credential records and real client certificates, and asserts that
its HTTP and gRPC calls issue no TokenReviews.

```sh
bbr test //agentplane/llm_ingress/...
```

## Trusted central Session attribution

`central_sampler_services` grants exact service SPIFFE IDs typed Identity-and-Session delegation on
inference; an empty list grants none. The sampler proves its actor with
its service certificate. The `agentplane-delegation-bin` envelope supplies the effective Identity's
UID and the Session it serves. Ingress resolves the UID and gets the canonical name from the
PolicyService Identity watch, reading through to `GetIdentity` only on a miss in a current view.
It refuses a stale view or an unknown UID. A separate route-grant check uses that effective UID and
the requested route. The actor contributes no effective-caller grant and no Pod claims.

Attribution carries that Identity and, through the `VERIFIED_CLAIM_SESSION_ID` claim, the Session from the envelope. The ingress strips
the envelope and all caller-provided attribution before forwarding. Duplicate, malformed, stale or
absent delegation proof, unlisted actors, Action provenance and combined bearer credentials fail
closed. `x-agentplane-session-id` is refused, including beside a valid envelope. Central Sessions do
not need an environment attachment; the typed proof names the execution Identity independently.

The sampler also names the provider call in `x-agentplane-step-id` (the logical request, shared by its retries),
`x-agentplane-attempt-id` and `x-agentplane-attempt-no` (one attempt). The ingress accepts them only on a delegated
call, as canonical UUIDs and a positive integer up to 32767, each once. Any other caller sending one is refused
(403), and a malformed value is a 400. They feed the `VERIFIED_CLAIM_STEP_ID`, `_ATTEMPT_ID` and `_ATTEMPT_NO` claims and are never
forwarded. The mTLS-authenticated sampler asserts them, so they are audit correlation, not proof.

`model_config_service_callers` separately grants exact service SPIFFE IDs access to ModelConfig
RPCs. Both service allowlists require listener SPIFFE client trust and default empty.
