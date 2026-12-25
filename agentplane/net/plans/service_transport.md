# Service transport and identity (proposal)

**Status:** proposal for the owner to decide on; nothing here is implemented yet. It replaces review item S1 and covers
R1 and R3 of the settings review: S1 is "a missing `ClientTLS` block means plaintext", R1 is "one shared peer message",
and R3 is "hand-kept SPIFFE ID lists". Open decisions are at the end.

## The problem today

Facts below come from `origin/devel` and the live `agentplane-staging` ConfigMaps (read 2026-12-18 11:04Z).

- **Peers carry SPIFFE details.** Every service-to-service client is a `peertls.ClientTLS` block:
  `{ca_file, server_uri, cert_file, key_file, client_uri}`. Staging pins a `server_uri` 35 times across 14 ConfigMaps (two of them Sandbox-side).
  Within one ConfigMap, every block repeats the same three file paths and the same `client_uri`. The App has 8 blocks;
  the Action Service has 8.
- **A missing block means plaintext (S1).** `ClientTLS.Credentials()` returns `insecure.NewCredentials()` when the
  block is nil (`net/peertls/client_tls.go`). The App's `connection_service_tls` and `actions_tls`, MCP edge's
  `actions_tls`, Sampler's `history_tls` and `Connection.tls` are all optional. Staging sets them all.
  `agentplane/system_tests/deployment/fixture_chart.py` does not: its App reaches MCP edge and the Action Service
  over plaintext gRPC, although both URLs say `https://`.
- **Transports are implicit.** MCP edge reads `docs_url: http://docs…:8080` in staging, which is plaintext. The docs
  server also serves its service certificate on 8443, but nothing uses that port. Sampler's `anthropic-api`
  connection has no `tls` block, so its `https://` URL gets system roots. Sampler's `llm-ingress` connection has a
  block, so it gets mutual TLS. Nothing in either config says which of the three transports it is.
- **Identity strings are hand-kept in four places (R3):**
  1. `net/peertls/service_id.proto`: the `service_spiffe_id` regex.
  2. `net/peertls/config.proto`: the `ClientTLS.server_uri` regex, a different subset.
  3. `net/peertls/credentials.go`: the Go constants and `isWorkloadServiceURI`.
  4. `net/peertls/config.py`: the Python constants.

  On top of that, 14 settings protos spell out about 75 `spiffe://agentplane/…` literals in CEL rules. Most of those
  rules pin `server_uri` and `client_uri` to the one value the code accepts anyway.

- **The code already knows the identities.** Listeners take their own URI from code, for example
  `listener.ServerCredentials(settings, peertls.HistoryIngressURI)`. Some clients do too:
  - Sampler's Action Service client hard-codes `CentralSamplerURI` and `ActionsURI` (`sampler/internal/actions/client.go`).
  - The dispatcher's HarnessHost client overwrites `ServerURI` with `RuntimeProxyURI`
    (`session_dispatcher/dispatcher/runtime_client.go`).

  The settings copies of those strings add nothing but a chance to mistype them.

## Owner decisions this proposal keeps

1. One shared `Transport` oneof whose arms name transports, not peers: `mutual_tls {}`, `tls {}` (server
   authentication only, system roots, hostname from the URL) and `plaintext {}`. It is required wherever it appears.
2. Each service states its credential material once: `ServiceIdentity {ca_file, cert_file, key_file}`.
3. Identity strings leave the settings files. A binary's own identity is a constant, checked against its certificate at
   startup. The code that builds a client names the peer it expects. One list of service identities replaces the four.
   Caller allowlists stay in settings because they grant authority.
