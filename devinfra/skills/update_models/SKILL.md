---
name: update_models
description: >
  Keep Ducktape's model rosters current: each account offers only the newest version it can serve of each
  model class, in the shared catalog, LiteLLM, Agentplane, CLIProxyAPI and the clients. Finds new and
  retired models, adds and removes routes together, and opens PRs tagged #upgrades. Use for scheduled
  upgrades, when a provider releases or retires a model, or when asked to refresh or prune model lists.
---

# Update the model rosters

For each account, keep one version of each model class it offers: the newest one that account can serve. Add the new
version and remove the old one in the same PR.

- **Account:** whose credentials serve the model, as in the
  [catalog](https://github.com/agentydragon/ducktape/blob/devel/model_catalog/README.md). A ChatGPT subscription and the
  OpenAI API are two accounts and can be at different versions.
- **Class:** a line the provider versions separately, such as Opus, Sonnet, Haiku and Fable; Astra, Sol, Terra and Luna;
  Gemini Pro, Flash and Flash-Lite. Classes advance separately: GPT-6 Luna stays while it is the newest Luna, even if
  Astra is at 6.3.
- **One ID per model.** If a dated ID and a `-latest` alias name the same model, keep one.

Not covered: the models we host on our own hardware (Basalt), which are chosen by measurement. Classes we don't offer
are not added automatically; if one looks useful, [mention it](#4-open-prs).

## 1. Find what is newest

Read the live sources. Don't use memory or search summaries, which are often a version behind.

| Account              | Source                                                                                                                                                    |
| -------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- |
| OpenAI API           | `https://developers.openai.com/api/docs/{models,models/all,deprecations}.md`                                                                              |
| Anthropic API        | `https://platform.claude.com/docs/en/about-claude/{models/overview,model-deprecations}.md`                                                                |
| Gemini API           | `https://ai.google.dev/gemini-api/docs/{models,deprecations}.md.txt`                                                                                      |
| Mistral              | `https://docs.mistral.ai/models.md`, including its table of retired models                                                                                |
| Groq                 | `https://console.groq.com/docs/models.md`                                                                                                                 |
| CLIProxyAPI accounts | `https://raw.githubusercontent.com/router-for-me/models/main/models.json`: `codex-*` for ChatGPT, `claude` for the Claude subscription, and `antigravity` |

A CLIProxyAPI account serves a model only if the proxy's model list has it. Keep that list current as described in
[CLIProxyAPI's model lists](#cliproxyapis-model-lists).

Take context and output limits, efforts and capabilities from the model's own page. Unknown facts stay unset.

Skip previews while the class has a stable version, unless the roster already uses one on purpose.

## 2. Check that the account can serve it

A published model may still be missing from our account, our gateway or our quota. Check every account we serve models
from, including Antigravity. Send one small request, and check that it completes and returns the requested model ID. Try
each reasoning effort you plan to offer.

From outside the cluster, send it from an Agentplane `sandbox` box to
`http://litellm.litellm.svc.cluster.local:4000`. Use the placeholder credential of a PolicySet you hold:

| PolicySet               | Covers                                                                                                                   | Access                                                                                       |
| ----------------------- | ------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------------------------------- |
| `inference-experiments` | Gemini API, Mistral, and the Haiku and Luna API routes                                                                   | `claude-ai` holds it. `GET /v1/models` lists the exact routes.                               |
| `inference-all-models`  | every route, including Antigravity, the ChatGPT and Claude subscriptions, and the larger OpenAI and Anthropic API models | Ask for a temporary grant as in Agentplane's `/actions/grants.md`. The operator approves it. |

Both sets cover only routes that are already deployed. To check the rest:

- **The model list is deployed, the route isn't:** the `cli-proxy-api` ConfigMap `models` and the proxy's log show whether the
  proxy loaded the list. `claude-ai` can read both with `kubectl`.
- **What Antigravity offers our account:** `fetchAvailableModels` through CLIProxyAPI's management API, as in
  [the Antigravity notes](https://github.com/agentydragon/ducktape/blob/devel/model_catalog/antigravity_limits.md). That
  needs the management key, so ask the operator to run or approve it. Upstream's `antigravity` section is not proof: it
  has listed models our account didn't have.
- **After the route is deployed:** send the request then, and report the result on the PR.

Ask for a grant only when a PR needs it, and once per run. Don't wait for the answer.

**If you can't check a model, open the PR as a draft.** Start the description with the exact request that is missing. If
a check fails, keep the old model. Put a comment with the error and the date beside the new one, as the catalog does for
Antigravity, and recheck it next time.

## 3. Change every roster together

Start with `model_catalog/`. Most consumers are generated from it, but these also name models:

- `model_catalog/{catalog,policies,nix}.py`: routes, lanes, fallbacks, hidden aliases and wrapper choices.
- `cluster/cdk8s/agentplane/`: pickers, presets, compaction groups and the pinned Codex catalog.
- `cluster/cdk8s/{litellm,cli_proxy_api,public_coder}/`, including route filters and overlays made for one version.
- `nix/home/`, `cluster/images/`, `props/deploy/config.toml`, `haku/` and `x/`: defaults written as plain strings.

Then search the repo, and `agentydragon/gaffer-private`, for every ID you remove. Point each remaining use at the
new version, or keep it on purpose. Leave these alone:

- recorded results, dated measurements, captured payloads, price history and `props/specimens/`;
- test data where the model name doesn't matter;
- names upstream needs, such as the full list in a vendored catalog.

Names that carry a version, such as `GPT6_2_ASTRA_RESPONSES`, move with it. Delete comments, workarounds and limits that
only applied to the removed version. Regenerate what the catalog feeds, as its README describes.

**Before removing a route**, check who still uses it: LiteLLM's recent requests by model and key, open Agentplane
Sessions set to it, and the clients in LiteLLM's
[Compatibility section](https://github.com/agentydragon/ducktape/blob/devel/cluster/cdk8s/litellm/README.md#compatibility).
A Session on a removed model can't continue until someone picks another one. Say how many there are.

### CLIProxyAPI's model lists

CLIProxyAPI checks each request against a list of models and rejects an unknown ID before it reaches the provider. So a
new ChatGPT, Claude subscription or Antigravity model needs the list first and the route second. Three files are involved:

| File                                                      | Used for                                           | Updated by                                                           |
| --------------------------------------------------------- | -------------------------------------------------- | -------------------------------------------------------------------- |
| `models.json` from `router-for-me/models`                 | which models each account serves, limits, efforts  | us: `upstream-models.json` in `cluster/cdk8s/cli_proxy_api/`         |
| `codex_client_models.json` from the same repo             | what the proxy tells Codex clients about a model   | the proxy itself, every 3 hours                                      |
| `codex-rs/models-manager/models.json` from `openai/codex` | what Agentplane tells Codex; every route needs one | us: `codex_model_catalog` in `devinfra/bazel/artifacts.MODULE.bazel` |

To refresh `upstream-models.json`:

1. Copy the whole file from one upstream commit, unedited, and put that commit in the
   [CLIProxyAPI README](https://github.com/agentydragon/ducktape/blob/devel/cluster/cdk8s/cli_proxy_api/README.md#models).
2. Compare the old and new `codex-*`, `claude` and `antigravity` sections. Every model we route to must still be there.
   Report changed limits and efforts, and update the catalog to match.
3. A model upstream lacks goes in its own overlay file, with a link to the upstream PR, never into the snapshot. Delete
   an overlay, and the code that merges it, once upstream has the model. Generation fails if both have it. Compare the two
   entries first, because upstream's may offer more.
4. Check that the pinned proxy version can read the file: `validateModelsCatalog` in its source rejects empty and
   duplicate IDs, and newer fields need a newer proxy.

A bad file doesn't stop the proxy. It logs `model catalog rejected` or `model catalog refresh failed`, and keeps its last
list, which after a restart is the older one built into the image. A changed file is read within 3 hours, or at
a restart. So put the list and the route in two stacked PRs. Keep the route a draft until the list is deployed, the log
is clean, and a request through the proxy succeeds.

For Codex's list, follow
[its update steps](https://github.com/agentydragon/ducktape/blob/devel/model_catalog/client_budgets.md#codex-local-model-catalogue-2026-10-10)
and run `//cluster/cdk8s/agentplane:test_codex_models`.

## 4. Open PRs

Put changes that share a provider in one PR. Keep these apart from it:

- a model whose behavior change needs code or prompt changes;
- an evaluation or grader model, because its results stop being comparable with earlier ones;
- a much higher price for the same work.

If one needs another to merge first, such as CLIProxyAPI's model list before the route that uses it, stack them.

Follow [ready or draft](https://github.com/agentydragon/ducktape/blob/devel/devinfra/skills/update_deps/SKILL.md#ready-or-draft),
[worth a look](https://github.com/agentydragon/ducktape/blob/devel/devinfra/skills/update_deps/SKILL.md#worth-a-look) and
[tags](https://github.com/agentydragon/ducktape/blob/devel/devinfra/skills/update_deps/SKILL.md#tags) from the `update_deps` skill.

The description has a table with account, class, old version, new version, source and the result of the test request.
Below it, list changes in price, limits, default effort and API behavior, retirement dates within three months, and
classes kept at an older version with the reason.
