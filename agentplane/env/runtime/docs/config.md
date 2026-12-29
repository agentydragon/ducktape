# Environment Runtime configuration

Pods and VMs start the same executable with the same configuration contract:

```sh
/run/agentplane/environment/bin/agentplane-environment-runtime \
  --config /run/agentplane/config/environment-runtime.json \
  --launch-file /run/agentplane/sandbox/launch.pb
```

Both arguments are required. Unknown flags, positional arguments and unsupported versions fail before
Runtime opens state. Unknown settings are logged and ignored. The binary launch reader skips unknown
fields except the retired Environment namespace tag, which would supply a second identity pin.
The executable name does not select a mode. Both file schemas, with their
protovalidate rules, are in [`config.proto`](../../config.proto);
[`configuration.go`](../../configuration/configuration.go) adds the address, URL and budget-headroom checks and
composes them into the runtime configuration. The [protocol contract](../SPEC.md) covers Session behavior.

## Ownership and composition

1. The template writes `environment-runtime.json`: endpoints, paths, providers, environment declarations,
   platform instructions and isolation policy. `environment_pod.py` writes Pod configuration;
   `environment_guest.py` writes VM configuration using the same schema.
2. The image supplies only explicitly inherited environment names. Provider `token_env` fields
   name Environment Runtime variables containing credential placeholders; tokens are not serialized in the file.
3. The Environment Controller supplies `launch.pb`, a binary Launch protobuf containing the
   Environment name and UID, required control credential URI, Session storage scope and optional HarnessStore Volume UID.
   Pod and guest commands pass that file directly. A missing or invalid binary fails startup.
   Runtime validates the optional HarnessStore UID from this file. Deployment policy and
   platform instructions cannot be supplied by it.
4. `SessionSpec.placement.environment_hosted` supplies the exact environment and native harness;
   the spec also supplies absolute working directory, model, optional reasoning effort, task
   instructions and Session setup. Central sampler V1 is admitted by the separate
   `central_sampler_v1` placement and is not handled by this native Runtime. A Session cannot raise
   template resource limits.

The loader resolves `environment_runtime_environment` against the process environment, overlays its explicit
values, and resolves `harness_environment` against that result. In each declaration `inherit` is an
allowlist of names, and `values` is a map that takes precedence over inherited values. Missing
inherited names are omitted with a warning. Undeclared process variables never enter harnesses.
VM services also receive systemd-generated service metadata. Login-environment defaults are
disabled; the configured environment values override manager defaults. Environment Runtime-only credentials
and telemetry are not inherited by the manager-launched process. All validation completes before
Environment Runtime environment changes or state ownership begins.

## File fields

`environment-runtime.json` is a JSON object with `version: 3`.

| Field                             | Meaning                                                                                                                                                                                                                                        |
| --------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `session_reconcile_concurrency`   | Optional positive count of concurrent Session COSI reconciliations; defaults to `16` and does not limit Session admission.                                                                                                                     |
| `state_dir`                       | Required absolute path of the state volume: Session journals, harness homes and Session records; deployed as `/state`.                                                                                                                         |
| `initialization_cwd`              | Ignored. Templates still supply the absolute path for older Runtimes that require it on restart.                                                                                                                                               |
| `workspace_root`                  | Optional absolute directory constraining Session working directories. Omission permits requested absolute paths directly.                                                                                                                      |
| `control`                         | Required Environment Runtime listener with `listen_address` (`host:port`) and explicit `security` (`mtls` or `insecure`).                                                                                                                      |
| `ingress`                         | Required History ingress endpoint: `target` (`host:port`) plus exactly one credential, `bearer` or `svid` (`server_uri` and sidecar `proxy_address`). Deployed Environments use `svid`; it remains independent of Environment Runtime control. |
| `model_config_target`             | Local sidecar gRPC `host:port` for Claude model budgets; the sidecar supplies SVID authentication. Without it, Claude Session admission fails.                                                                                                 |
| `platform_instructions`           | Required deployment-wide Session guidance, rendered from the shared `session_instructions/platform_instructions.j2`.                                                                                                                           |
| `environment_runtime_environment` | Optional `inherit` names and `values` map applied to Environment Runtime itself.                                                                                                                                                               |
| `harness_environment`             | Required `inherit` names and `values` map defining the native process environment.                                                                                                                                                             |
| `claude`, `codex`                 | Optional provider objects: absolute `binary`, HTTP(S) `base_url`, and `token_env`. An omitted provider is disabled.                                                                                                                            |
| `environment`                     | Required tagged Pod or VM policy, including the optional executor.                                                                                                                                                                             |
| `codex_readiness`                 | Optional independent Codex executor and app-server readiness windows in positive integer milliseconds.                                                                                                                                         |
| `debug_checkpoint`                | Optional test-only object containing nonempty `name` and `command_id`.                                                                                                                                                                         |

