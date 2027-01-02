# Model catalogue

Shared Python inputs for Kubernetes and Nix configuration, with no dependency on
cdk8s. Consumers select source models or gateway routes and serialize them at their
own boundary.

- `catalog.py`: account-specific model facts, account/wire identities, named routes,
  compatibility aliases, and ordered rosters. Define named routes **before** rosters;
  a tuple's position or a lookup by slug must not define a named selection.
- `policies.py`: shared client lanes. Each lane has its
  allowed routes and ordered fallback targets together. Authorization, offering a
  model in a picker, and choosing defaults are different decisions.
- `nix.py`: wrapper choices and their model-only JSON projection for Nix Claude Code wrappers.
  Regenerate `claude-wrappers.json` with `bb run //model_catalog:generate_nix`.
  [Remote generation recipe](../devinfra/buildbuddy/docs/remote.md#run-repository-writers-remotely-and-retrieve-a-patch).

The ChatGPT subscription account uses the `chatgpt-sub/` route prefix. LiteLLM
interprets `chatgpt/` as its built-in provider during request preprocessing,
before resolving configured routes; that prefix can initiate interactive login
and block the proxy event loop.

Direct OpenAI API routes use the separate `openai/` provider prefix, even when the
upstream model slug matches a ChatGPT-subscription route. Keep their serving facts
and key authorization separate by account.

Account means whose credentials/account serve a model, not its manufacturer. Shape
means the outbound wire, not the client's endpoint. Unknown facts remain unknown;
comments retain the provenance of published, measured, or configured limits. A
configured context or client override is not evidence of model capacity. Generative
metadata is a `TokenLimits` pair; embeddings use input-only `EmbeddingLimits`.
Unknown limits remain absent; see the
[semantics and remaining provenance gaps](design.md#current-token-limit-shape).

Each account offers only the newest version it can serve of each model class. The
[`update_models` skill](../devinfra/skills/update_models/SKILL.md) says how to refresh
the rosters.

Cluster endpoints, credential references, and environment-specific selections stay
in `cluster/cdk8s`. LiteLLM binds the catalogue's `Upstream` values to deployment
settings in `cluster/cdk8s/litellm/upstreams.py`. Importing this catalogue does not
make Kubernetes generation internals public, or establish deployed availability or
authorization. Runtime services consume their own serialized config schemas; live
probes and acceptance checks inspect deployed APIs or committed artifacts.

See [consumer wiring](../cluster/docs/model_catalog.md) for projections and checks.

## Refactor documentation

- [Design](design.md): goals, ownership, example wiring, rollout and shared vocabulary.
- [Migration inventory](migration_inventory.md): settled boundaries and remaining
  file/consumer disposition decisions.
- [Routing review](routing_review.md) and [options/source audit](routing_options.md):
  routing-first requirements, candidate features and acceptance gaps.
- Supporting research: [LiteLLM metadata](litellm_metadata.md),
  [Antigravity limits](antigravity_limits.md), and [client budgets](client_budgets.md).
- [Tracking issue #9574](https://github.com/agentydragon/ducktape/issues/9574): PR/rollout
  status and parked integrations, including restoration obligations.

## Follow-up

TODO: generate OpenCode provider/model configuration from this catalog, starting from
the current [Atlas inference configuration](../nix/home/modules/atlas-inference.nix), so
route identities and supported limits do not need a second hand-maintained roster.
Keep adapter choice and config serialization at the OpenCode consumer boundary.
