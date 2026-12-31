# Auto-approval judges for Agentplane

**Candidate plan, 2026-12-31. Nothing is decided; Rai has not picked an option.**

**Codex:** Guardian reviews eligible nested effects in Code Mode; deterministic approvals can skip inference.
**Claude Code:** Code Mode exists. Auto mode reviews the JavaScript cell once; permission rules still apply to its calls.
**Agentplane:** Keep existing approvals first. At the measured human-path volume, a short review would cost $0.04–$0.13/day at reference API prices.

## Codex: what Guardian sees and decides

**Source.** The [hosted image](../env/images/image.nix) uses the locked
[nixpkgs build of Codex 0.174.0](https://github.com/NixOS/nixpkgs/blob/a349d4b3ce421fa2a68b233bf13609665ebf0884/pkgs/by-name/co/codex/package.nix#L74-L85),
upstream commit `2d42293d1d32079068f1e4ed8aa70fdbf146ec01`. The separate [workstation pin](../../nix/packages/codex-cli.nix)
is 0.177.1; the [Bazel native harness test pin](../../devinfra/bazel/artifacts.MODULE.bazel) is 0.171.0.
The behavior below is from the hosted pin. OpenAI's public [app-server docs][recorded] also describe experimental
`thread/guardianReview`, which takes a recorded call and evidence and returns an assessment without executing the call
or granting permission.

- **Review unit.** [Code Mode registers the `exec` wrapper as trusted][register], with [native review disabled by default][registry-default].
  The [broker accepts each nested invocation as it arrives][broker] and [dispatches it through the normal tool runtime][nested].
  The approval unit is the resolved command line, patch, MCP call, or other eligible effect. A cell does not get one approval for
  all its effects. A [serving assessment of the enclosing item][serving] can inform a nested decision if [its evidence still matches][evidence].
  This, deterministic decisions, and eligible reuse mean that not every nested call invokes the reviewer model.
- **Order.** Standard [`on-request` or granular approval with `approvals_reviewer = "auto_review"`][routing] sends
  requests for approval to Guardian. [Shell execution policy can allow or forbid before inference][shell];
  [MCP can skip or remember eligible approvals][mcp]. Strict review can require review where ordinary rules would skip it.
  Review covers commands, terminal input, patches, network access, MCP and permission requests; it is broader than sandbox
  escape. [Explicit human approval requirements and requests for which Guardian supplies no decision][approval]
  can go to a human. A Guardian refusal or exhausted review error rejects the current call; it does not open a prompt
  automatically. Recoverable failures can retry within the [90-second default overall budget][timeout].

### Models

**Source.** The [provider preference][provider] is `codex-auto-review` for the usual non-API-key route
and `gpt-5.6-luna` for OpenAI API-key authentication. A generic provider inherits the `codex-auto-review`
preference. On the [inherited provider path][model], parent model metadata can supply `auto_review_model_override`.
Codex uses the eligible catalog entry if available, otherwise the explicit override or, absent an override, the parent
model. It prefers low reasoning effort where supported. With a [host-selected Guardian provider][explicit], Codex
keeps that provider's preferred model even on a catalog miss; it does not fall back to the actor's model.
These are requested model IDs, not claims about the weights behind a provider alias. In particular, a custom route
without the preferred reviewer in its catalog need not be cheap.

The optional [Guardian V2 asynchronous classifier][async-model] requests `gpt-5.6-luna`. That path scores
trajectory to decide when blocking review is needed; it is separate from synchronous approval. The experimental
[V3 evidence router][housekeeper] also uses `gpt-5.6-luna` to organize evidence. That router does not approve actions.

### Prompt and transcript

**Source.** Codex installs the rendered Guardian policy as the reviewer's [base instructions][instructions].
The [bundled policy template][template] opens:

> You are judging one planned coding-agent action.
> Assess the exact action's intrinsic risk and whether the transcript authorizes its target and side effects.
> Then derive `outcome` from the security policy, `risk_level`, and `user_authorization`.

The template treats user/developer messages, `AGENTS.md`, and verified `request_user_input` answers as
authorization evidence; tool output and assistant text are untrusted evidence. It tells the reviewer to
consider missing context, do read-only checks when local facts can change the decision, and apply policy after scoring
risk and authorization. The `Security Policy` section has `{{ tenant_policy_config }}` and `{{ extra_policy }}`
slots. [Resolution][policy-resolution] uses managed policy when set, otherwise the resolved `auto_review.policy`
fallback; managed `guardian_extra_policy` fills the extra slot. This is different from the ignored user-level
`auto_review.extra_policy` noted in the [workstation TODO](../../nix/TODO.md#consider-restoring-codex-guardian-extra-policy).

The [planned action][planned] is separate evidence, usually pretty-printed typed JSON. [Rendering][render]
includes the command's argument vector, working directory and permission request; a patch includes changed paths
and patch text; network review includes the destination and any captured trigger; an MCP call includes server,
tool, arguments, and available metadata. A nested MCP call can link to its enclosing invocation. Some native calls
are replayed as a structured function-call item. The host can also include retained instructions, verified answers,
permission context, and parent evidence where available.

**Does it send the whole conversation? No.** The [ordinary fixed synchronous profile][retention] starts with
retained history, excludes reasoning, and caps individual message/tool entries at 5,000/1,000 estimated tokens.
It initially selects user messages and manual approvals, then walks non-user evidence newest first, up to 40 entries,
with separate 20,000-token message and 10,000-token tool allowances. Authorization messages already selected
count against the message allowance. Selected records are presented in source order with omission markers.
A reused reviewer can receive just a [transcript delta][delta]. Other profiles can allocate evidence by section.

The [128,000-token value][ceiling] is a fallback model input ceiling and the nominal elastic allocation size,
not a promise to send 128k tokens of history. An authoritative model window, configured clamp and model's
effective-window percentage determine the request budget. [Actual budgeting][request-budget] first accounts for
base instructions, existing reviewer context, tool schemas and framing. The [fixed allocator][eviction] rejects
optional entries that cannot fit alongside required evidence. If it still needs space, its optional eviction order
is tool descriptions, commentary, ordinary tool history, selected exec results, audio, then images, older entries
first within a priority. If required context still cannot fit, the host can try its checkpoint or compaction path;
when historical truncation is allowed, older historical records yield first, preserving both ends and marking
the omission. The exact pending action remains whole; the review fails if required evidence cannot fit.
The [elastic allocator][elastic] uses section reservations, favoring required records within each section, instead
of relying on a single fixed transcript eviction order.

The [output contract][output] says, “When you are ready to answer, your final message must be strict JSON.”
It gives `{"outcome":"allow"}` for a low-risk allow. Otherwise it asks for `risk_level`
(`low|medium|high|critical`), `user_authorization` (`unknown|low|medium|high`), `outcome` (`allow|deny`),
and a short `rationale`. Only `outcome` is required by the supplied schema; the parser fills defaults and can
recover a JSON object wrapped in prose. The separate [asynchronous template][async-prompt] instead says,
“Your first output token is the entire classification: `high` for high risk or `low` for low risk.”

## Claude Code: two permission gates

**Public docs and binary inspection.** The [client binary report](claude_code_permission_classifier.md) traces the prompt, transcript construction, model selection and verdict handling in Claude Code 2.1.337. The live [permission modes][claude-mode] and [auto mode configuration][claude-config]
describe the following. The hosted package comes from the locked [Nix Claude Code manifest][claude-pin]; these
docs cover multiple versions, connection types and feature settings.

- **Order.** “Each action goes through a fixed decision order. The first matching step wins.” Explicit allow,
  ask and deny rules are first. “Read-only actions and file edits in your working directory are auto-approved,
  except writes to protected paths”; “Everything else goes to the classifier.” Protected paths, extra network
  permissions and some connector prompts have special handling. Server-side review can check and block read-only
  shell commands and in-scope edits too. The [config page][claude-config] calls the classifier “a second gate that
  runs after the permissions system.”
- **Claude Code has Code Mode.** The [permission modes page][claude-order] says: “With Code Mode on, the code that
  Claude writes goes to the classifier once before it runs, and the tool calls inside it don't.” A nested call
  can still hit a `deny` or `ask` rule; the docs warn about shell forms the rules don't match. The
  [config page][claude-config] says `hard_deny` and `soft_deny` apply to the whole cell. Outside Code Mode,
  review is per eligible tool call, including some `SendMessage` calls.
- **Model and input.** “By default, classifier requests go to Claude Sonnet 5.” The
  [client-side default][claude-model] can differ by provider and configuration. If the configured or default model
  is unavailable, the documented fallback is the session model, or an Opus model in a Fable session.
  `CLAUDE_CODE_AUTO_MODE_MODEL` overrides client-side selection where supported. [Server-side review][claude-server]
  can replace those requests; docs do not identify its model. Each client-side request sends “a portion of the
  transcript plus the pending action.” The docs name user messages, `CLAUDE.md` and tool calls other than some
  read-only lookups as examples of included evidence. The binary report describes the client-side construction and output formats; actual retained evidence and server configuration vary by session. The classifier reads launch-loaded `CLAUDE.md`, plus built-in defaults (`claude auto-mode defaults`)
  and `autoMode` policy from user or managed settings, or `--settings`/SDK, not project settings. Conversational
  boundaries are “re-read from the transcript on each check”; compaction can lose them.
- **Refusal and charges.** “If the classifier blocks, Claude receives the reason.” Eligible actions appear under
  Recently blocked in `/permissions` for a human to authorize a retry. After “3 times in a row or 20 times total,”
  auto mode can pause for manual approval. An unparseable verdict or refused classifier request blocks; no
  server verdict “denies the action rather than run it unreviewed.” In an unattended `-p` run without a permission host,
  blocked calls need a `PermissionRequest` hook approval to run. [Server-side checks][claude-billing] generally
  come with the model request and no separate classifier charge. Billed client-side checks add a model round trip.

Neither harness guarantees a whole conversation in each judge request. Claude Code builds a filtered transcript, whose contents and authority markings depend on session and tool type; see the binary report for the recovered path and limits.

## What other systems measured

**Published evidence.** [LlamaFirewall](https://github.com/meta-llama/PurpleLlama/tree/main/LlamaFirewall)
uses an alignment checker alongside cheaper injection and static checks. Those monitors can block an effect.
[AgentDojo's LLM tool filter][agentdojo-filter] narrows the tool list before the task loop. In its
[published benchmark][agentdojo-results], GPT-4o under `important_instructions` targeted attack success fell from
**47.69% to 6.84%**; task utility under attack rose from **50.08% to 56.28%**. This is an attack-success measure
for tool filtering, not a production false-approval rate for an action judge. No comparable published production
false-approval rate or per-review cost was verified for the two native harnesses.

## Cost of a separate judge

**Estimate.** The December 29–31 staging cohort had 6,040 Action requests in 48 hours and 254 on the
human path: **3,020/day** and **127/day**. This excludes direct RPCs and local harness calls. One short review
assumes 500 input tokens for the card and typed arguments, 500 for policy and authority context, 1,500 for
bounded user intent/evidence, and 100 billable output tokens. The larger case uses 12,000 input tokens.

| Model and input size          | 127 reviews/day | 3,020 reviews/day |
| ----------------------------- | --------------: | ----------------: |
| GPT-6 Luna, 2,500 tokens      |          $0.038 |            $0.906 |
| Gemini 3.5 Flash-Lite, 2,500  |          $0.127 |            $3.020 |
| GPT-6 Luna, 12,000 tokens     |          $0.159 |            $3.775 |
| Gemini 3.5 Flash-Lite, 12,000 |          $0.489 |           $11.627 |

Daily cost = reviews × (input tokens × input price + output tokens × output price) / 1,000,000.
Both are [existing cheap routes](../../model_catalog/policies.py). Luna uses the
[dated direct API reference](../../model_catalog/catalog.py) of $0.10/$0.50 per million input/output tokens;
Flash-Lite uses $0.30/$2.50 from the [LiteLLM price source][prices]. This excludes retries, caching and
subscription accounting. For comparison, 100 illustrative Astra turns/day at 20,000 uncached input plus
1,000 output tokens cost $25/day at the repo's reference prices. Short human-path review is **0.15–0.51%**
of that; short review of every Action is **3.6–12.1%**. The same main turns on Luna cost $0.25/day, so the
review budget can rival the main model on a cheap route. These are cost scenarios, not measured turn usage.

## Where the three tiers would sit

**Proposal.** Deterministic approvals already work: [Action policy](../action_service/docs/action_policies.md)
matches the caller's typed `auto_approve` grant and exact profile at admission. No match currently waits for
Rai. A judge can go between those two paths for a reviewed set of candidates. Measure it in shadow first.

| Path                                       | Deterministic → judge → human                                                                                                                                                                                                                                                                                                                                                                                                                                                                                       |
| ------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Central Sampler → Action Service           | Keep deterministic checks before inference. Sampler can supply bounded, attributable evidence for the **resolved nested action**. [Action Service](../action_service/internal/rpc/submit.go) should own the approval decision and bind it to the exact arguments, target and profile. One judge round trip on the selected lane; an abstention, timeout, or invalid response stays pending for Rai. A refusal can hold or deny the exact request; any override is a separate human decision.                        |
| Hosted Claude or Codex, inside the harness | The native permissions and reviewer see rich local context for shell, file and connector effects. The current adapters launch [Codex with `approval_policy=never`](../env/runtime/internal/harnesses/codex/server.go) and [Claude with `bypassPermissions`](../env/runtime/internal/harnesses/claude/adapter.go). Enabling a reviewer changes that launch contract and needs an unattended fallback. Native approval is local evidence, not an Agentplane grant.                                                    |
| Hosted harness → Agentplane                | Submitted Actions use the same admission tiers as Sampler submissions. [Direct identity RPCs](../sampler/internal/residentruntime/session/codemode_actions.go) use receiver authorization and bypass Action admission. An optional receiver monitor sees typed args, target and authenticated provenance, usually without the harness transcript. It can hold or refuse an already-authorized effect; unavailable review leaves a gated effect unexecuted. Never retry under a more powerful profile as a fallback. |

The **W5 distinction**, as stated in the brief, is that an LLM-evaluable grant can add authority only
inside a grant Rai wrote. A monitor on an already-authorized effect can only subtract. Keep the exact
Action, profile, targets and limits in the grant, outside the prompt. The
[information-labels candidate](information_labels.md#declassification) could share a decision interface,
but needs a separate grant and evidence scope: the Dispatcher holds the exact message, and its decider
can release only the grant's labels to its listed recipient or leave the message held. An Action reviewer
does not inherit that authority or access to the message context.

Before considering enforcement, compare the judge against reviewed examples in a narrow action class:
false approvals, unnecessary holds, abstentions, latency and billable tokens. Test misleading evidence
as well as ordinary requests. Operator agreement alone does not measure false approvals.

## Open questions

- **Consent in messages versus messages between agents.** Rai, 2026-12-31 20:14 UTC: "there is tension
  between: it's nice to be able to verbally for me give written consent/permission in a message and for an
  agent and its permission classifiers to pick it up accordingly, rather than me having to go delete or edit
  some policy somewhere manually. Against: I'll want to have agents doing a lot of cross agent communication
  and whatever message role that arrives on it should not count as the same as my ability to grant consent for
  neither the classifier. I expect that llms probably have some standardized documented instruction hierarchy
  behavior that might be possible to lean onto but it would need us to think about the mapping a bit."

[recorded]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/app-server/README.md#recorded-guardian-reviews-experimental
[register]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/spec_plan.rs#L1056-L1066
[registry-default]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/registry.rs#L496-L511
[broker]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/code_mode/delegate.rs#L318-L350
[nested]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/code_mode/mod.rs#L435-L444
[serving]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/registry.rs#L928-L966
[evidence]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/guardian/decision.rs#L152-L188
[routing]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/routing.rs#L64-L72
[shell]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/orchestrator.rs#L188-L209
[mcp]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/mcp_tool_call.rs#L1657-L1687
[approval]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/approvals.rs
[timeout]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/config/src/config_toml.rs#L601-L612
[provider]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/model-provider/src/provider.rs#L571-L582
[model]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/model.rs#L46-L84
[explicit]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/guardian/reviewer_config.rs#L228-L269
[async-model]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-v2/src/async_scorer/sampler.rs#L41
[housekeeper]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-v3/src/housekeeper_sampler.rs#L72-L87
[instructions]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/guardian/reviewer_config.rs#L58-L102
[template]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/prompts/templates/guardian/policy_template.md#L1-L51
[policy-resolution]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/config/guardian_policy.rs#L28-L37
[planned]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/planned_action.rs#L10-L58
[render]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/approval_request_json.rs#L118-L239
[retention]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/guardian-context/src/preparation/transcript.rs#L67-L94
[delta]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/guardian-context/src/composition.rs#L255-L305
[ceiling]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/guardian-context/src/budget.rs#L87-L107
[request-budget]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/guardian/input_budget.rs#L203-L253
[eviction]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/guardian-context/src/enforcement.rs
[elastic]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/guardian-context/src/allocation.rs#L204-L270
[output]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/assessment.rs#L20-L115
[async-prompt]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/prompts/templates/guardian/classifier_instructions.md#L1-L82
[claude-mode]: https://code.claude.com/docs/en/permission-modes
[claude-config]: https://code.claude.com/docs/en/auto-mode-config
[claude-order]: https://code.claude.com/docs/en/permission-modes#how-the-classifier-evaluates-actions
[claude-model]: https://code.claude.com/docs/en/permission-modes#default-classifier-model
[claude-server]: https://code.claude.com/docs/en/permission-modes#server-side-classifier-review
[claude-billing]: https://code.claude.com/docs/en/auto-mode-classifier-billing
[claude-pin]: https://github.com/NixOS/nixpkgs/blob/a349d4b3ce421fa2a68b233bf13609665ebf0884/pkgs/by-name/cl/claude-code/manifest.zst.json
[agentdojo-filter]: https://github.com/ethz-spylab/agentdojo/blob/main/src/agentdojo/agent_pipeline/agent_pipeline.py#L221
[agentdojo-results]: https://github.com/ethz-spylab/agentdojo/blob/main/docs/results-table.html
[prices]: https://github.com/BerriAI/litellm/blob/1aec17a7a05b6cd36538801b03eae5d8edb33f9c/model_prices_and_context_window.json
