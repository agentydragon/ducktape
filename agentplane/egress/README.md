# Agentplane egress proxy

The central proxy of Agentplane's credentialless egress: a Go forward proxy that proves each
caller's workload SVID over mTLS, decides the request from the `egress` rules of `PolicySet`s a
`PolicyBinding` grants it, and substitutes the real credential. What it guarantees is in <SPEC.md>. How the kinds compose into
one decision is in <docs/egress_composition.md>. Transport choices and rejected alternatives are in
<docs/design.md>.

The shared guide service hosts the [egress guide](docs/agents/index.md) and its credential and refusal guide, available with `agentplane guide /egress/index.md`.
Run `agentplane guide /egress/index.md` or `agentplane guide /egress/credentials.md` inside an Environment.

## PostgreSQL

The proxy can authenticate a PostgreSQL connection without giving its password to the Environment.
An Identity needs a `postgres` policy rule for the exact upstream hostname, port, database and
login role. The rule references an `EgressCredential` whose Secret source contains the real
password and whose target is `postgresPassword`. For example, the PolicyService object specs are:

```yaml
# EgressCredential prod-db-reader
description: Application database read-only login
source:
  secretRef: { name: prod-db-reader, key: password }
targets:
  - method: postgresPassword
---
# PolicySet app-db-read
grants:
  - postgres:
      credentialRef: { name: prod-db-reader }
      endpoint:
        host: db.example.com
        port: 5432
        databases: [app]
        username: app_reader
```

Bind the PolicySet to the Identity with a PolicyBinding. The database must already accept the
role and password; PostgreSQL enforces its SQL privileges. Internal hosts additionally require
`clusterInternal: true` in the `postgres` block. Conflicting grants for one hostname, database
and role fail closed.

After the central proxy enables `postgres` and the Environment relay enables its PostgreSQL listener,
the Environment can connect using its trusted interception CA:

```sh
PGPASSWORD=agentplane-credential-prod-db-reader \
psql "host=db.example.com hostaddr=127.0.0.1 port=15432 dbname=app user=app_reader \
sslmode=verify-full sslrootcert=$SSL_CERT_FILE gssencmode=disable"
```

`hostaddr` is the relay address, while `host` supplies TLS SNI and certificate verification.
KubeVirt guests use `10.0.2.1` instead of `127.0.0.1`.
The proxy verifies TLS on
both legs and authenticates each independently. The agent can execute everything the database
role permits. The proxy supports PostgreSQL protocol 3.0 and rejects replication startup.

Enable central PostgreSQL egress with a complete `postgres` settings block:

```yaml
postgres:
  cancel_capacity: 2000
  cancel_workers: 8
  cancel_timeout: 10s
  setup_timeout: 30s
  drain_grace: 3s
```

`cancel_capacity` limits live session registrations and queued requests; `cancel_workers` sets the
number of upstream cancellations processed concurrently. It must be positive and no greater than
either `cancel_capacity` or the top-level `pgcancel_worker_limit` (32 in staging). The relay's `postgres_listen_address` selects its local listener. Roll out
binaries accepting these settings before adding them to deployment configuration. Query cancellation
is routed to the owning proxy through encrypted notifications on the decision-history database; it
is best-effort during listener outages or interception CA rotation. SQL statements are not logged by
the proxy. `cancel_timeout` includes notification delivery, queue time, and the upstream
send. `setup_timeout` bounds connection setup and cancellation-listener startup.
During a roll, PostgreSQL sessions get up to `drain_grace` to finish before they are
closed. Closing a session can interrupt an active query.
See [SPEC.md](SPEC.md) for admission and revocation semantics.

For comparison, an HTTPS bearer credential and its rule use the same Secret and PolicySet model:

```yaml
# EgressCredential reports-api
description: Reports API bearer token
source:
  secretRef: { name: reports-api, key: token }
targets:
  - { method: schemeToken, header: Authorization, scheme: Bearer }
---
# PolicySet reports-read
grants:
  - http:
      hosts: [api.example.com]
      methods: [GET]
      paths: [/v1/reports]
      credentialRef: { name: reports-api }
```

