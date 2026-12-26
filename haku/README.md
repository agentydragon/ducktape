# Haku · Personal background agent

[Contract](SPEC.md) · [Work list](TODO.md) · [Design decisions](PLAN.md) · [Security](docs/security.md)

Named for the dragon in Spirited Away who needs his name kept in writing.
Haku owns its method, memory and UI. Start with `AGENTS.md`, `SOUL.md` and
`MEMORY.md` in `haku-state`. Ducktape holds the runtime entrypoints,
deployment configuration and operator-controlled boundaries.

## Where things live

- [Claude Code web routine](runtime/claude_web_env/README.md) ·
  [run procedure entrypoint](runtime/claude_web_env/run.md) ·
  [Agentplane preset](../cluster/cdk8s/agentplane/staging_config.py)
- [Trusted Console](console/README.md) · [iframe containment](console/docs/containment.md)
- [Cluster wiring](../cluster/cdk8s/haku/) · [manifests](../cluster/k8s/haku/) ·
  [mailbox](../cluster/k8s/haku/mailbox/README.md) (`haku@allegedly.works`)
- [Runtime options](plans/runtime_options.md) · [parked Managed Agents](runtime/x/managed_agent/README.md)
- [CLI delivery](plans/haku_tooling_delivery.md) · [deferred CI caching](plans/ci_warm_bazel_server.md)
