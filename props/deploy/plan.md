# Props cluster deployment — TODOs

Props Flux is suspended in [`flux-kustomization.yaml`](flux-kustomization.yaml). These are
Langfuse tasks for a deliberate revival.

## Langfuse

- [ ] **TODO(tracing):** On revival, configure Langfuse traces for every API shape in
      [`config.toml`](config.toml). Keep one live smoke per configured shape when changing routing.

- [ ] **TODO(reliability): ClickHouse backup** — Langfuse uses the shared
      replicated ClickHouse cluster (`cluster/cdk8s/clickhouse/README.md`).
      Add an explicit backup/export and restore path before treating Langfuse
      traces as durable history; replication alone does not provide a backup.
