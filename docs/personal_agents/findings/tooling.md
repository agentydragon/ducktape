# Tooling and local testing

[Findings index](README.md) · [Open work](../../../plans/personal_agents/TODO.md)

## F12. OpenShell Docker driver and local Kubernetes

`openshell-gateway --help` explains the in-cluster choice of Kubernetes
driver ([F11](openshell.md)). With `OPENSHELL_DRIVERS=docker` the stock
gateway initialized against a local Docker socket.

```text
--drivers <DRIVERS>   [env: OPENSHELL_DRIVERS=]
  Accepts a comma-delimited list such as `kubernetes` or `kubernetes,podman`.
  When unset, the gateway auto-detects the driver based on the runtime
  environment (Kubernetes → Podman → Docker).
```

```text
INFO openshell_server: Using compute driver driver=docker
INFO openshell_server: Server listening address=0.0.0.0:8080
```

- Image UID/GID `1000:1000`. Set writable `HOME` or `XDG_STATE_HOME`
  (`failed to create /.local/state/openshell/gateway — Permission denied`).
  Inaccessible `root:docker` socket produced only
  `Error in the hyper legacy client: client error (Connect)`.
- Gateway image lacked the client. Installer returned `502`, release lookup
  failed. [F13](openshell.md) later reached `SANDBOX_PHASE_READY` via gRPC
  locally. Cluster admission for a privileged Docker-in-Docker Pod and
  second gateway remains untested. The old privileged sandbox namespace
  alone gave no such guarantee.

### Local cluster

Docker `29.3.1`, overlayfs, UID 0 with broad capabilities, cgroup v1.
Nested systemd in the `kind` node failed to mount its hierarchy.
`k3s` ran without it.

```text
kind v0.30.0 / kindest/node:v1.34.0
  INFO: detected cgroup v1
  Failed to mount cgroup at /sys/fs/cgroup/systemd: Operation not permitted
  [!!!!!!] Failed to mount API filesystems.  Exiting PID 1...

k3d v5.8.3 / k3s v1.31.5  -> cluster up in ~30s, node Ready
```

Use `k3d` unless testing real Cilium, Authentik, Flux or LiteLLM integration.
Set a separate `KUBECONFIG` first. `k3d cluster create` switches contexts.

## F20. Trace attribution and read cost

One day of aggregate counts in `langfuse-litellm-project`. Caller labels
below inferred from model use in this experiment.

```text
glm-5.2              traces=361     the z.ai lane (other agents)
gpt-5.6-sol          traces=25      public-coder-agent
gemini-embedding-2   traces=10      public-coder-agent memory search
gpt-oss:20b          traces=10      ollama
gpt-5.6-luna         traces=7       public-coder-agent
gpt-5.6-terra        traces=1
None                 traces=403
```

Public Coder alone used `gemini-embedding-2` for memory search.
A sampled trace included both input and output (C4/C6).
`user_api_key_alias` was absent. The JSON string in
`metadata.attributes.metadata` included `user_api_key_hash`. Shared models
make caller inference unreliable.
[Current export path](../../../cluster/cdk8s/litellm/docs/langfuse_tracing.md).

Full bodies included entire `CLAUDE.md` files. `langfuse-web` restarted
twice during reads. Ingestion on `langfuse-worker` continued.

```text
limit=5,  45 min   ->  7s
limit=20, 45 min   -> 18s
limit=25, 3 h      -> timeout, then langfuse-web exit 134 (SIGABRT, 2Gi limit)
limit=100, 8 h     -> "Empty reply from server", same abort
/api/public/metrics/daily, 1 day  -> 1.4s
```

Prefer aggregates for counts. For bodies, start with `limit <= 5` and a short window.

## Context probe cost

[Probe](../../../openai_utils/probe_context_window.py) on the historical
`glm-5.2-anthropic` route accepted 1,037,527 input tokens. Above ~1.04M,
HTTP 200 with `input_tokens: 0` triggered `TRUNCATED`. Ceiling unknown.
The 1,000,000 declaration was unverified on seven sibling routes and
`maxTokens: 96000` unmeasured on all eight.

A 1M-wide bisection at 2,000-token precision spent ~5M input tokens.
Three of six `codex-*` searches targeted routes later dropped.
`--calibrate` **sends** ~1,000 tokens per model. Compare reported usage
with filler density. The probe varies the prefix to avoid prompt cache hits.