With that PolicySet bound to its Identity, the Environment presents the HTTP placeholder:

```sh
curl https://api.example.com/v1/reports \
  -H 'Authorization: Bearer agentplane-credential-reports-api'
```

For example, a PolicyBinding named `my-agent-access` grants both PolicySets to an Identity:

```yaml
subject:
  identityName: my-agent
policySetRefs: [{ name: app-db-read }, { name: reports-read }]
```

```sh
bbr test //agentplane/egress/...
```

PolicyService stores an EgressCredential UID with each credential reference. Ordinary name-only
edits keep that pin; an authorized policy writer must explicitly select a replacement. A reference
whose credential was absent carries the zero UUID and stays unavailable until selected. The proxy
substitutes only when the pin is nonempty, nonzero, and matches the live EgressCredential UID.
Missing and unresolved pins fail closed, even if a credential with that name exists. The visible
credential name still determines its placeholder.

The proxy checks the resolved UID for HTTP substitution, Git Smart HTTP, GitHub REST and GraphQL,
and PostgreSQL admission. Deleting the pinned credential revokes its use, including established
credentialed traffic after the proxy observes the change. A same-name successor cannot satisfy the
old pin. The `agentplane egress rules` response exposes credential presentation details only when
the same UID check succeeds.

## Experimental Git and GitHub routes

The proxy enforces the `gitSmartHttp` and `githubApi` egress rule types alongside ordinary HTTP
rules. Both protocol gates default to off. Enable them independently in the proxy deployment
settings:

```yaml
feature_gates:
  git_smart_http: true
github_api: # absent leaves githubApi rules off
  author_timeout: 5s
  stack_pr_lookup_parallelism: 4
```

Rules in a bound PolicySet specify destinations and operations and reference an ordinary
`EgressCredential`. The same credential can be referenced by another rule for a different
operation. An ordinary HTTP rule that grants substitution on the same endpoint does not enforce
the typed rule's ref or PR restrictions; don't grant such an overlapping route to callers who
should be restricted.

Git smart HTTP can target any configured HTTPS Git server with an Authorization Basic password
target. It forwards uncompressed and gzip upload-pack requests for clone and fetch; partial
clones also need filter support on the Git server. Receive-pack requests must be uncompressed so
the proxy can check each requested ref update. The proxy accepts Git's receive-pack probe for
large pushes and streams the pack after checking the complete command section. For
`git push --atomic`, the proxy checks every ref before forwarding the request; the upstream Git
server must advertise and enforce atomic updates.

GitHub uses an Authorization Bearer target and defaults to `https://api.github.com`.
Set `apiBaseUrl` for another HTTPS API root. Git and API rules are independent.
Review all rules referencing the same credential when adding a destination.

### Git and PR permissions

[Policy schema](../policy/api/policy_types.proto) ·
[Staging rule builder](../../cluster/cdk8s/agentplane/egress_staging_credentials.py)
· [Rendered examples](../../cluster/cdk8s/agentplane/test_egress_staging_credentials.py)