4. "Workload" stays reserved for Agentplane Environments; services get other names (see [Naming](#naming)).
5. Sampler's model `Connection` uses the same `Transport`, with a rule tying the URL scheme to the arm.
6. Go refuses `mutual_tls` without the service's own `identity` (former Q2, option A). Python producers don't check
   it.
7. Multi-role binaries keep one `ServiceIdentity` per role: the Session Dispatcher (`session-dispatcher`, `sessions`)
   and Environments (`sandbox-controller`, `runtime-proxy`) (former Q3).
8. The `Service` enum drops `environments` and `runner-gateway`. It keeps `system-test-runtime-proxy-reader`, named
   and commented as test-only, because peer fields are typed by this enum (former Q4).
9. MCP edge reads docs over `mutual_tls`. Go refuses `plaintext` to a non-loopback host in production settings, as
   `Sampler.DirectExecutor` does; tests stay on loopback (former Q5).
10. Settings keyed by caller become `repeated {Service service; …}` with a CEL uniqueness rule: Policy Controller's
    `claim_owner_kinds` and `workload_reader_scopes` (former Q6).
11. Code and mount paths are renamed during the roll. Renaming the `agentplane-workload` issuer, CA Secret, Bundle and
    `*-workload` Certificates is a separate rollout after it (former Q7).
12. `ServicePeer.request_timeout` is optional; each reading field documents its default (former Q8).

## Proposal

### Shared messages

A new `agentplane/net/transport.proto` holds the shared messages. The package and file names are open question Q1.

```proto
edition = "2023";

package agentplane.net.transport;

import "buf/validate/validate.proto";
import "google/protobuf/descriptor.proto";
import "google/protobuf/duration.proto";

// How one connection is protected. Code names the peer's expected identity; settings never do.
message Transport {
  oneof kind {
    option (buf.validate.oneof).required = true;
    // Both sides present service certificates from the Agentplane CA. The client side uses the
    // service's ServiceIdentity; the server identity is fixed by the code that dials.
    MutualTLS mutual_tls = 1;
    // Server authentication only, against the system roots, for the URL's hostname. For external
    // HTTPS endpoints such as api.anthropic.com.
    TLS tls = 2;
    // No transport security. Tests and fakes, and in-cluster endpoints the owner accepts as plaintext.
    Plaintext plaintext = 3;
  }
}

message MutualTLS {}
message TLS {}
message Plaintext {}

// This service's credential material, stated once per binary role.
message ServiceIdentity {
  // The Agentplane CA bundle. Verifies servers this service dials and clients its listeners admit.
  string ca_file = 1 [(buf.validate.field).required = true, (buf.validate.field).string.prefix = "/"];
  string cert_file = 2 [(buf.validate.field).required = true, (buf.validate.field).string.prefix = "/"];
  string key_file = 3 [(buf.validate.field).required = true, (buf.validate.field).string.prefix = "/"];
}

// A gRPC service this one calls (R1). Replaces the eight {target, tls, request_timeout} copies.
message ServicePeer {
  // gRPC host:port.
  string target = 1 [(buf.validate.field).required = true, (buf.validate.field).string.pattern = "\\S"];
  Transport transport = 2 [(buf.validate.field).required = true];
  // Absence means the default the reading field documents.
  google.protobuf.Duration request_timeout = 3 [(buf.validate.field).duration.gt = {}];
}
```

`MutualTLS {}` is empty on purpose. The client certificate is the service's own `ServiceIdentity`, and the expected
server identity comes from code. Nothing is left for the peer block to say. If a peer ever needs a different CA (for
example a federated trust domain), a field goes on `MutualTLS` then, not before.

`TLS {}` takes no CA either. A private CA would be a `ca_file` field added when a real peer needs one. Today none
does: the only `tls` user is `api.anthropic.com`.

### One list of service identities (R3)

The single list is a proto enum. Its values are the logical service names, and an enum-value option carries the SPIFFE
path:

```proto
extend google.protobuf.EnumValueOptions {
  // The path under spiffe://agentplane/ that this service's certificate carries.
  string spiffe_path = 50000;
}

enum Service {
  SERVICE_UNSPECIFIED = 0;
  SERVICE_APP = 1 [(spiffe_path) = "app"];
  SERVICE_ACTIONS = 2 [(spiffe_path) = "actions"];
  SERVICE_MCP_EDGE = 3 [(spiffe_path) = "mcp-edge"];
  SERVICE_DOCS = 4 [(spiffe_path) = "docs"];
  SERVICE_SESSION_DISPATCHER = 5 [(spiffe_path) = "session-dispatcher"];
  SERVICE_SESSIONS = 6 [(spiffe_path) = "sessions"];
  SERVICE_RUNTIME_PROXY = 7 [(spiffe_path) = "runtime-proxy"];
  SERVICE_SANDBOX_CONTROLLER = 8 [(spiffe_path) = "sandbox-controller"];
  SERVICE_EGRESS_PROXY = 9 [(spiffe_path) = "egress-proxy"];
  SERVICE_HISTORY_INGRESS = 10 [(spiffe_path) = "history-ingress"];
  SERVICE_NOTIFICATIONS = 11 [(spiffe_path) = "notifications"];
  SERVICE_LLM_INGRESS = 12 [(spiffe_path) = "llm-ingress"];
  SERVICE_POLICY_CONTROLLER = 13 [(spiffe_path) = "policy-controller"];
  SERVICE_CENTRAL_SAMPLER = 14 [(spiffe_path) = "central-sampler"];
  SERVICE_CROSSPLANE_PROVIDER_AGENTPLANE = 15 [(spiffe_path) = "crossplane-provider-agentplane"];
  // Test-only: system tests read runtime-proxy state under this identity. No production Certificate carries it.
  SERVICE_SYSTEM_TEST_RUNTIME_PROXY_READER = 16 [(spiffe_path) = "system-test-runtime-proxy-reader"];
}
```

Every consumer derives from this enum:

- **Go.** A small package (for example `agentplane/net/serviceid`) builds `URI(Service) spiffeid.ID` and
  `FromURI(spiffeid.ID) (Service, bool)` from the enum descriptor at init. `credentials.go` keeps no constants.
  Call sites name `serviceid.HistoryIngress` (a typed alias), never a string.
- **Python.** `agentplane/net/peertls/config.py` reads the same descriptor. Its hand-kept constants go.
- **CEL.** Caller allowlists become `repeated Service` with `enum = {defined_only: true, not_in: [0]}` and
  `repeated.unique`. protovalidate in Python and Go then rejects a typo when the manifests are generated. That also
  fixes S3 (allowlists validated only in Go). The `service_spiffe_id` predefined rule loses its last user and goes.
  `ClientTLS.server_uri` goes with `ClientTLS`.

**Recommendation: use the enum for allowlists.** It is a closed set the binaries already hard-code, and it keeps
settings free of SPIFFE spelling. A new service is one enum value plus its Certificate. The cost is that config
can't name an identity the binary doesn't know, which is already true today: `IsServiceURI` rejects any other URI.

`live staging` carries 15 distinct service URIs on Certificates. Two values in today's Go list, `environments` and
`runner-gateway`, appear on no Certificate; the enum drops them (decision 8).

### Where identities live in Go

A service opens its identity once and builds every client from it. Sketch:

```go
package servicetransport

// Open loads the identity and fails unless its certificate names self.
func Open(identity *transportpb.ServiceIdentity, self serviceid.Service) (*Identity, error)

// Credentials for one gRPC peer; server is the identity the caller expects.
func (i *Identity) Credentials(t *transportpb.Transport, server serviceid.Service) (credentials.TransportCredentials, error)

// HTTPClient for URL peers (facades, model connections, docs).
func (i *Identity) HTTPClient(t *transportpb.Transport, server serviceid.Service) (*http.Client, error)
```

- `mutual_tls` needs a non-nil `Identity`; `Open` with a nil `ServiceIdentity` returns an `Identity` that refuses
  `mutual_tls`. `tls` and `plaintext` ignore `server`.
- Callers read like the App's runtime wiring would after the change:

```go
id, err := servicetransport.Open(s.GetIdentity(), serviceid.App)
history, err := svidclient.Dial(s.GetHistoryService(), id, serviceid.HistoryIngress)
policy, err := svidclient.Dial(s.GetPolicyService(), id, serviceid.PolicyController)
```

- The pin that lives in CEL today (`session_dispatcher_tls.server_uri == 'spiffe://agentplane/session-dispatcher'`)
  becomes the argument at the one call site that dials the dispatcher. A wrong pin is a code bug that tests
  catch, not a config value.
- **Self-check.** `Open` reads the leaf's single URI SAN and compares it with `self`. Sampler's Action Service
  client already does this (`opened.LocalIdentity` versus `CentralSamplerURI`); every service would do it once,
  at startup.
- **Binaries with two roles.** The Session Dispatcher serves as `session-dispatcher` but dials as `sessions`, from a
  second Certificate (`sessions-client-workload`). Environments serves and dials as `sandbox-controller`, and also
  dials Runners as `runtime-proxy` from a third leaf (`environments-runtime-proxy-client-workload`). An SVID carries
  one URI, so these need two `ServiceIdentity` fields. Each role's self constant sits beside its field (decision 7).

### Server side and the shared `Listener`

`listener.Listener` (the S2 roll, #26389, moves MCP edge, Policy Controller and Sampler onto it) is the server-side
counterpart. Today it is:

```proto
message Listener {
  string listen_address = 1;
  TLS tls = 2;           // {cert_file, key_file}
  SpiffeAuth spiffe = 4; // {ca_file}
}
```

In live staging, `tls` and `spiffe` repeat the same certificate and CA paths the service's client blocks use.

Proposed: a listener says only where it listens and which transport it serves. Files come from `ServiceIdentity`, and
the code keeps choosing who may connect. That choice is already made in code today, for example
`ServerCredentialsWithServices(publicRPCs=true)` for MCP edge's certificate-less operator callers.

```proto
message Listener {
  string listen_address = 1 [(buf.validate.field).required = true, (buf.validate.field).string.min_len = 1];
  agentplane.net.transport.Transport transport = 5 [(buf.validate.field).required = true];
  reserved 2 to 4;
  reserved tls, auth, spiffe;
}
```

- `mutual_tls` serves the service certificate and verifies presented client certificates against the CA. Whether a
  missing client certificate is allowed stays a per-listener choice in code, as now.
- `plaintext` covers the health-only listeners. Sampler's `health_listen` and MCP edge's `host`/`http_port` could fold
  in later (R2); that is out of scope here.
- `tls` (server-only) on a listener would serve the service certificate without requesting a client one. No listener
  needs it today; the arm exists because the message is shared. The schema could forbid it on listeners until needed.

**Recommendation:** yes, make `Listener.spiffe` mechanism-neutral in the same way. Let S2 finish first. It removes
`ServerTLSListener`, so after it there is one listener shape left to change. That shape then changes in each
service's expand step below, together with its peers.

### Validation without SPIFFE strings

| Rule                                                                           | Where                                                                                                                                |
| ------------------------------------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------ |
| Every `Transport` names exactly one arm                                        | `(buf.validate.oneof).required`                                                                                                      |
| Every peer has a `Transport`                                                   | `required` on each `transport` field. This is the S1 fix: no peer can be missing its transport.                                      |
| URL scheme agrees with the arm                                                 | CEL on each URL peer: `has(this.transport.plaintext) ? this.url.startsWith('http://') : this.url.startsWith('https://')`             |
| `mutual_tls` needs a `ServiceIdentity`                                         | Go: `servicetransport` refuses at startup (decision 6)                                                                               |
| `plaintext` only to loopback in production settings                            | Go: `servicetransport` refuses a non-loopback host (decision 9)                                                                      |
| Self identity matches the certificate                                          | Go, at `Open`                                                                                                                        |
| Peer server identity                                                           | Go: the dialing call site passes it                                                                                                  |
| Caller allowlists name known services                                          | `repeated Service`, `defined_only`, `not_in: [0]`, `unique`                                                                          |
| Peer-specific shape (Sampler ingress connection: SVID or credential, not both) | CEL on the arm: `has(this.auth.agentplane_ingress) && has(this.transport.mutual_tls) != (has(credential) \|\| has(credential_file))` |

What disappears: all `*.caller` and `*.server` CEL rules (about 40), the `ClientTLS.server_uri` regex, the
`client_tls.service_svid` all-or-none rule, `ClientTLS.Validate/ValidateCaller` and `identitycache.Peer.Validate`'s
URI checks.

### Before and after

#### App (all peers)

Before (`app/config.proto`, trimmed). Staging writes eight full `ClientTLS` blocks, and 12 CEL rules pin their URIs.

```proto
string egress_admin_url = 5 [(buf.validate.field).required = true];
string connection_service_url = 6 [(buf.validate.field).required = true];
agentplane.net.peertls.ClientTLS connection_service_tls = 7;        // optional: absent = plaintext
ActionFederation action_federation = 8;                             // .service_url; TLS in actions_tls
agentplane.net.peertls.ClientTLS egress_admin_tls = 10;
agentplane.net.peertls.ClientTLS session_dispatcher_tls = 11;
SamplerStatsPeer sampler_stats = 12;                                // {target, tls}
agentplane.net.peertls.ClientTLS history_service_tls = 13;
agentplane.net.peertls.ClientTLS actions_tls = 15;
agentplane.net.peertls.ClientTLS policy_service_tls = 16 [(buf.validate.field).required = true];
string session_dispatcher_target = 18;
EnvironmentServicePeer environment_service = 19;                    // {target, request_timeout, tls}
string policy_service_target = 20;
string history_service_target = 22;
google.protobuf.Duration session_dispatcher_request_timeout = 42;
google.protobuf.Duration history_service_request_timeout = 43;
google.protobuf.Duration egress_admin_request_timeout = 46;
```

After:

```proto
import "agentplane/net/transport.proto";

message Settings {
  // The App's certificate. Its SAN must be spiffe://agentplane/app (checked at startup).
  agentplane.net.transport.ServiceIdentity identity = 60;

  agentplane.net.transport.ServicePeer session_dispatcher = 61 [(buf.validate.field).required = true];
  agentplane.net.transport.ServicePeer history_service = 62 [(buf.validate.field).required = true];
  agentplane.net.transport.ServicePeer policy_service = 63 [(buf.validate.field).required = true];
  agentplane.net.transport.ServicePeer environment_service = 64 [(buf.validate.field).required = true];
  // Omit when the environment runs no Central Sampler.
  agentplane.net.transport.ServicePeer sampler_stats = 65;
  // URL peers: the facade serves HTTP/JSON and gRPC on the URL's host and port.
  UrlPeer connection_service = 66 [(buf.validate.field).required = true];
  UrlPeer egress_admin = 67 [(buf.validate.field).required = true];
  // action_federation.service_url moves here; action_federation keeps the exchange/direct flow.
  UrlPeer actions = 68 [(buf.validate.field).required = true];
}

// A peer reached by URL. The scheme must agree with the transport.
message UrlPeer {
  option (buf.validate.message).cel = {
    id: "url_peer.scheme"
    message: "plaintext needs an http:// url; mutual_tls and tls need https://"
    expression: "has(this.transport.plaintext) ? this.url.startsWith('http://') : this.url.startsWith('https://')"
  };
  string url = 1 [(buf.validate.field).required = true];
  agentplane.net.transport.Transport transport = 2 [(buf.validate.field).required = true];
  google.protobuf.Duration request_timeout = 3 [(buf.validate.field).duration.gt = {}];
}
```

`UrlPeer` probably belongs in the shared file too, since Sampler's `Connection` and MCP edge's docs use the same
shape. The flat `*_target`, `*_tls` and `*_request_timeout` fields all retire. `EnvironmentServicePeer` and
`SamplerStatsPeer` retire too. Go call sites:

| Peer                  | Server identity named in code |
| --------------------- | ----------------------------- |
| `session_dispatcher`  | `serviceid.SessionDispatcher` |
| `history_service`     | `serviceid.HistoryIngress`    |
| `policy_service`      | `serviceid.PolicyController`  |
| `environment_service` | `serviceid.SandboxController` |
| `sampler_stats`       | `serviceid.CentralSampler`    |
| `connection_service`  | `serviceid.MCPEdge`           |
| `egress_admin`        | `serviceid.EgressProxy`       |
| `actions`             | `serviceid.Actions`           |

Rendered staging YAML, before (one of eight):

```yaml
history_service_target: history-service.agentplane-staging.svc.cluster.local:8080
history_service_tls:
  ca_file: /run/agentplane/workload-trust/ca-certificates.crt
  server_uri: spiffe://agentplane/history-ingress
  cert_file: /run/agentplane/workload-tls/tls.crt
  key_file: /run/agentplane/workload-tls/tls.key
  client_uri: spiffe://agentplane/app
```

After:

```yaml
identity:
  ca_file: /run/agentplane/service-trust/ca-certificates.crt
  cert_file: /run/agentplane/service-tls/tls.crt
  key_file: /run/agentplane/service-tls/tls.key
history_service:
  target: history-service.agentplane-staging.svc.cluster.local:8080
  transport: { mutual_tls: {} }
```

The mount paths in the "after" example assume the renames in [Naming](#naming). Without them, only the paths differ.

#### MCP edge

Before:

```proto
agentplane.net.peertls.ClientTLS actions_tls = 1;                   // optional; required only with OAuth (CEL)
agentplane.identity.auth.listener.Listener rpc = 20;               // required
repeated string operator_services = 3;                              // SPIFFE strings, checked in Go only
string actions_target = 4;
string docs_url = 5;                                                // http:// in staging: implicit plaintext
agentplane.net.peertls.PolicyServicePeer policy_service = 7;
```

After:

```proto
agentplane.net.transport.ServiceIdentity identity = 30;
agentplane.identity.auth.listener.Listener rpc = 20 [(buf.validate.field).required = true];
// Services allowed to call operator RPCs on rpc.
repeated agentplane.net.transport.Service operator_services = 31 [(buf.validate.field).repeated = {
  unique: true
  items: {enum: {defined_only: true, not_in: [0]}}
}];
agentplane.net.transport.ServicePeer actions = 32;                  // required with OAuth (CEL, unchanged rule)
agentplane.net.transport.UrlPeer docs = 33 [(buf.validate.field).required = true];
agentplane.net.transport.ServicePeer policy_service = 34 [(buf.validate.field).required = true];
```

Today `rpc.spiffe` is required, so `operator_services` needs no client-CA rule. With `rpc.transport`, the rule becomes
`size(operator_services) > 0 implies has(rpc.transport.mutual_tls)`. Staging writes `docs: {url: https://docs…:8443, transport: {mutual_tls:
{}}}` (decision 9).

#### Sampler

Before:

```proto
agentplane.net.peertls.ClientTLS history_tls = 2;                   // optional; absent = plaintext
string history_target = 21;
Actions actions = 4;                                                // {target, peertls.TLS tls}: pin in Go
agentplane.identity.auth.listener.Listener rpc = 87;               // required
map<string, Connection> connections = 8;
Gateway gateway = 83;                                               // {target, ClientTLS tls} + 2 pin rules

message Connection {
  agentplane.net.peertls.ClientTLS tls = 1;                         // absent: http → plain, https → system roots
  string base_url = 2;
  Auth auth = 3;
}
```

Four CEL rules tie `history_target`, `history_tls` and the two URIs together. Four more do the same for `Connection`.

After:

```proto
agentplane.net.transport.ServiceIdentity identity = 90;
// History export. Absent exports nothing (today: history_target absent).
agentplane.net.transport.ServicePeer history = 91;
agentplane.net.transport.ServicePeer actions = 92;
agentplane.net.transport.ServicePeer gateway = 93;                  // inside the executor oneof, as now

message Connection {
  option (buf.validate.message).cel = {
    id: "connection.scheme"
    message: "plaintext needs an http:// base_url; mutual_tls and tls need https://"
    expression: "has(this.transport.plaintext) ? this.base_url.startsWith('http://') : this.base_url.startsWith('https://')"
  };
  option (buf.validate.message).cel = {
    id: "connection.mutual_tls_ingress"
    message: "mutual_tls is only for agentplane_ingress, which then takes no credential"
    expression: "!has(this.transport.mutual_tls) || has(this.auth.agentplane_ingress) && !has(this.auth.agentplane_ingress.credential) && !has(this.auth.agentplane_ingress.credential_file)"
  };
  string base_url = 2 [(buf.validate.field).required = true];
  Auth auth = 3 [(buf.validate.field).required = true];
  agentplane.net.transport.Transport transport = 4 [(buf.validate.field).required = true];
}
```

| Connection                                       | Today                      | After                                                                                                     |
| ------------------------------------------------ | -------------------------- | --------------------------------------------------------------------------------------------------------- |
| `llm-ingress` (staging)                          | `tls` block with both URIs | `transport: {mutual_tls: {}}`. Code names `serviceid.LLMIngress` because the auth is `agentplane_ingress` |
| `anthropic-api` (staging)                        | no `tls`, `https://`       | `transport: {tls: {}}`                                                                                    |
| httptest fakes in Go tests, `sampler/testing.py` | no `tls`, `http://`        | `transport: {plaintext: {}}`                                                                              |

**History grouping (owner item 6).** Recommended: yes. One optional `ServicePeer history` replaces `history_target`
and `history_tls`, and their three CEL rules go. `history_export_timeout` could move into `history.request_timeout`.
It is a different timeout in kind (a whole export page, not one RPC), so it stays separate unless the owner prefers
otherwise.

#### One simple service: Notification Service

Before:

```proto
message SessionDispatcher {
  option (buf.validate.message).cel = {id: "session_dispatcher.caller" expression: "this.tls.client_uri == 'spiffe://agentplane/notifications'"};
  option (buf.validate.message).cel = {id: "session_dispatcher.server_uri" expression: "this.tls.server_uri == 'spiffe://agentplane/session-dispatcher'"};
  agentplane.net.peertls.ClientTLS tls = 1 [(buf.validate.field).required = true];
  string target = 2;
  google.protobuf.Duration request_timeout = 5;
}
```

After: the message is deleted, and `Settings` gets two fields.

```proto
agentplane.net.transport.ServiceIdentity identity = 40;
// Absent request_timeout means 15s.
agentplane.net.transport.ServicePeer session_dispatcher = 41 [(buf.validate.field).required = true];
```

Go: `servicetransport.Open(s.GetIdentity(), serviceid.Notifications)`, then
`id.Credentials(s.GetSessionDispatcher().GetTransport(), serviceid.SessionDispatcher)`.

#### The other services

The pattern is the same for each:

| Service                                                                           | Peers that become `ServicePeer`                                                                                                 | Notes                                                                                                                                        |
| --------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| Action Service                                                                    | `policy_service`, 7 `ServicePeer`s (dispatcher, history, delegation and service variants, environment)                          | allowlists `service_readers`, `operator_services`, `connection_delegation_service` become `Service`                                          |
| Session Dispatcher                                                                | `policy_service`, `gateway_tls`, `central_sampler`, `handoff_history`                                                           | two identities (decision 7); `dispatcher_service_callers` becomes `Service`                                                                  |
| Environments                                                                      | `policy_service`, `runner_gateway_tls` (dials its own Service; server `sandbox-controller`), Runtime gateway `environments_tls` | Runner control uses `peertls.Security`, see below                                                                                            |
| Policy Controller                                                                 | `kubernetes.environment_service`                                                                                                | allowlists and `claim_owner_kinds` / `workload_reader_scopes` keys become `Service`: a repeated message with a uniqueness rule (decision 10) |
| History, LLM ingress, Egress                                                      | `policy_service` only                                                                                                           | —                                                                                                                                            |
| Crossplane provider (`cluster/providers/agentplane/…/policyservice/config.proto`) | its PolicyService peer                                                                                                          | outside `agentplane/`, same roll                                                                                                             |

`PolicyServicePeer` becomes a plain `ServicePeer`. Its `policy_service.caller_svid` and `policy_service.server_uri`
rules go.

Policy Controller's caller-keyed maps can't take enum keys, so they become repeated messages with a uniqueness rule
(decision 10):

```proto
message ClaimOwner {
  agentplane.net.transport.Service service = 1 [(buf.validate.field).enum = {defined_only: true, not_in: [0]}];
  ClaimOwnerKind kind = 2 [(buf.validate.field).enum = {defined_only: true, not_in: [0]}];
}
message WorkloadReaderScope {
  agentplane.net.transport.Service service = 1 [(buf.validate.field).enum = {defined_only: true, not_in: [0]}];
  repeated string namespaces = 2;
}

// Replace claim_owner_kinds = 20 and workload_reader_scopes = 21 through the usual roll.
repeated ClaimOwner claim_owners_by_service = 22;
repeated WorkloadReaderScope workload_reader_scopes_by_service = 23;
option (buf.validate.message).cel = {
  id: "settings.claim_owner_unique"
  expression: "this.claim_owners_by_service.map(o, o.service).unique()"
};
option (buf.validate.message).cel = {
  id: "settings.workload_reader_scope_unique"
  expression: "this.workload_reader_scopes_by_service.map(s, s.service).unique()"
};
```

The new field names are placeholders: the old names can't be reused until step 3 reserves them.

**Out of scope:** the Sandbox side. These are the Environment Runtime's `peertls.Security`/`TLS`, the egress sidecar's
routes, and `ingress.svid.server_uri`. Their readers ship in Sandbox images, so each roll also waits for old Sandboxes
to drain. `Security`'s `transport { mtls | insecure }` oneof is already close to this design. Once the service side has
landed, a later proposal can move it onto the shared `Transport`.

### Producers (cdk8s)

`workload_tls.MountedCertificate` (renamed per [Naming](#naming)) stops producing per-peer blocks and produces the
identity once:

```python
@dataclass(frozen=True)
class MountedCertificate:
    cert_file: str
    key_file: str
    ca_file: str

    def identity(self) -> transport_pb2.ServiceIdentity:
        return transport_pb2.ServiceIdentity(ca_file=self.ca_file, cert_file=self.cert_file, key_file=self.key_file)

MUTUAL_TLS = transport_pb2.Transport(mutual_tls=transport_pb2.MutualTLS())
PLAINTEXT = transport_pb2.Transport(plaintext=transport_pb2.Plaintext())
SYSTEM_TLS = transport_pb2.Transport(tls=transport_pb2.TLS())
```

Notification Service, before (`cluster/cdk8s/agentplane/notifications.py`):

```python
session_dispatcher=config_pb2.SessionDispatcher(
    target=runner_gateway.sessions_service(namespace).authority,
    tls=serving_tls.client_tls(SESSION_DISPATCHER_URI, client_uri=NOTIFICATIONS_URI),
    request_timeout=duration_pb2.Duration(seconds=15),
),
```

After:

```python
identity=serving_tls.identity(),
session_dispatcher=transport_pb2.ServicePeer(
    target=runner_gateway.sessions_service(namespace).authority,
    transport=MUTUAL_TLS,
    request_timeout=duration_pb2.Duration(seconds=15),
),
```

Sampler connections:

```python
"llm-ingress": config_pb2.Connection(base_url=f"https://{llm_ingress.service(ns).authority}",
                                     transport=MUTUAL_TLS, auth=...),
"anthropic-api": config_pb2.Connection(base_url="https://api.anthropic.com", transport=SYSTEM_TLS, auth=...),
```

An allowlist, before and after:

```python
dispatcher_service_callers=sorted({APP_URI, NOTIFICATIONS_URI}),
dispatcher_service_callers=sorted({Service.SERVICE_APP, Service.SERVICE_NOTIFICATIONS}),
```

Test producers that switch to explicit `plaintext`:

- Sampler: the httptest fakes and `sampler/testing.py` (`Connection`, `history_tls=None`).
- `app/testing/replication_process.py`: its `connection_service_url` and `egress_admin_url` are `http://127.0.0.1:1`
  with no TLS block.
- `system_tests/deployment/fixture_chart.py`: App `connection_service` and `actions`. It gets `mutual_tls` here, which
  fixes the accidental plaintext described above. The system test must then show that the App reaches both.
- MCP edge `external_actions_integration_test.go`: `docs` uses an httptest URL, so `plaintext`. Its `actions` peer
  already uses SVIDs, so `mutual_tls`. `inventory_profiles_integration_test.go` uses the same `startEdge`.

### Naming

The owner reserves "workload" for Agentplane Environments. These places use it for services:

| Today                                                                                                                                                                                                                              | Kind                                    | Proposed                                                                         |
| ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------- | -------------------------------------------------------------------------------- |
| `cluster/cdk8s/agentplane/workload_tls.py` (`service_certificate`, `mount_service_certificate`, `MountedCertificate`)                                                                                                              | Python module                           | `service_tls.py`                                                                 |
| `cluster/cdk8s/agentplane/service_workload.py` (`add_service_workload`, `ServiceWorkload`)                                                                                                                                         | Python module (the Deployment skeleton) | `service_deployment.py`, `add_service_deployment`                                |
| `central_sampler_workload.py`, `control_plane_workload.py`, `environments_workload` / `sessions_workload` locals                                                                                                                   | Python                                  | drop the suffix (`central_sampler_deployment.py`, …)                             |
| Certificates `*-workload` and Secrets `*-workload-tls` (15 service leaves in staging, for example `history-service-workload`)                                                                                                      | cluster objects                         | `*-service` / `*-service-tls`                                                    |
| Mount paths `/run/agentplane/workload-tls`, `/run/agentplane/workload-trust`                                                                                                                                                       | container paths                         | `/run/agentplane/service-tls`, `/run/agentplane/service-trust`                   |
| `peertls.WorkloadServerTLSConfig`, `…WithPublicHealth`, `…WithServices`, `workloadServerTLSConfig`                                                                                                                                 | Go                                      | `ServerTLSConfig…` (the Environment-facing variant can say `EnvironmentClients`) |
| `peertls.isWorkloadServiceURI`                                                                                                                                                                                                     | Go                                      | gone (enum)                                                                      |
| `identity/auth/grpc` imported as `workloadgrpc`                                                                                                                                                                                    | Go import alias                         | `servicegrpc` or no alias                                                        |
| Comments: "workload SVID", "workload listener" in `credentials.go`, "as its workload" in `action_service/config.proto`, "the edge's workload SVID" in `mcp_edge/config.proto`, "workload-CA server SVID" in `peertls/config.proto` | prose                                   | "service certificate"                                                            |

The shared CA is a special case. The `agentplane-workload` ClusterIssuer, the `agentplane-workload-ca` Secret, the
`agentplane-workload-ca-bundle` Bundle (`cluster_ca.WORKLOAD_ISSUER`/`WORKLOAD_BUNDLE`) and
`workload_certificate_admission.py` all issue or admit both service leaves and Environment SVIDs. In staging, the
`svid-*` Certificates of Environments come from the same issuer. So neither "workload" nor "service" is right for it.
Proposal: "Agentplane CA" (`agentplane-ca`, `agentplane-ca-bundle`). Renaming the issuer and Bundle means re-issuing
every leaf, so it is a separate rollout after the roll (decision 11).

Not renamed: SPIFFE's own "Workload API" (`workload_api_socket`, `workloadapi`, `workload_source.go`), which is the
upstream term. Also not renamed: everything that already means Environments (`workloadid`, `WorkloadCredential`,
`workload_namespaces`, …).

## Roll plan

Every settings change follows the repo's three steps. Step 1 (expand) adds the new form; readers prefer it, and a CEL
`one_form` rule refuses both forms at once. Step 2 makes producers write the new form, once step 1 is in every running
reader image. Step 3 reserves the old fields and deletes the fallback, once step 2 is in the live ConfigMaps.

**Order.**

1. **Shared foundation (one PR, no roll):**
   - `transport.proto` (`Transport`, `ServiceIdentity`, `ServicePeer`, `UrlPeer`, `Service`).
   - Go `serviceid` and `servicetransport`.
   - Python descriptor helpers.
   - `credentials.go`'s constants become `serviceid` aliases; behaviour is unchanged.
   - Nothing reads the new messages yet.
2. **Expand, per service.** Add `identity`, the new peer fields, `Service` allowlists beside the string ones, and
   `listener.transport`. Readers go through the new `servicetransport` and fall back to the old `ClientTLS` path.
   Expand PRs are reader-only and safe, so several simple services can share one PR. Suggested groups:
   - History, LLM ingress, Egress, Notification (each has only `policy_service` or one more peer).
   - App.
   - Action Service.
   - Session Dispatcher and Environments with the Runtime gateway (multi-role identities).
   - MCP edge, Sampler and Policy Controller. These go after S2 (#26389) step 3, so they change `listener.Listener`
     and not `ServerTLSListener`.
3. **Producers.** One cdk8s PR can flip every service whose expand is running, because the helper change is shared.
   Test fixtures move in the same PR. The gate is checked per service, so a lagging service waits in a second PR.
4. **Contract, per service or batched.** Reserve the old fields, delete the `ClientTLS` fallbacks and the CEL pins.
   After the last one, delete `ClientTLS`, `PolicyServicePeer`, `service_spiffe_id` and the hand-kept Python and Go
   lists.
5. **Renames.**
   - Code renames (Python modules, Go functions, comments) can land any time in their own PRs.
   - Mount-path renames ride on step 3: the producer writes new paths and the Deployment mounts both, or swaps in one
     render.
   - Certificate and Secret renames are a separate rollout after the roll (decision 11).

**What can't share a PR:** a service's expand and its producer change. The gate between them is a running image.

## Open questions for the owner

- **Q1. Names (punted; build with these names for now).** `agentplane/net/transport.proto`, package
  `agentplane.net.transport`, messages `Transport`, `ServiceIdentity`, `ServicePeer`, `UrlPeer`, enum `Service`. Alternatives: put them in `peertls` (mixes old and
  new during the roll), or name the arms `mtls` / `server_tls` / `insecure` (matching `peertls.Security`).