`codex.turn_diff_notifications` is an optional boolean, disabled when omitted or `false`.
`codex.config` is an optional map from dotted Codex config keys to scalars or arrays of scalars. Runtime passes each as a `-c key=value` override to the shared app-server. Overrides are Codex's highest-precedence layer, above `$CODEX_HOME/config.toml` and a workspace's `.codex/config.toml`. Examples: `model_providers.agentplane.request_max_retries` and `.stream_max_retries` (Codex's defaults are 4 and 5; it caps each at 100) and `.stream_idle_timeout_ms`. Startup rejects keys Agentplane sets itself (provider wiring, approval and sandbox policy, feature flags) and their ancestors. **Gotcha:** Codex ignores unknown keys silently and rejects a wrongly typed value only when the app-server starts; check a new key against `codex-rs/core/config.schema.json`.
Set it to `true` to receive and retain Codex's aggregate `turn/diff/updated` notifications
for debugging. The setting applies to the shared app-server connection and every Codex
Session hosted by this Environment Runtime. It takes effect at app-server initialization;
restart Environment Runtime after changing it. When disabled, initialization opts out of
that notification at Codex, before any frame reaches the Session journal or History.

`codex_readiness` accepts these optional positive Durations. Omitted fields keep the listed
defaults; each window is configured independently.

| Field                            | Default |
| -------------------------------- | ------: |
| `exec_server_ready_timeout`      |   `20s` |
| `exec_server_probe_timeout`      |    `2s` |
| `exec_server_probe_interval`     | `100ms` |
| `exec_server_dependency_timeout` |   `30s` |
| `app_server_start_timeout`       |   `90s` |
| `app_server_initialize_timeout`  |   `60s` |

**Gotcha:** the executor readiness window starts before launch and covers the whole protocol probe; a
failed generation is fenced and replaced. The app-server's dependency wait does not restart for that
successor, so it must cover at least one failed readiness window plus a successor start. Emulated
VM fixtures set both explicitly.

`control` always serves the Environment Runtime protocol. Its required `security` sets exactly one of `mtls` (TLS
paths) or `insecure`; there is no default. The deprecated `mode` string (with `tls`) is still read. Cluster and k3s
templates select `mtls` with absolute TLS paths:

```json
{
  "listen_address": "0.0.0.0:9090",
  "security": {
    "mtls": {
      "cert_file": "/run/agentplane/environment-runtime-tls/tls.crt",
      "key_file": "/run/agentplane/environment-runtime-tls/tls.key",
      "ca_file": "/run/agentplane/environment-runtime-trust/ca-certificates.crt"
    }
  }
}
```

Every launch requires a canonical workload `environment.control_uri` whose registration name matches
the Environment, including in plaintext tests. With `mtls`, Runtime checks the complete server
certificate URI against that pin, including the credential ID, for both file and Workload API
credentials. The Environment UID is a separate fence. See the
[launch upgrade and rollback checks](../../../controlplane/environments/SPEC.md#rolling-upgrade-of-environment-addresses).

The Environments proxy presents `spiffe://agentplane/runtime-proxy`, and the Controller presents
`spiffe://agentplane/sandbox-controller` for observe-only state watches. Both directions require mTLS. `ca_file` verifies the local chain and the services the Runtime dials. The optional absolute
`client_ca_file` replaces it for control client certificates, so the control listener can trust
the Agentplane workload CA alone; without it, `ca_file` verifies clients too. It cannot be combined
with `workload_api_socket`. Missing, malformed or expired credentials fail; they never select plaintext.

Tests may explicitly select `"security": {"insecure": {}}`.
This serves plaintext without peer authentication. Environments selects the same transport through its Runtime proxy `runner_security`. Environment,
incarnation and boot-ID fencing still apply; that metadata is not an authenticated identity.
Environment Controller provisioning continues to require cert-manager-issued credentials in every
cluster/k3s stack. Environment Runtime control has no bearer credential. Its History endpoint
takes either a `bearer` or an `svid`; `cluster/cdk8s/agentplane/environment_pod.py` renders the
`svid` form with a sidecar `proxy_address`, while `cluster/k8s` staging selects that same SVID route,
so an Environment dials History through the sidecar over TLS with no bearer.

The control listener serves the standard gRPC health API and reports `SERVING` once local Environment Runtime
startup completes, before a state watch connects. The Controller starts observe-only
`EnvironmentRuntime.WatchState` with the Environment UID and current workload Pod UID.
The Environment Runtime adopts that incarnation before sending facts, then sends changed state and a ten-second
heartbeat. Environments proxy replicas watch the accepted binding without replacing it; the retired
Gateway SVID has no Runtime admission. Unary calls and executor streams carry the Environment UID, incarnation UID and Environment Runtime boot ID.
`Executor.OpenSession` owns one local Codex
connection per server stream. Typed unary process and file calls use the returned session ID.
The adapter retains the existing per-Environment Runtime open-connection and per-native-frame limits, without adding
persistence, operation receipts or execution configuration.

`environment.supervision` selects how Runtime supervises local children.

- `"pid1"` uses the Runtime process as PID 1 in its private PID namespace. Kubernetes owns
  the container resource limits.
- `"systemd"` requires `resources`, non-root `agent_uid` and `agent_gid`, and absolute
  `block_devices`. `console_autologin` defaults to false.

Set `environment.executor.max_open_connections` to a positive integer to limit open and opening
executor connections per Runtime (default 32). Both native and Codex reject excess opens with
`ResourceExhausted`. This budget is independent of the native session limit.

Set `environment.executor.max_outstanding_calls_per_connection` to a positive integer to limit
running and queued calls on each connection (default 64). Both adapters reject excess calls with
`ResourceExhausted`. Canceling a caller does not free a slot while its work is still running.
Leave the key absent in pod and VM settings until all Runtime versions that can read them
support the field, including rollback images.

`environment.executor.transport` sets Runtime's forwarding limits for held `OpenSession` streams.
Omitting it preserves these defaults:

```json
{
  "native_send_timeout": "10s",
  "codex_send_timeout": "10s",
  "codex_dial_timeout": "20s",
  "codex_notification_queue_capacity": 4
}
```

Supply all four values together. The positive send timeouts apply to each initial response and
subsequent notification. The dial timeout covers the Codex WebSocket handshake. Each Codex
connection buffers 1–65536 notifications before backpressuring its reader. Larger queues can
retain more frame data per connection.

Set `Environment.pod_executor_transport` for Pods or `Environment.vm_executor.transport` for
VMs once all Runtime images, including rollback images, support the block. Until then leave it
absent so old readers can restart with the same settings.

Both supervision modes support an optional `executor` with required loopback `url`, `owner` and
`placement`. The `owner` starts and fences the executor service process. `placement` controls
where that executor runs native commands. The native implementation also requires `shell` with
`name` (`bash`, `sh` or `zsh`) and `path` (an absolute executable path in that environment).
Staging sets `bash` at `/bin/bash` in the Pod companion and at `/run/current-system/sw/bin/bash`
in KubeVirt guests. The upstream `codex` implementation discovers its own shell
and rejects this setting.

| Owner                                 | Required settings                                                                          | Allowed placement                                    |
| ------------------------------------- | ------------------------------------------------------------------------------------------ | ---------------------------------------------------- |
| `{"companion": {"socket": "/run/…"}}` | PID 1 Runtime supervision and an absolute ownership socket to the separate companion PID 1 | `direct`                                             |
| `{"systemd": {}}`                     | systemd Runtime supervision and the guest's `resources.executor` budget                    | `direct` or `systemd` with the native implementation |

`placement: "direct"` runs commands in the executor process domain. `placement: "systemd"` runs
native commands in separate transient units under the shared `agentplane-commands.slice`.

The VM `resources` object contains `guest_memory_bytes`, `guest_vcpu_count`, `os_reserve_bytes`,
`service_memory_high_bytes`, `service_memory_max_bytes`, `service_cpu_quota_micros`,
`service_pids_max`, and `aggregate`/`process` harness budgets. Supply the `executor` budget with
the VM executor endpoint and the `executor_workload` budget with `systemd` placement. The workload
budget covers all executor command units collectively. Each budget contains `memory_max_bytes`, `cpu_quota_micros` per fixed
100,000 µs period, `pids_max`, `read_bps`, `write_bps`, `read_iops` and `write_iops`. Environment Runtime derives
cgroup limits from these budgets; the document contains each budget once. Process memory/CPU/PID
ceilings must fit the harness aggregate. The harness, executor and executor workload caps together must fit
the enclosing memory high threshold and leave PID headroom for Runtime and supervisors. Each CPU quota must
fit the enclosing service quota.

Omitting `environment.executor` selects local tools. An executor requires Codex, and its endpoint
must be `ws://127.0.0.1:<nonzero port>`. `CODEX_EXEC_SERVER_URL` belongs to Environment Runtime and is rejected in
the harness environment. Lifecycle, recovery and scope are documented in
[Codex executor isolation](../execution/docs/codex_executor.md).

Version 3 replaces `environment.kind` with explicit `environment.supervision`, moves
the companion socket under `executor.owner`, and requires `owner` and `placement` for
every configured executor. Version 2 and version 3 readers reject the other wire version.
Deploy the matching runner disk, KubeVirt root and ConfigMaps in one cutover.
The guest root consumes `environment.supervision` in its boot settings and supplies
`agentplane-commands.slice`.

For the native executor shell rollout, first deploy compatible reader images for the runner disk
and KubeVirt while the ConfigMaps still omit `executor.shell`. Verify their pins before
applying ConfigMaps with the field. The images that require the field can roll out once the ConfigMaps
supply it. To roll back, restore the compatible reader images before removing `executor.shell`, then
verify fresh Pod and guest executor sessions can open before rolling farther back.

## Startup and command deadlines

Set `Environment.runtime_deadlines` to a `RuntimeDeadlines` message to render the same policy
in Pod and VM settings. Supply the four startup and command durations. The session watch write
timeout is optional. Each duration must be positive and at most 2147483647 seconds.
Omitting the block keeps the following defaults:

```json
{
  "deadlines": {
    "session_startup": "90s",
    "command_startup": "30s",
    "command_message": "5s",
    "command_fence": "90s",
    "session_watch_write_timeout": "10s"
  }
}
```

`session_startup` bounds initial Session recovery and drain before Runtime listens for Gateway
control. `session_watch_write_timeout` bounds each Session upsert and caught-up write to a slow
reader, defaulting to 10s even in older deadline blocks. The command deadlines apply to systemd command placement: the launch handshake (including
the transient helper), individual protocol reply and control writes, and release or failed-start
cleanup. They do not limit how long a running command can execute.

Leave the block absent in staging until all Pod and VM images that can start from these settings,
including rollback images, support it. Older readers may reject it or ignore the overrides.

## Shared layout

The delivery mechanism differs: a Pod mounts ConfigMaps, while a VM mounts read-only ConfigMap disks.
The paths consumed by Runtime and tools are identical.

| Path                                                             | Owner and contents                                       |
| ---------------------------------------------------------------- | -------------------------------------------------------- |
| `/run/agentplane/config/environment-runtime.json`                | Template-owned environment configuration.                |
| `/run/agentplane/sandbox/launch.pb`                              | Controller-owned Environment identity and storage scope. |
| `/run/agentplane/trust/ca-certificates.crt`                      | Egress proxy CA bundle.                                  |
| `/run/agentplane/trust/ca-certificates.p12`                      | Java proxy trust store.                                  |
| `/run/agentplane/environment/bin/agentplane-environment-runtime` | Environment, Session and Execution owner; Pod PID 1.     |
| `/run/agentplane/environment/bin/agentplane-execution-service`   | Pod execution companion entrypoint.                      |
| `/state`                                                         | Durable Session journals and native persistence.         |
| `/state/workspaces`                                              | Environment-owned workspace storage.                     |

The Pod also mounts the CA at the system trust location for clients which do not read CA environment
variables. Its environment config is a per-template ConfigMap. The Execution Service companion mounts workspace/home/tmp and tool
configuration; it does not mount environment configuration, provider token variables or projected
sidecar tokens.

Home persistence is explicit template policy. Pod configuration uses `/home/runner`, shared through
an `emptyDir` in isolated mode. VM configuration uses `/state/home` on the state PVC. Before Runtime
starts, the guest moves an existing `/state/workspaces/.home` there when the canonical path is
absent; if both paths exist, either is not a real directory, or the move fails, startup stops without
merging or replacing data. The home shares the state's 10 GiB staging claim with journals and native
state. Image installation paths also remain explicit: `/bin/{claude,codex}` in Pods and
`/run/current-system/sw/bin/{claude,codex}` in the NixOS guest. VM native processes use uid/gid 107,
matching KubeVirt's virtiofs owner; Pod processes use uid/gid 1000.

## VM boot and resource policy

VM boot policy lives in `environment-runtime.json`'s `environment`. `GuestResources` and `Environment` are defined
in [`config.proto`](../../config.proto), whose rules reject fields belonging to the other supervision mode; there
is no separate boot document or executor discriminator.

One typed `Environment.vm_resources` value supplies KubeVirt RAM/vCPU sizing and the VM variant's
resource policy, including boot service limits and harness/executor budgets. `vm.nix` mounts the disks
and installs the shared systemd units; it does not supply an alternate Environment Runtime configuration loader.

Before Environment Runtime starts, systemd invokes the executable's private `--vm-resource-properties` mode
with `environment-runtime.json`. The preflight validates resource relationships and live `/proc/meminfo` before
printing `MemoryHigh`, `MemoryMax`, `MemorySwapMax=0`, `CPUQuota` and `TasksMax`. The maximum must be
below live `MemTotal`, and nominal sizing must leave the configured OS reserve. The helper applies
these properties to `agentplane.slice`, enclosing Runtime, Host, Execution Service, workloads and
executor. The Environment Runtime unit uses `OOMPolicy=continue`. Aggregate and native process cgroups use `memory.oom.group=0`, so a cgroup OOM
selects individual victims. The kernel may select the harness or executor and may kill more processes
if pressure persists. Native leader exit still fences all descendants. Runtime logs OOM counters and
available peak memory before releasing a native service.
See [supervision](../supervision/docs/supervision.md) for the unit hierarchy and startup fence.

`/run/agentplane/config/environment-runtime.env` supplies the VM systemd unit's Environment Runtime-only OpenTelemetry
settings. Pod templates set the corresponding container environment directly.

## Provider, Session and telemetry settings

Deployed providers read `ANTHROPIC_AUTH_TOKEN` and `OPENAI_API_KEY`, set to `unused` in Environment
environments. The sidecar strips Authorization on the exact-origin SVID route, and the LLM ingress
uses its server-held provider key. Claude uses the ingress origin; Codex uses its `/v1` API base.
Claude retains its resolved context budget for resume; Codex obtains metadata from the ingress catalog.

Environment Runtime composes platform instructions, the Session ID and caller task in
that order. They are persisted and must match when reopened. Claude has one process per Session; Codex Sessions are threads
in one shared app-server, with model/effort/cwd/instructions selected per thread.

OpenTelemetry uses the standard `OTEL_*` environment contract, including SDK disable and sampler
settings. Templates set service name, deployment attributes and the local OTLP/gRPC route. Telemetry
variables are Environment Runtime-only unless explicitly included in the harness allowlist. Instrumentation
records protocol/lifecycle metadata without prompts, model content, bodies, credentials or headers.