- [Git](internal/git_smart_http/receive_pack.go) uses the HTTPS clone URL
  (`repositoryUrl`). Grant `fetch` separately. Each push rule matches a
  [fully qualified branch](internal/gitref/refs.go) with at most one `*`,
  including across slashes. `refs/heads/agent/*` covers both `agent/fix`
  and `agent/finance/fix`. Exclude the source and `+` from the
  [push refspec](https://git-scm.com/docs/git-push) when defining the pattern.
  [Policy operations](resources/resources.go) are `OPERATION_CREATE`, `OPERATION_FORCE_PUSH`
  (any update to an existing branch) and `OPERATION_DELETE`. There is no
  fast-forward-only grant. One denied command rejects the entire request.
- [REST](internal/github_api/pull_requests.go) uses `repository`.
  Grant PR reads separately. Creation requires a same-repo head matching
  `headRefs`. The base may be any valid branch, including a previous PR's
  head. Opening or retargeting a PR confers no push or merge rights.
- `editOwn` (title, body, base) and `closeOwn` (`state: closed`) apply only to PRs
  authored by the credential principal. No reopen. Set
  `credentialPrincipalId` to the numeric GitHub account ID (the bot user
  ID for an App) and configure the lookup timeout. Missing or mismatched
  authors fail closed. All callers sharing the credential act as that
  principal. An author check on metadata leaves the PR's branch subject
  to its own ref rules.

### Staging contributors

[`ducktape-gaffer-contribute`](../../cluster/cdk8s/agentplane/egress_staging_credentials.py)
covers **both** `agentydragon/gaffer-private` and `agentydragon/ducktape`.
It also auto-approves GitHub MCP failed-job reruns for Ducktape only.
[Separate installation tokens](../../cluster/cdk8s/agentplane/gaffer_archive.py)
share the [automation App](../../secrets/ducktape_automation.README.md).
The archive grant is read-only. Check [preset defaults](../../cluster/cdk8s/agentplane/staging_config.py)
and effective bindings separately.

Each repository allows fetch, create/update/delete under `refs/heads/agent/*`,
PR reads, PR creation from that namespace, App-authored edits and closures,
and [native stacks](#github-native-stacks). The namespace is shared.
Change only branches you own or have permission to change.
[Client setup](../../cluster/cdk8s/agentplane/native_stacks.md) ·
[Why GitHub rules alone were insufficient](../debug/2026_12_05_gaffer_access.md).

### GitHub CLI draft operations

An editor can use GitHub CLI 2.106.1 to run `gh pr ready NUMBER --repo OWNER/REPO`
or add `--undo` to convert the PR to draft. Use an explicit PR number and repository.
The proxy allows the CLI's exact PR-by-number document for repositories with PR
read permission, and its two draft mutations for PRs authored by the credential
principal. It resolves each mutation's node ID through a credentialed lookup and
checks the repository before forwarding the original GraphQL request.

The supported documents are the [PR lookup](internal/proxy/testdata/github_cli/lookup.json),
[ready-for-review mutation](internal/proxy/testdata/github_cli/ready.json),
and [convert-to-draft mutation](internal/proxy/testdata/github_cli/undo.json).
The proxy returns a JSON diagnostic for refused GraphQL requests that match a scoped
rule. GitHub CLI displays its message, including the link to this section.

### GitHub native stacks

GitHub native stack access is opt-in under `github.repository.stacks`. Grant `read`, `create`, `append`, and
`unstack` separately. Stack writes require an explicit member selector and the rule's
`credentialPrincipalId`:

```yaml
stacks:
  read: true
  create: true
  append: true
  unstack: true
  memberHeadRefs: ["refs/heads/agent/*"]
```

The selector applies to every affected PR, including existing stack members for append and
unstack. Each must have the configured author and a matching head branch in the same repository.
Create and append require auto-merge disabled and newly attached PRs to be open; existing
members of a stack being appended may also be closed or merged. Unstack removes
PRs from the stack without deleting the PRs or branches. For stack writes, the proxy checks PRs
using fresh REST reads. `github_api.stack_pr_lookup_parallelism` is required. It accepts integers
from 1 (sequential) to 16 and limits the number of PR reads in flight per stack write. The membership lookup (for append and unstack) and PR checks share one lookup
deadline. Read access does not use the selector.
GitHub's append and unstack APIs have no expected-membership precondition; avoid editing the
same stack concurrently across identities.

The [published stack REST API](https://docs.github.com/en/rest/pulls/stacks) does not expose stack
reorder or rebase operations. The proxy does not forward undocumented endpoints or any merge
operation.

The [shared GitHub observations design](../plans/task_dag.md#github_observation_service--shared-github-observations)
tracks whether egress can share GitHub reads with GitHub Observer and Actions.

TODO: Give agents a read-only way to discover which feature gates affect their available routes,
for example in `agentplane egress rules`. A gate is not a grant.

## Layout

The Go implementation is split into public boundary packages and `internal/` runtime packages:

- `cmd`: the `egress-proxy` entry point and its settings.
- `internal/proxy`: CONNECT tunnels intercepted with a forged leaf, and plain HTTP proxying, on `net/http`.
  Every request passes identity, policy, credential and address checks before anything is dialed.
  One forward listener on port 8888 authenticates workload SVIDs.
- `internal/identity`: resolves each request's SVID to its live `WorkloadCredential`; its required Identity
  subject is the policy subject.
- `internal/policy`: the pure decision over an in-memory `Index` — the matching egress rule the request's
  placeholder directs it to, and substitution. The bindings and their egress rules are a
  `../policy/client/reader` index. No I/O.
- `internal/presentation`: one parse per declared target, shared by detection and substitution — where a
  credential's placeholder sits in a request, and how to put the real value there.
- `resources`: the boundary types of `EgressCredential`, the egress rules of a `PolicySet`, and Secrets
  as read off the API server; the derivation of a credential's placeholder from its name.
- `internal/upstream`: the admitted host resolved by the proxy, refused when it points anywhere not globally
  reachable, and pinned so the dial goes to the address checked.
- `internal/informer`: list-and-watch of those kinds into each replica's `Index`. `../policy/client/reader` watches
  the PolicySets, PolicyBindings and Identities through PolicyService and bounds watch periods
  for every kind; this package adds EgressCredentials and Secrets through
  Kubernetes-generated clients and shared informers from `client/`.
- `internal/rules`: the `EgressRulesService` gRPC service, which projects the authenticated workload's effective rules.
- `internal/decision` and `internal/history`: admission records, and their bounded best-effort write to the shared
  PostgreSQL history; `internal/admin` serves that history, its changes, the credential inventory and
  readiness as the gRPC `EgressAdminService` and standard health services.
- `migrations/`: the Goose schema of that history (below), embedded in the proxy binary.

Also here:

- [Sidecar routes](#sidecar-routes) and [configuration updates](#sidecar-configuration-updates).
- `../app/internal/httpapi/streams/routes.go`: the integration app's authenticated Connect routes
  for Egress watches.
- `testing/`: the throwaway CAs and process launchers `test_proxy.py` runs the built binaries with.
  It drives the real binaries against envtest API servers (<../testing/kubernetes_apiserver.py>) and
  a PostgreSQL container; the package tests beside the code cover the decision itself.

Credential definitions are PolicyService records (`EgressCredentialSpec` in
<../policy/api/policy_service.proto>); the Agentplane Crossplane provider keeps its own CRD structs.

## Sidecar routes

The [sidecar](sidecar/) reads [settings](sidecar/config.proto) from the YAML file named by
`AGENTPLANE_EGRESS_SIDECAR_CONFIG_FILE`. It authenticates to `spiffe://agentplane/egress-proxy`
with its workload SVID. The central listener authorizes CONNECT. Inside that tunnel the
sidecar verifies the destination's exact service URI. Each service authorizes its own calls.

- [HTTP authorities](../../cluster/cdk8s/agentplane/workload_routes.py) select Actions, LLM
  ingress and Sessions. The [relay](sidecar/internal/relay/workload_routes.go) strips
  caller authorization and presents its SVID. Public docs use server-only TLS inside the
  authenticated tunnel.
- [Local gRPC](../../cluster/cdk8s/agentplane/platform_routes.py) on port 3130 selects
  Rules, model configuration, History and EnvironmentService by service prefix.
  [EnvironmentService](../../cluster/cdk8s/agentplane/environment_service.py) shares
  `controlplane:8080` and the Dispatcher SVID. Managed CLIs list `environments` at this listener,
  separately from `sessions`. Alloy telemetry uses a direct plaintext route.
  See [RPC forwarding](SPEC.md#sidecar-platform-routes).

## Sidecar configuration updates

The egress sidecar checks the path in `AGENTPLANE_EGRESS_SIDECAR_CONFIG_FILE` every five seconds.
Mount the ConfigMap directory, not a `subPath` file, so kubelet can replace its projection.
After the file changes, the sidecar validates the settings and prepares the new transports before
switching new HTTP requests, CONNECT tunnels, PostgreSQL connections and platform RPCs together.
New RPCs on an existing gRPC client use the new routes. Established streams and tunnels keep their
original upstream until they finish. Allow them to drain before retiring an old endpoint.

Invalid updates leave the last working configuration in service and are retried. Changing listener
addresses, enabling a new listener, or changing HTTP header and idle timeouts requires a restart;
the sidecar rejects the whole update in that case. Startup still requires valid settings.

## Running

The proxy reads non-secret settings from the YAML file named by `AGENTPLANE_EGRESS_CONFIG_FILE`.
It logs and ignores unknown keys during rolling updates and rejects extra YAML documents. Static settings do not have per-setting
environment or CLI overrides. `AGENTPLANE_EGRESS_DATABASE_URL` is a separate Secret-backed input
for the shared history database and `--migrate-only`; it is not part of the YAML file. The proxy needs
an interception CA (`ca_cert`,
`ca_key`) that the runner containers trust; it signs a short-lived leaf per handshake. Upstream certificates are
verified against the system roots, or against `upstream_ca_file` when given; the deployment passes
public roots plus the cluster CA, so a `clusterInternal` rule can reach the API server. Identities come from PolicyService (the required `policy_service` block: mutual TLS as the egress proxy's SVID,
a `WatchIdentities`-fed view that reads a missed Identity through `GetIdentity`). PolicyService also
resolves workload registrations and supplies PolicySets, PolicyBindings, and credential definitions.
The proxy uses the Kubernetes API server for Secrets.

If a policy watch fails, new requests fail closed immediately. The required positive
`stale_policy_cutoff` duration bounds how long open requests and tunnels may keep using the
last observed policy. Staging sets five minutes. Known grant expiries still apply.
A fresh snapshot clears that feed's failure; all watches must recover before
the deadline to keep active traffic open.
Otherwise the proxy closes the affected connections and streams. Clients can reconnect
once the policy view is healthy.

Each replica exports `agentplane_egress_policy_age_seconds` (time since the continuous
outage began, zero when healthy) and `agentplane_egress_stale_policy_disconnects_total`
(requests and tunnels aborted at the cutoff). A tunnel and its streams can each count.

The top-level `database_operation_timeout` bounds decision-history operations, including waits
for a pooled connection, and each socket read and write on the pool. It also supplies PostgreSQL's
`connect_timeout` for the pool and both listeners, rounded up to whole seconds unless set in the
database URL. Both it and `pgcancel_worker_limit` are required.

At startup, each proxy reads `upstream_pools` for outbound HTTP. Staging caches 256 transports,
keyed by authority, pinned address and protocol. Each retains up to four idle connections for
90 seconds and allows 10 seconds for a TLS handshake. Eviction closes the least recently used
transport's idle connections and lets active requests finish. The block and all four fields are
required, and each must be positive.

The proxy embeds history migrations and is published as `agentplane-egress-proxy` (<../../devinfra/ci/image_targets.json>). The Deployment,
sidecar, and CA distribution are generated by `cluster/cdk8s/agentplane/egress.py`. Flux selects
the newest published devel tags through the shared GitLab ImageRepository/ImagePolicy roster
(`cluster/cdk8s/gitlab/image_automation.py`) and staging's image-pins component. Normal startup initializes the schema before serving or starting decision workers.
The deployment supplies static proxy settings through its YAML file and the history database URL through
the explicit Secret-backed environment input.
The `forward` listener requires serving TLS files and `spiffe` with its trust bundle. Who a caller is and when its access ends: <SPEC.md> § Identity. The service authorities in
`tls_passthrough_targets` are carried as opaque TLS: each destination verifies workload SVIDs itself, and
central never asserts the caller (<SPEC.md> § Decision).

## Inference handler capability

The egress binary can host the existing authenticated inference handler and ModelConfig gRPC service
when `AGENTPLANE_LLM_INGRESS_CONFIG_FILE` and `AGENTPLANE_LLM_INGRESS_LITELLM_KEY` are supplied.
It reads the same ingress settings and uses the existing handler for workload and trusted sampler
authentication, Session attribution, Codex catalog responses, provider-native streaming, errors,
and cancellation. The egress config remains independent: when the ingress settings path is absent,
egress starts without a catalog or model key.

The settings files select which listeners run: egress settings alone run the existing proxy,
inference settings alone run inference without opening egress listeners or connecting to egress
history, and both settings files run both listeners in one process. The inference settings supply
their own PolicyService peer and listener SVID when running alone. In a combined process, the
inference listener uses the egress PolicyService peer and Identity view with its own served namespace
list. This is a process
capability; deployment routing and the standalone ingress remain separate until a later cutover
change.

## BuildBuddy clients

BuildBuddy uses the same API-key header on its JSON-over-HTTP API and its gRPC services:
`x-buildbuddy-api-key`. For a local Bazel or BuildBuddy client, declare that header as a whole-value
target; gRPC metadata arrives at the proxy as the initial HTTP/2 request headers, so the existing
target model substitutes it without a gRPC-specific credential kind.

Interactive browser authentication is separate: BuildBuddy's login flow establishes HTTP-only
`Authorization`, `Authorization-Issuer`, and `Session-ID` cookies. A browser session should keep
using those cookies; the API key is for programmatic HTTP/gRPC calls, not a cookie value the proxy
should synthesize.

```yaml
apiVersion: agentplane.allegedly.works/v1alpha1
kind: EgressCredential
metadata:
  name: buildbuddy-local-client
spec:
  description: A scoped BuildBuddy API key for local HTTP API and Bazel remote-protocol calls.
  source:
    secretRef:
      name: buildbuddy-local-client
      key: api-key
  targets:
    - header: x-buildbuddy-api-key
      method: wholeValue
```

The egress policy still decides the admitted hosts, methods, and paths. `app.buildbuddy.io` serves the
HTTP API; `remote.buildbuddy.io` serves Build Event Service, remote cache, Remote Execution, and the
Remote Runner control service over gRPCS. Standard server-authenticated TLS is sufficient for
API-key authentication. BuildBuddy also supports mTLS as a separate authentication mode; that is
not header substitution, and this proxy does not present a BuildBuddy client certificate.

This support is deliberately **local-client only**. `bb remote` first authenticates its local gRPC
control call with this metadata, but it also copies the API key into the Bazel command executed by
BuildBuddy's hosted runner. That nested Bazel process is outside Agentplane egress, so a placeholder
would remain inert there. Do not configure credentialless `bb remote` until BuildBuddy offers a
runner-side credential reference or Agentplane owns an equivalent broker at that boundary; the
boundary and the candidate rewrite are in <docs/buildbuddy_remote_auth.md>.

## Kubernetes accounts

A `kubernetesServiceAccount` credential acts as a ServiceAccount on the proxy's own API server by
impersonation (contract: <SPEC.md> § Decision). The deployment sets `local_api_server` (host, port,
and the proxy's automounted token file) and renders the accounts namespace with a Role granting the
proxy `impersonate` on `serviceaccounts` there and nowhere else
(<../../cluster/cdk8s/agentplane/kubernetes_accounts.py>). Impersonating ServiceAccounts rather
than users keeps OIDC users bound by name out of reach. A TokenRequest source (minted, cached
account tokens) is not built: it is needed only for a remote API server that refuses the proxy
impersonation rights.

## Rules API

`agentplane egress rules` calls `EgressRulesService.GetRules` via the [local listener](#sidecar-routes)
and central CONNECT to port 8081. Rules shares the forward listener's authentication policy
and certificate. The [response](SPEC.md#upstream-address) reflects one replica's enforcement index.

## Admin gRPC API

`EgressAdminService` (<api/egress_admin.proto>) serves the operator reads on the admin listener:
`ListDecisions` lists a subject's recent decisions, `WatchDecisions` sends that window on subscribing
and then its changes, `WatchCredentials` sends the redacted credential inventory and then its changes,
and `GetHealth` carries the readiness verdict as `ready` with the facts it rests on (`synced`,
`draining`, the `failing` kinds, `decision_history`). Decision reads go through `Decisions` and
`Changes`, credential reads through the `Index`.

The standard `grpc.health.v1.Health` service is served on the same listener for Kubernetes' native `grpc` probes:
the empty service is readiness and the service `livez` liveness, which stays `SERVING` while the process
answers so a recoverable watch outage never restarts it. It admits every caller, because the kubelet
sends no bearer; `GetHealth` does not. `Watch` is not served.

Every `EgressAdminService` call authenticates an exact service SPIFFE ID from `admin_grpc_service_callers`
over mTLS before reading anything, and `EgressAdminService` is mounted only when that list is nonempty
(<SPEC.md> § Decisions). Its Action methods also admit a delegated Identity (<SPEC.md> § Actions). The health service is always mounted. On shutdown the server ends the open
watches, then stops gracefully: other calls in flight finish within the drain deadline.
See <../docs/grpc_services.md>.

## ServiceAccount permissions

The proxy reads policy, Identities, workload registrations and credential definitions through
PolicyService over mTLS. Registration lookups are scoped to its configured workload namespaces
(see <SPEC.md> § Identity). In the credentials namespace (`credentials_namespace`) it can get, list and watch
Secrets. It does not need Kubernetes access to the native EgressCredential kind or a connection
to the policy database. Each replica watches policy independently and cannot report binding conditions.

Substituted credentials live in a namespace of their own because RBAC cannot filter Secrets by
label: a namespace-wide read where the Environments run would hand the proxy the model key and the
database credential along with the ones it is meant to substitute. Staging uses
`agentplane-staging-egress-credentials`.

Credential definitions live in the policy database. The proxy's PolicyService watch supplies
each source reference and exact presentation; the proxy alone reads Kubernetes Secret values
and the local API bearer. [Policy Controller § Egress credential definitions](../policy/SPEC.md#egress-credential-definitions)
states who may write them.

## Passthrough identity tracking

A rejected passthrough CONNECT logs `track_identity` with a fixed `reason`: `identity_unknown`,
`policy_unavailable`, `request_canceled`, or `request_deadline`. These describe the proxy's
last observed policy view, not a definitive diagnosis of the upstream cause. The counter
`agentplane_egress_identity_tracking_failures_total` uses only that bounded reason as an attribute.

## Decision history

The proxy commits one redacted admission record to PostgreSQL before forwarding HTTP or opening
a CONNECT tunnel. An intercepted CONNECT has its own commit before the proxy acknowledges it;
each inner request commits separately before it can use an upstream connection. For opaque CONNECT
the commit comes before the upstream TCP dial. PostgreSQL acknowledges only after flushing WAL,
with synchronous replication according to the server configuration.

The admission write has a two-second budget including time waiting for a connection from the shared
two-connection pool. An error, deadline or lost commit acknowledgement returns `502` with
`X-Agentplane-Egress: {"source":"egress","reason":"unavailable"}`; the proxy does not send that attempt upstream or
retry it. The record may still exist if the commit succeeded but its acknowledgement was lost, or
if the proxy stopped after the commit. A record describes admission and is not proof of forwarding.

Policy and authentication denials still use a bounded, asynchronous queue (`decision_queue_size`,
2,000 in staging). One writer drains up to 100 denials per batch in staging (`decision_batch_size`).
A batch gets three attempts with exponential backoff from one second; a retry reuses the batch's
event IDs and decision timestamps, and the insert is idempotent on event ID. Records already past
retention and records lost to overflow, an unavailable database, or a five-second shutdown flush
are counted in `GetHealth` under `decision_history`.

After every batch or idle wake the writer deletes at most 1,000 expired rows, selected `FOR UPDATE
SKIP LOCKED` on the `(decided_at, event_id)` index so concurrent replicas neither block nor
contend. Indexed deletion is used rather than time partitions: no measured volume justifies
partition management, and event-ID idempotence stays global. Monitor database size and
`cleanup_failures`; sustained ingestion beyond cleanup capacity is the signal to revisit that.

The API's `at` field is the `decided_at` column; `ingested_at` is the row's insertion timestamp.
`Store.Recent` takes the newest `decision_history_size` rows (200 in staging, at most
1,000) inside the retention window and returns them oldest first.

Each proxy reads `decision_watch_queues` at startup. Staging buffers 2,048 PostgreSQL notifications
per listener (`listener`), 16 committed batches per subject subscription (`subscriber`), and 16
window updates per client (`window_subscriber`). A full subscriber queue ends the affected watches;
clients reconnect for a fresh snapshot. These capacities count entries, not PostgreSQL payload bytes.
The group and all three capacities are required.

[Baseline 5](migrations/00005_baseline.sql) creates fresh history. Goose skips it
on v5. Finish older installations with the [previous migration](https://github.com/agentydragon/ducktape/blob/c687ba7c/agentplane/egress/internal/history/migrations/history/00005_baseline.sql) first. An Identity
decision stores both `subject_identity` and `subject_identity_uid`; reads refuse a row with only the name.

Staging holds the `egress` database in its CNPG cluster and tracks migrations in `egress_goose_version`.
The proxy migrates before starting its listeners or workers, so a failed migration keeps that Pod unready
while previous proxies keep enforcing.

## Open questions

- **Whether an agent also reads its own recent decisions.** Shared history answers "why was I
  denied", and a failure the agent can diagnose itself is the practical win; nothing serves it to
  the agent-facing surface today.
- **Whether that surface versions separately from the operator API.** Agents are long-lived and
  roll independently of the app, so the two may not be able to move together for long.

## Replica lifecycle

Readiness (the empty gRPC health service and `GetHealth.ready`) requires both a healthy policy
index and working admission writes. The policy index's watched kinds must have synced and none may
be failing. `GetHealth` names each failed watch; `decision_history.available` reports admission
write health. The proxy checks this write path at startup and every five seconds with a committed
insert and delete in one transaction, leaving no visible history row. A failed admission write
also marks it unready immediately. A subsequent successful write or probe restores readiness, even
if traffic stopped reaching the replica. `livez` still only checks that the admin listener answers.

Each request on an existing connection still needs a fresh policy decision and its own commit.
The proxy checks policy again after DNS and after the admission commit. How quickly each replica
observes a revocation still depends on its watches. Established opaque streams have no per-request
inspection, and an outage does not interrupt already admitted response streams.

A healthy request now pays for the database round trips and WAL flush. A saturated pool, slow
storage, or a history primary outage can refuse new traffic across otherwise healthy proxy replicas.
Before rollout, compare proxy tail latency and history database connection, commit and WAL load
under representative concurrency. Monitor readiness, `decision_history.available`, write failures,
and `502 unavailable` responses during rollout and database failover. There is no schema change.
If the rollout needs to be backed out, revert the proxy image; the old binary can still read the
same history and will return to best-effort logging. The durable guarantee applies to all traffic
only after the last old replica is gone.

SIGTERM/SIGINT marks the index draining, so readiness fails and the listener closes at once.
Admitted requests (HTTP responses, WebSockets, gRPC streams) drain for up to 20 seconds, then
the remaining tunnels are closed; idle tunnels close immediately. The rules and admin servers shut down
within the same bound and the decision queue is flushed for at most five seconds.
Deployment termination grace must cover those budgets.
There is no transparent TCP/HTTP2 migration, request replay, or promise to finish an unbounded stream.
Staging runs two replicas with `RollingUpdate` (`maxUnavailable: 0`, `maxSurge: 1`) and a
PodDisruptionBudget of one available, so an image roll never takes a ready endpoint away before its
replacement is ready, and a voluntary eviction keeps one.

Both replicas are pinned to the `hil-ovh` zone by node selector with no anti-affinity or topology
spread, so they may share a node; the PDB limits voluntary evictions, not involuntary failures.
Testing runs one replica with `Recreate`. Both use a 60-second
termination grace and verified TLS exec probes on the admin listener: readiness on the empty service, liveness on `livez`.
