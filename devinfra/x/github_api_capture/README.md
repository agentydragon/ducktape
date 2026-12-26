# GitHub request metadata

`report.py` reads saved mitmproxy flows without replaying requests.
The addon can also be loaded into a live mitmproxy process. It emits JSONL only
for `api.github.com`, retaining timestamps, method, path without query parameters,
user agent, exact query SHA-256, status, GitHub request ID, GraphQL error type/code,
explicit nominal GraphQL cost, and account rate-limit headers. Request duration
can be derived from `started_at` and `completed_at` when completion is available.

It omits auth headers, variables, query text, response payloads, error messages,
and unrelated destinations. User agent is a client hint, not process identity.
Paths can still identify private repositories; review metadata before publication.
Transport failures remain visible without their potentially sensitive error text.

`nominal_graphql_cost: null` means unknown, including responses that do not select
`rateLimit.cost`. It is never zero-filled or inferred from `x-ratelimit-used`.
That header describes the shared account bucket: concurrent callers, reset
boundaries, and [timeout penalties](https://github.blog/changelog/2025-07-21-including-timeouts-in-primary-rate-limits/)
prevent interpreting its difference as this request's cost. An accounting residual
alone cannot prove bypass traffic. Error metadata is retained even on HTTP 200.

The source `github.flows` remains a raw capture containing sensitive unrelated
application traffic. This metadata report does not make the source safe to publish.
For offline inspection, load both retained report addons with mitmproxy:

```bash
mitmdump -q -nr /path/to/capture.flows \
  -s devinfra/x/github_api_capture/report.py \
  -s devinfra/x/github_api_capture/cloud_report.py
```

The host relay does not install mitmproxy or a local capture-report command.

## Cloud-mediated GitHub calls

The report also includes three exact `claude.ai` routes: GitHub batch branch status,
compare refs, and installation status. These records include the endpoint, bounded
`caller` tag, exact request-body fingerprint, batch cardinalities, completion/status,
and transport-failure indicator. They exclude session/repository/branch values,
auth headers, other query parameters, and response payloads. Missing cardinalities
remain unknown; an explicitly empty list has cardinality zero.

These are calls to Claude's backend, not observations of its upstream GitHub
requests. The reporter cannot assign GitHub GraphQL cost or query fingerprints
to them. HTTP 200 likewise does not prove every upstream GitHub operation succeeded.

## Optional incremental session WebSocket metadata

As a standalone mitmproxy addon, `session_ws_metadata.py` is default-off.
The central proxy runtime uses its metadata writer; the host relay and offline
report command do not enable live observation. Standalone startup opt-in requires both
`record_cloud_session_ws=true` and `cloud_session_ws_events=<private JSONL path>`
when loading this script with mitmproxy. Changing these options requires restart;
this is not an instruction to restart an existing capture.

It observes only `claude.ai` GET `/v1/sessions/ws/:session/subscribe`, discarding the
session path segment and query. It appends start/message/end records immediately,
plus a 30-second heartbeat with active-flow and cumulative message/parse/write-failure
counts. Each process lifetime has its own start timestamp; each observed connection
gets a locally generated ID. Existing JSONL is appended, not truncated; files are
restricted to 0600 and newly created immediate parent directories to 0700.

Records contain direction, message timestamp, byte length, text/binary kind, and
fixed structural counters. They never contain payloads, commands, tool outputs,
headers, original identifiers, arbitrary keys, or unknown type/tool names. Binary,
over-64-KiB text, invalid JSON, analysis-limit, and unknown-schema messages have an
explicit status and unknown (`null`) structural counts. Recognized envelopes with
unrecognized content blocks count those blocks separately. Write failures leave
traffic untouched, emit only a generic errno log, and appear in cumulative counts
if a later append succeeds. Persistent output failure requires checking the proxy
log and missing heartbeats; there is no independent delivery channel.

These are observed message shapes, not unique or executed tool calls. Streamed
tool starts and full assistant messages can describe the same call; the addon does
not retain IDs to deduplicate, reassemble input deltas, or inspect commands. It
cannot identify which tools issued GitHub requests or assign GraphQL cost. Mitmproxy
reassembles fragmented WebSocket frames before this hook; control frames are not
message observations. Connections already open before addon startup are not covered.

The loopback integration test holds one real WebSocket open across multiple text
and binary exchanges and reads its metadata before close. It also flushes mitmproxy's
Save stream and verifies the open flow is absent, then verifies the completed raw
flow after close/shutdown. Appending closes the metadata file each time for immediate
reader visibility; this is not an fsync/power-loss durability guarantee. Neither
this addon nor its tests activate live capture, modify messages, or contact an account.

## Client transport

[Parked proxy](../github_proxy/README.md). If revived, the
[Home Manager module](../github_proxy/nix/github-api-proxy.nix) supplies the relay
and Desktop package for command, desktop actions and OAuth launch. Preserve the
normal profile and sign-in state.

### Authenticated relay

`ducktape.githubApiProxy.enable` defaults to `false`. When enabled,
`github-api-proxy.service` runs Squid as a transport-only relay and requires the
`remote` parent, credential and public CA settings. It authenticates to one HTTPS parent, verifies the parent's
hostname against the standard CA bundle, and never falls back to an origin.
Only the central service intercepts or captures. The relay has no disk/content
cache, access/flow logs, signing key, or local mitigation mode.

`remote.credentialsSopsFile` names the encrypted SOPS source for the host's
credential. It contains separate `username` and `password` fields. Use the [server's client ID format](../github_proxy/central/config.py)
(`[a-z][a-z0-9_-]{0,31}`) and 32 random password bytes as lowercase hex.

```yaml
stringData:
  username: example-desktop
  password: 0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef
```

For the per-host SOPS Kubernetes Secret, Home Manager can select
`stringData/username` and `stringData/password` directly. Use the host's own
file and recipient; do not install another host's credentials. `sops-nix`
renders Squid's secret-bearing configuration into the owner's state directory.
Credentials never enter the Nix store, arguments, or logs. Squid diagnostics
can echo configuration, so its output is discarded; unit status and the bounded
authenticated launcher probe expose failure.

`remote.caCertificate` is a verified, pinned **public** central interception CA
PEM. It is distinct from the public roots used for the outer HTTPS proxy hop.
Desktop trusts it only through the existing app-private NSS mount; proxied CLI
processes receive a private combined bundle. Do not fetch-and-trust a certificate
at startup or modify global browser trust. The private signing key stays central.

The launcher probes `http://mitm.it/` through the relay. The central endpoint must
answer this request only after outer TLS and Basic authentication, with a bounded
constant `200` response and no origin request. A listening local socket alone is
not readiness. Missing credentials, rejected authentication, unavailable parents,
and untrusted or mismatched certificates fail closed.

The relay is not a host firewall: applications that do not select this proxy and
Chromium's normal loopback bypass remain outside its coverage.
The authenticated identifier names the configured credential, not a process.
Desktop and opt-in `claude-proxied` sessions share this relay and credential.

### Workstation ownership

No active host imports this module. The [parked chart](../github_proxy/k8s/README.md)
needs new per-host credentials. Rotate the central Secret and corresponding
Home Manager configuration together, then restart the relay. The unit requires
`sops-nix.service`.

<../github_proxy/nix/github-api-proxy-ca.pem> pins only the public
`tls.crt` from Secret `github-api-proxy/github-api-proxy-interception-ca`.
Its SHA-256 fingerprint is
`6F:51:AD:39:F5:B9:7D:B7:E2:FB:6D:96:50:91:70:7F:74:CC:05:CB:1F:DB:90:6E:36:D2:A1:8E:3B:54:0C:55`.
Certificate renewal requires explicit pin verification and app trust migration;
the launcher never downloads a replacement. The parked Certificate definition is
<../../../cluster/cdk8s/x/github_api_proxy/proxy.py>.

### Migration and retirement

Do not activate the relay until the central authenticated readiness and real
application route are verified. Mitigation is controlled only by the
[central proxy configuration](../github_proxy/central/README.md).

Review the NixOS generation, including the rendered Home Manager unit, pinned
Squid binary, private template and Desktop package. Standalone Home Manager
activation can leave NixOS-owned packages behind. Even `DRY_RUN=1` hooks can
restart services or authenticate.

Check for [historical overrides and GC roots](../github_proxy/debug/github_graphql_exhaustion/desktop_proxy.md)
before restarting or cleaning up. A drop-in can replace `ExecStart` with a
truncating capture command. Verify ownership and get approval before removing
overrides, keys or profile bridges. Preserve captures, sign-in state and operator
replacements. The WebSocket recorder also used `session-ws-metadata-gcroot` and
`session-ws-metadata-service-gcroot` under `~/.local/state/github-api-proxy/`.
