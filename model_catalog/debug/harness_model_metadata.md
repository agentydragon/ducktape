# Harness model-metadata under LiteLLM route names

Historical captures retain the `chatgpt/` prefix used when recorded. Current
subscription routes use `chatgpt-sub/`.

Paths and pins describe the investigation. Agentplane now supplies a
[per-route Codex catalog](../../agentplane/llm_ingress/README.md#codex-model-catalog).

Scope: Claude Code 2.1.252 and Codex 0.152.0 (the `MODULE.bazel` `claude_code_cli_linux_x64` and `agentplane_codex_cli_linux_x64` archives) launched by Agentplane against LiteLLM (`litellm/litellm:1.100.0`, the `tana-litellm-proxy` image, `tana/litellm_proxy/BUILD.bazel`; the LiteLLM source citations in § 1 are from the 1.90.2 package) with the cheap-experiments key. Binary evidence comes from `strings` of the pinned tarballs and from the `openai/codex` source at tag `rust-v0.152.0` (file paths below are in that tree). Live evidence comes from the `hooks` capture scenario of [Agentplane capture probe](../../agentplane/env/native/capture/) run against LiteLLM for both harnesses on 2026-09-03; the captures stay outside Git, as every probe run does.

Claude recognized Haiku by substring. Codex fell back on the two-segment
Luna route. [Rewriting the request](#4-live-check-codex-recognising-the-model-through-litellm)
let Codex recognize Luna and enabled code mode. Its reported window stayed 258400.

## 1. LiteLLM route names and aliasing

### Naming scheme

- `cluster/cdk8s/model_rosters.py:3-45` — `{provider}/{shape}/{model}` (#4823). Provider first because key allowlists match `model_name` prefixes (`model_rosters.py:55-57`); `/` chosen because model slugs are dash-heavy and `/` is LiteLLM's own idiom (lines 47-53). `exposed_name()` at line 92.
- Pinned in three places: `model_rosters.py` rosters, literal locals in `tf/gitops/litellm-keys/main.tf:59-166`, and generated entries in `proxy-config.yaml` (Haiku at 341-347, Luna Responses at 269-279 with the measured 372k window, `CODEX_CONTEXT_WINDOW` in `model_rosters.py`). `cluster/cdk8s/litellm/test_config.py:28-69` pins tf allowlists to rosters and asserts every literal allowlist name is served by the proxy; `test_hidden_model_aliases_target_served_models` does the same for `router_settings.model_group_alias` targets.
- The captures use the `cheap-experiments` key, which remains testing's key. Staging uses `litellm_key.agentplane_staging` in `tf/gitops/litellm-keys/main.tf`, scoped to the native OpenAI and Claude subscription rosters plus the local Ollama chat routes. Runner pods hold neither key: the SandboxTemplate sets `ANTHROPIC_AUTH_TOKEN` and `OPENAI_API_KEY` to an inert value, and the exact-origin SVID route strips the resulting authorization before forwarding to `agentplane-llm-ingress`; only each namespace's ingress holds its real key.
- `proxy-config.yaml:588-595` has a `router_settings.model_group_alias` block, `gpt-6-astra → chatgpt/oai-responses/gpt-6-astra` hidden — the option-1 mechanism below, in place for one slug; `litellm_settings` is only `drop_params` + callbacks (583-587).

### How the existing consumers handle names

- Laptop Claude Code gateways: `nix/home/claude_code/gateway.nix:46-54` set `ANTHROPIC_MODEL=<route>`, optionally `ANTHROPIC_DEFAULT_HAIKU_MODEL=<route>` and `CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY=1`; the comment at 26-31 records that non-Claude route names (`chatgpt/ant-messages/gpt-5.6-luna`, Gemini) make Claude Code assume 200k and need `CLAUDE_CODE_MAX_CONTEXT_TOKENS`.
- `codex-pod` / legacy agent-workspaces image: `cluster/images/agent-workspace/codex-config.toml:10,17` uses `model = "gpt-6-astra"` with a custom `model_providers.litellm` — the bare slug the hidden router alias serves, so Codex 0.153+ matches its bundled Astra metadata instead of falling back (inferred from the matching logic below, not captured).
- Laptop gateways (`codex-clients`, `gemini-clients`, `tana-clients` teams, `main.tf:379,440,493`) rely on team-level `router_settings.fallbacks` (`model: "*"`) so that Claude Code's hard-coded background model slugs (`claude-haiku-4-5-20251001` etc.) get routed somewhere instead of 403ing. A fallback, not a rename.

### What LiteLLM supports (read from the 1.90.2 `litellm` package; the deployed 1.100.0 has not been re-read)

- Model-access check `_can_object_call_model` (`auth_checks.py:3004-3073`): builds `potential_models = [model]`, appends `litellm.model_alias_map[model]` or `llm_router._get_model_from_alias(model)` if the request name is a `router_settings.model_group_alias` key, and allows if **either** the alias or the underlying model passes `_check_model_access_helper` (wildcards via `is_model_allowed_by_pattern`, `auth_checks.py:4485-4566`). So a router alias `claude-haiku-4-5-20251001 → anthropic-api/ant-messages/claude-haiku-4-5-20251001` is accepted by any key whose `models` already contains the target — no Terraform change to allowlists.
- `model_group_alias` values may be `{"model": ..., "hidden": true}` (`router.py:9577-9582`, `_get_model_from_alias` at 10779-10796) so the alias need not appear in `/v1/models`.
- Per-key `aliases`: rewritten in `litellm_pre_call_utils.py:1949` (`_update_model_if_key_alias_exists`), which runs in `add_litellm_data_to_request` _after_ auth (order at 1818-1836). Auth's `_check_model_access_helper` (2950-3001) never reads key aliases, so the alias _name_ must itself be in the key's `models` (or match a wildcard). That collides with `test_terraform_key_allowlists_only_name_models_the_proxy_serves` (`cluster/cdk8s/litellm/test_config.py:64-69`) unless that test learns about aliases.
- Team `model_aliases`: honoured during auth (`_model_in_team_aliases`, `auth_checks.py:2981,3075-3093`) and rewritten pre-call (`litellm_pre_call_utils.py:1874`), but the docstring there says "model_aliases for team models are deprecated ... only applies to legacy non-team-scoped aliases".
- Terraform provider `ncecere/litellm ~> 2.0` (`main.tf:9-12`, `tf/gitops/litellm-keys/BUILD.bazel:15`): `litellm_key` has `aliases: Map(String)` "Model alias mappings"; `litellm_team` has `model_aliases: Map(String)` and `router_settings { fallbacks, context_window_fallbacks }` — no `model_group_alias` on teams (fetched from `internal/provider/resource_key.go` and `resource_team.go` on `main`; the exact version the Bazel mirror resolved could not be read here — no `.terraform.lock.hcl` is checked in for this module and no provider binary was found on disk). Router-level `model_group_alias` is proxy config (`proxy-config.yaml`), not Terraform.

## 2. Claude Code 2.1.252

All from the bundle's strings; the identifiers are the minified names as they appear in it.

- **Normalisation is substring-based.** `_v(e)` lowercases and walks `includes()` checks in generation order: `"claude-fable-5"`, `"claude-opus-5"`, ..., `"claude-sonnet-5"`, ..., `"claude-haiku-4-5"`, `"claude-3-5-haiku"`, ... returning the canonical id. Provider-specific ids (`us.anthropic.…`, `anthropic.…`) are handled first via `Afe`. Nothing requires the string to start with `claude-`; a prefix path is ignored.
- **Static model table** with the Haiku entry: `{id:"claude-haiku-4-5",family:"haiku",…,provider_ids:{first_party:"claude-haiku-4-5-20251001",…,gateway:"claude-haiku-4-5-20251001"},context:{window:200000,supports_1m_suffix:!0},max_output_tokens:{default:32000,upper:64000},pricing:"haiku_45",capabilities:["context_management"]}`; pricing tier `haiku_45:{input:1,output:5,cache_write_5m:1.25,cache_write_1h:2,cache_read:0.1,…}`. Window computation `Zw(e)`: `[1m]` suffix → 1e6; native-1m models → 1e6; else `CLAUDE_CODE_MAX_CONTEXT_TOKENS` **only if** `Qw(e)` (model does not start with `claude-` _and_ is not a known canonical id); else 200000. So for a recognised model the env override is ignored and the table wins.
- **Unknown-model handling**: `Qw`/`RMe` decide "known"; message `… map it in the modelOverrides setting or update Claude Code; CLAUDE_CODE_DISABLE_UNKNOWN_MODEL_WINDOW_ENFORCEMENT=1 restores the previous wait-for-the-API behavior`. `modelOverrides` (settings) maps canonical Anthropic id → provider-specific id; `CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY` fetches `/v1/models?limit=1000` from the gateway and feeds a `runtimeCapabilityLookup` used by `hh(model, capability)` only when the static table has no entry.
- **Feature gating by canonical id**: effort is disabled for `claude-haiku-4-5` (list includes it explicitly; `CLAUDE_CODE_ALWAYS_ENABLE_EFFORT` overrides); interleaved thinking `Ybt` returns false for `claude-haiku-4-5`; extended thinking stays on (`thinking:{type:"enabled",budget_tokens:min(z,maxTokens-1)}`).
- **Alias env vars**: `D5()` returns `ANTHROPIC_DEFAULT_HAIKU_MODEL` verbatim (`Yb` is identity) when set, else the catalog default; same for `dp()`/`Nt()` (sonnet/opus). `K6` maps `haiku|sonnet|opus` to those env vars. `--model haiku` + `ANTHROPIC_DEFAULT_HAIKU_MODEL=<route>` therefore sends the route on the wire and normalises it exactly as today — no metadata gain, only the `haiku` alias label. `ANTHROPIC_DEFAULT_*_MODEL_NAME/_DESCRIPTION/_SUPPORTED_CAPABILITIES` are display/capability overrides for the picker.
- **Provider detection** `Oe()` returns `"gateway"` only for Claude Code's own gateway-auth credential slot; with `ANTHROPIC_BASE_URL`+`ANTHROPIC_AUTH_TOKEN` it is `firstParty` (matches the capture).
- **What Agentplane passes today**: `agentplane/env/native/claude/scenarios.py` `command()` (`--model <route>`, `--effort` when set, `--safe-mode`, `--setting-sources=` etc.) and `environment()` (env: `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL`, `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_MAX_RETRIES`, `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`). No `ANTHROPIC_MODEL`/`ANTHROPIC_DEFAULT_*`. Runner: `agentplane/env/runtime/internal/harnesses/claude/adapter.go` `command()`/`environment()`. The harness tests already rely on substring recognition: `agentplane/env/native/claude/testing/harness.py:14-16` uses `agentplane-test/claude-haiku-4-5-20251001` "the family suffix lets it resolve the model's context window".

### Live evidence (Claude capture)

- Upstream request body: `model: anthropic-api/ant-messages/claude-haiku-4-5-20251001`, `max_tokens: 32000`, `thinking: {type: enabled, budget_tokens: 31999}`, `context_management: clear_thinking_20251015`, path `/v1/messages?beta=true`, three system blocks with `cache_control: ephemeral` on two — i.e. Haiku-appropriate parameters, prompt caching in place (second turn shows `cache_read_input_tokens: 4939`).
- Result frame `modelUsage`: `{"anthropic-api/ant-messages/claude-haiku-4-5-20251001": {…, "costUSD": 0.00796065, "contextWindow": 200000, "maxOutputTokens": 32000, "canonicalModel": "claude-haiku-4-5", "provider": "firstParty", "costBasis": "list"}}` — recognised, priced at Haiku list rates. `system.init.model` echoes the route string (cosmetic). No context-window warning, empty stderr. The upstream response's `model` field is the real `claude-haiku-4-5-20251001` (Anthropic passthrough), which Claude Code ignores in favour of the request name.

## 3. Codex 0.152.0

- **Lookup**: `construct_model_info_from_candidates` (`codex-rs/models-manager/src/manager.rs:654-676`, verified identical in `rust-v0.152.0`): `find_model_by_longest_prefix` (slug must be a _prefix_ of the requested name, 617-633) → `find_model_by_namespaced_suffix` (634-652: split on the first `/`, reject if the suffix still contains `/`, namespace must be `[A-Za-z0-9_-]+`) → `model_info_from_slug` fallback with `used_fallback_model_metadata: true` (`model_info.rs:117-190`; the fallback logs `Unknown model {slug} is used. This will use fallback model metadata.`, present in the binary). Tests pin the behaviour: `manager_tests.rs:776` (`custom/gpt-image` matches), `:793` (`openai-codex/gpt-image` matches), `:808` (`ns1/ns2/<slug>` → fallback). `chatgpt/oai-responses/gpt-5.6-luna` is the rejected two-segment case.
- **Catalog**: bundled `models-manager/models.json` (the 0.152.0 binary embeds the same slugs: `gpt-5.6-sol/terra/luna`, `gpt-5.5`, `gpt-5.4`, …). A remote refresh from `/models` replaces it only under ChatGPT auth (`manager.rs:449-459`); with an API key and a custom provider the bundled list is used (inferred from that condition; not exercised).
- **Fallback vs real `gpt-5.6-luna`** (`model_info.rs:117-190` vs `models.json` entry):

  | field                                                            | fallback (what Agentplane gets)  | `gpt-5.6-luna`                                                                                                      |
  | ---------------------------------------------------------------- | -------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
  | `context_window` / `max_context_window`                          | 272 000 / 272 000, 95% effective | 272 000 / 872 000, 95%                                                                                              |
  | `default_reasoning_summary`                                      | `auto`                           | `none`                                                                                                              |
  | `supported_reasoning_levels` / default                           | empty / none                     | low…max / medium                                                                                                    |
  | `support_verbosity`                                              | false                            | true, default `low`                                                                                                 |
  | `apply_patch_tool_type`                                          | none                             | `freeform`                                                                                                          |
  | `shell_type`                                                     | `unified_exec`                   | `unified_exec`                                                                                                      |
  | `tool_mode`                                                      | none (classic function tools)    | `code_mode_only`                                                                                                    |
  | `prefer_websockets` / `use_responses_lite`                       | false / false                    | true / true                                                                                                         |
  | `truncation_policy`                                              | bytes 10 000                     | tokens 10 000                                                                                                       |
  | `model_messages.instructions_template`                           | generic `prompt.md`              | 17.7 kB GPT-5.6 prompt (Agentplane overrides `base_instructions` anyway, `native/codex/driver.py` `thread_start()`) |
  | `supports_parallel_tool_calls`, `supports_image_detail_original` | false                            | true                                                                                                                |

- **Consumers of the fallback flag** (upstream HEAD of 2026-09-02; the warning string is confirmed in the 0.152.0 binary): per-turn `warning` event (`core/src/session/turn_context.rs:1046-1056`), refuses model switching (`step_activation.rs:91-95`), suppresses the code-mode mismatch warning (`code_mode_warning.rs:13`), skips reasoning-effort validation for sub-agents (`multi_agents_common.rs:381`), disables guardian/review paths. `agentplane/env/native/codex/testing/harness.py:12-14` documents the same consequence from the other side: "a catalog model id switches Codex to code mode (one JS `exec` tool …), while a routed or unknown id keeps the classic function-call shape."
- **Config overrides present in 0.152.0** (occurrence counts in the binary's strings): `model_context_window` (29), `model_reasoning_effort` (26), `model_reasoning_summary` (22), `model_auto_compact_token_limit` (21), `model_verbosity` (21), `model_instructions_file`, `model_catalog_json`. Absent: `model_supports_reasoning_summaries`, `model_max_output_tokens` (0 hits — those keys are gone). `with_config_overrides` (`model_info.rs:25-50`) clamps `model_context_window` to the entry's `max_context_window`, so on fallback metadata it cannot be raised above 272k, whereas on the real Luna entry it can go to 872k (test `manager_tests.rs:732-753`; clamp test `model_info_tests.rs:327`). `model_catalog_json` (`core/src/config/mod.rs:2050-2078`, `thread_manager.rs:376`) loads a full replacement catalog (`{"models":[…]}`), which would allow a copy of the Luna entry under the exact route slug with unwanted flags cleared — but a custom catalog also switches off some features (`session/mod.rs:1341`, `multi_agents.rs:84`, `world_state.rs:48`), and its presence as a plain `config.toml` key in 0.152.0 is inferred from the binary's config-key string table, not exercised.
- **What Agentplane passes today**: `agentplane/env/native/codex/scenarios.py` `config()` (`model_provider = agentplane` with `wire_api = responses`, `base_url`, `env_key = OPENAI_API_KEY`, retries, `approval_policy = never`, features off, no model-metadata overrides), `command()`/`environment()` (argv `-c` overrides + `app-server --listen stdio://`, env `CODEX_HOME`, `OPENAI_API_KEY`, `OPENAI_BASE_URL`); `thread/start` carries `model=<route>` and `config.model_reasoning_effort` (`native/codex/driver.py` `thread_start()`); runner `agentplane/env/runtime/internal/harnesses/codex/adapter.go` `command()`/`environment()`/`handshake()`.

### Live evidence (Codex capture)

- `warning` notification right after `thread/start`: `Model metadata for \`chatgpt/oai-responses/gpt-5.6-luna\` not found. Defaulting to fallback metadata; this can degrade performance and cause issues.`
- `thread/tokenUsage/updated` reports `modelContextWindow: 258400` = 272 000 × 0.95 (fallback), while the LiteLLM route advertises 372 000 (`proxy-config.yaml:277-279`).
- Upstream request: `model: chatgpt/oai-responses/gpt-5.6-luna`, `reasoning: {effort: low, summary: auto}` (effort from the driver, summary from the fallback default — the real entry defaults to `none`), `include: [reasoning.encrypted_content]`, `store: false`, `prompt_cache_key: <thread id>`, tools `exec_command`/`write_stdin`/`request_user_input` as plain `function` tools (classic shape, no code mode), no `text.verbosity`. No `Unknown model` line reached stderr (tracing goes to `CODEX_HOME` sqlite logs; the app-server warning above is the visible signal).

## 4. Live check: Codex recognising the model, through LiteLLM

Rai's expectation was that LiteLLM copes with the recognised model's feature set. Checked on
2026-09-03 with the `shell` capture scenario: Codex launched with `model = gpt-5.6-luna` against a
local shim that rewrites the request's `model` to `chatgpt/oai-responses/gpt-5.6-luna` and forwards
everything else untouched to LiteLLM under the cheap-experiments key.

- **The turn completed correctly.** Three upstream requests, all `200`; the model ran both probe
  commands and reported `exit 0` / `exit 23` with the right stdout and stderr; no `warning`
  notification at all.
- **Code mode was on and survived the proxy.** The request carries no `tools` or `instructions`
  keys: the tool set travels as a developer `additional_tools` input item (namespace `functions`
  with the custom `exec` JavaScript tool, `wait`, and `request_user_input`), and the base
  instructions as a developer message. The model answered with `function_call: wait` items and a
  `custom_tool_call: exec` streamed as `response.custom_tool_call_input.delta`; Codex executed
  the script, which called `exec_command` from inside the isolate. So the Agentplane adapter would
  see `custom_tool_call` items instead of `exec_command` function calls once the model is
  recognised.
- **Verbosity and reasoning context went through:** `text: {verbosity: low}` and
  `reasoning: {effort: low, context: all_turns}` were accepted. No reasoning `summary` was
  requested (the real entry defaults to `none`), so no summary deltas came back; the earlier
  fallback-metadata capture had `summary: auto` and streamed them.
- **No websocket attempt** reached the shim: with an API-key provider and an `http://` base URL,
  Codex used plain SSE despite `prefer_websockets`.
- **The context window did not change:** `thread/tokenUsage/updated` still reports 258 400, because
  the real entry's `context_window` is the same 272 000 as the fallback's; only its
  `max_context_window` (872 000) differs, which is what a `model_context_window` override may now
  reach. LiteLLM's advertised 372000 was above the default window.

## Alternatives considered in 2026

- A hidden LiteLLM router alias could use the target's key allowlist.
  Each proxy-global bare name could select only one wire.
- A single namespace segment would also match the bundled Codex entry,
  at the cost of a parallel naming convention.
- Codex fallback overrides could adjust verbosity or summaries. The 272000
  clamp remained and overrides alone could not enable native tools.
- `ANTHROPIC_DEFAULT_HAIKU_MODEL` plus `--model haiku` led to the same Claude
  normalization. Routes without a Claude family token still needed an explicit
  client window.
