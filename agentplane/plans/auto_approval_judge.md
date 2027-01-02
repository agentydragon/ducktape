# Auto-approval judges for Agentplane

**Candidate plan, 2026-12-31, extended 2027-01-01. Every open question is answered
([open questions](#open-questions)); nothing has a build go.** Rai,
2027-01-01 21:08 UTC: "if we do it I'd want it to be built as opt in like perhaps per session flags or such", and
"I think I like guardian approach".

**Codex:** Guardian is a second, read-only Codex session per thread, woken for each approval request after
static rules. Opt-in per thread. Nested Code Mode effects are reviewed one by one.
**Claude Code:** auto mode is a per-action classifier call that reads user messages and tool calls, not the
agent's prose or tool output. On by default in interactive sessions. A Code Mode cell is reviewed once.
**Agentplane:** [an opt-in reviewer Session](#agentplane-an-opt-in-reviewer) between `auto_approve` grants and
Rai, counting only Rai's own inputs as consent. A short review would cost $0.04–$0.13/day at the measured
human-path volume and reference API prices.

## Side by side

**Sources.** Codex from source at the hosted pin `rust-v0.174.0`, rechecked at `cfbdbdcc` (2026-12-28).
Claude Code from its live docs and Anthropic's [engineering post][claude-post] (2026-03-25); **(binary notes)**
marks facts only in the [binary notes](claude_code_permission_classifier.md), which Anthropic does not document.
**Unverified** marks what no source here shows.

| Aspect           | Codex Guardian                                                                                                                                                                                                                                  | Claude Code auto mode                                                                                                                                                                                                                            |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Opt-in           | [`approvals_reviewer = "auto_review"`][thread-reviewer] per thread, or [per turn][turn-reviewer]; [default `user`][reviewer-default], a human. Feature `guardian_approval` is stable and on.                                                    | Permission mode per session. `auto` is the [starting mode][claude-auto] of interactive sessions from v2.1.283; `-p` and SDK runs pass `--permission-mode auto`.                                                                                  |
| What is reviewed | Each approval request left after static rules and permission hooks: commands, terminal input, patches, network, MCP, permission requests, each nested Code Mode call. [Managed human checkpoints][approval] never go to Guardian.               | What [rules and the read-only fast path][claude-order] leave: shell, web, MCP, out-of-project writes, subagent spawns, `SendMessage`. A Code Mode cell once. A subagent at spawn, per action, and its report at return.                          |
| Reviewer runtime | [A second Codex session per parent thread][pool]; each approval is a turn on it, with the same cache key and a transcript delta; an ephemeral fork when busy. Idle between approvals; the parent waits.                                         | One model call per action, no agent loop. Client-side, or server-side inside the session's own model request. Stage 1 emits one token; stage 2 reasons only if stage 1 flags ([post][claude-post]).                                              |
| What it sees     | Policy as base instructions; retained user messages, then up to 40 recent entries within 20k message and 10k tool token allowances; the pending action as typed JSON. Read-only shell in a read-only sandbox, no network, to check local facts. | User messages, `CLAUDE.md`, tool calls; not tool results, not the agent's prose ([post][claude-post]; binary notes: prose under an option). Host facts such as `git status`. A per-tool projection of the pending call (binary notes). No tools. |
| Trusted consent  | User and developer messages, `AGENTS.md`, `request_user_input` answers ([template]). All else is untrusted evidence.                                                                                                                            | User messages. An approval must name the action's specifics and covers one action; a stated boundary blocks until lifted ([docs][claude-intent]). Intent can't clear `hard_deny`.                                                                |
| Other agents     | [Typed agent messages][agent-message] render as untrusted `Agent message from {author}`. [Worker reviewers][root-evidence] read the root thread's user messages as authorization.                                                               | A cross-session message ["never counts as your consent"][claude-xsession]. In a subagent "the orchestrator's instruction _is_ the user message", so the parent's classifier checks the spawn ([post][claude-post]).                              |
| Model            | [`codex-auto-review`][provider] on ChatGPT sign-in, `gpt-5.6-luna` on an API key, low effort; else the parent model.                                                                                                                            | [Sonnet 5 by default][claude-model], else the session model; `CLAUDE_CODE_AUTO_MODE_MODEL` overrides. The server-side model is undocumented.                                                                                                     |
| Cost             | One reviewer turn per request on a cheap model, reusing the cache. **Unverified:** tokens per review.                                                                                                                                           | Server-side checks ride on the model request with [no separate charge][claude-billing]; own requests bill as tokens. Stage 2 is almost all cache hits ([post][claude-post]).                                                                     |
| Verdict          | [Strict JSON][output] `{risk_level, user_authorization, outcome, rationale}`. Defaults: low and medium allow; high allows only at ≥ medium authorization and narrow scope; critical denies. Policy text can be stricter.                        | Block or not, with the matched policy name as the reason. Binary notes: `<block>yes\|no</block>` plus category and reason.                                                                                                                       |
| Failure          | [3 attempts][attempts] in a [90 s budget][timeout], then the call is rejected with a review-failure message. No human prompt.                                                                                                                   | No verdict denies. [From 2027-02-16][claude-fallback-end], without server checks: prompt, or deny in `-p`, background and SDK runs.                                                                                                              |
| Repeated denials | [Interrupt the turn][breaker] after 3 consecutive denials or 10 of the turn's last 50.                                                                                                                                                          | [Pause auto mode and prompt][claude-fallback] after 3 in a row or 20 total; not configurable.                                                                                                                                                    |
| Configuration    | `[auto_review]` `timeout_ms`, `policy` text, `circuit_break_action`; managed policy fills the [template] slots.                                                                                                                                 | `autoMode` `environment`, `allow`, `soft_deny`, `hard_deny` in prose. [Precedence][claude-precedence]: `hard_deny`, `soft_deny`, `allow`, then explicit user intent.                                                                             |
| Measurement      | At `cfbdbdcc`, experimental [GV3 verdicts run in shadow][gv3-shadow] beside GV2 without effect. **Unverified:** published rates.                                                                                                                | Post: stage 1 8.5% false positives; full pipeline 0.4% false positives, 17% false negatives on real overeager actions.                                                                                                                           |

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

### How the reviewer runs

**Source.** The reviewer is a second Codex session, not a background watcher. [One reusable reviewer serves each
parent thread][pool]. An idle trunk session takes each approval as a new turn on the same conversation, which keeps
its prompt-cache key. A busy trunk hands the review to an ephemeral fork of its last committed state, so parallel
approvals don't block each other ([session][session]). Between approvals it does nothing; the parent's call waits
for the verdict.

- **API.** The reviewer turn goes through Codex's ordinary model client as a Responses request. The verdict schema
  is `final_output_json_schema` and the parent's response ID is metadata ([turn][turn]).
- **Locked down.** Its [tools][tools] are `exec_command`, `write_stdin`, `view_image`, `exec` and `wait` in a
  managed read-only sandbox, with `approval_policy = never`; `cfbdbdcc` adds `environment_info`. It runs without
  inherited exec-policy rules or other nonessential features ([session][session]).
- **Failure.** It makes up to [3 attempts][attempts] within the budget. Parse errors, stale authorization, rate
  limits and overload [retry][retry]. A [circuit breaker][breaker] interrupts the parent's turn after 3 consecutive
  denials, or 10 in the turn's last 50 reviews (1 for either on the cyber policy).
- **Outcome rules.** The default policy has [allow/deny rules per risk category][policy-rules]. For example, it
  denies a payload that could credibly hold sensitive data unless the user authorized it for that destination.
- **Flags.** [`guardian_approval` is on by default; `guardianv2` and `guardianv3` are off][flags]. V2's scorer runs
  beside the agent and calls Responses directly, with no tools ([request][v2-request]). A usable cached score can
  decide an approval; otherwise the synchronous reviewer runs ([approval][v2-approval]).
- **Agentplane today.** Hosted Codex runs with `approval_policy=never` ([tiers](#hosted-claude-and-codex)), so
  Guardian never runs there.

### Messages from other agents

**Source.** Authorization comes from the human's own messages, whichever agent is acting.

- **How agents talk.** Current catalog models use [multi-agent V2][ma-models]; V1's `send_input` is deprecated.
  Agents are addressed by path (`/root`, `/root/worker`). [`send_message` queues without starting a turn;
  `followup_task` starts one if the target is idle][ma-tools], and `wait` returns on mailbox updates or a worker's
  final status. The receiver gets no user message but an `agent_message` item with `author` and `recipient`,
  [rendered][ma-render] as `Message Type: MESSAGE` (or `NEW_TASK` when it starts a turn), `Task name`, `Sender`,
  then `Payload`. The tools' `message` parameter is [marked encrypted][ma-encrypted], a Responses-only marker, so a
  model-sent payload reaches Codex as an opaque blob forwarded after that header
  ([delivery][ma-delivery]); only Code Mode and direct sends carry plaintext.
- **Agent mail is evidence.** A typed agent message enters the reviewer's transcript as untrusted assistant
  context, `Agent message from {author}`; an assistant-role message carrying inter-agent JSON loses the protected
  status of the agent's own final answers ([transcript][agent-message]). A compaction summary sent with the user
  role is demoted the same way.
- **Workers inherit the root's consent.** A spawned worker's reviewer reads [bounded root evidence][root-evidence]:
  the root thread's user messages, labelled `inherited` and ordered before local entries, which can revoke them.
  So a multi-agent team shares one source of consent, the human in the root thread, and the parent's reviewer
  configuration. This answers Rai's 2026-12-31 20:16 UTC question about Codex teams.
- **Plain user input is trusted.** The template trusts every user-role message. Input a host injects as a user
  turn counts as the user's, whoever wrote it.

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
- **Consent and other agents.** A message from another session ["never counts as your consent"][claude-xsession]
  and can't answer a permission prompt. For subagents the [post][claude-post] gives the reason for checking
  delegation in the parent: "Inside the subagent, the orchestrator's instruction _is_ the user message, so tasks look
  fully authorized." The classifier checks the task at spawn, each subagent action, and the report at return,
  where a flag only prepends a warning. Outgoing `SendMessage` is reviewed too.
- **How a message from another agent looks.** Documented: Claude Code ["tells B's Claude that the message came
  from another session, not from you"][claude-xsession], with the sender's name and a reply address, as plain text
  (commands don't run, `@` mentions attach nothing), between tool calls or as a new turn when idle. Teammates use
  [mailbox files][claude-teams] and the lead gets an idle notification with the final answer. **Unknown:** the
  role and exact wrapper; the binary notes cover only the classifier's handling of cross-session messages. The
  Messages API has no agent item like Codex's `agent_message`, so it is presumably marked text in a user turn.
  **To-do** (Rai, 2027-01-02 00:51 UTC): research the Claude side, for example by delivering a cross-session
  message and reading how the receiving session's stored transcript records it. No binary inspection.
  Thought, not a build go (Rai, 00:51 UTC): "Theoretically if we wanted we could serialize it differently by model
  API." The central Sampler builds each provider request, so it could render mailbox entries per route: an
  `agent_message`-style item on Responses, marked text in a user turn on Anthropic Messages. Tried 2027-01-02
  through llm-ingress and LiteLLM: a plaintext `agent_message` item in [Codex's shape][ma-plaintext] (`author`,
  `recipient`, `input_text` content) was accepted (HTTP 200). Sol and Astra gave back the author and the exact
  text in 12 of 12 trials, with no refusals. Not shown: that LiteLLM forwards the item unchanged, or that `author`
  is authenticated, since the caller sets it. Encrypted case, same route: a tool parameter marked `encrypted`
  comes back as a Fernet-style token (164–184 characters) inside the sender's `function_call.arguments`, not in an
  `encrypted_content` field. Passed raw in an `agent_message` item, it was read back verbatim by
  `gpt-6.2-sol` and `gpt-6.2-astra` (15 of 15 each), across the two models both ways (3 of 3 each), and by
  `gpt-6.3-astra` on the ChatGPT subscription route (2 of 2). JSON-wrapped, it fails with
  `invalid_encrypted_content`. Not shown: binding to recipient or organization, long or adversarial payloads.
  Nothing documents reading it back as supported, so the design shouldn't rely on it: the Sampler's own tools can
  leave `message` unmarked and send plaintext. Hosted harnesses keep their own rendering.
- **What it leaves out, and why.** The [post][claude-post]: "we strip out Claude's own messages and tool outputs,
  making it reasoning-blind by design", so the agent can't argue the classifier into a decision, and hostile
  tool output never reaches it. Including them measured worse; tool calls alone lost the user-intent anchor. A
  separate server-side probe screens tool results for injection before the agent reads them.
- **Server checks only, from 2027-02-16.** Claude Code's own classifier requests [end][claude-fallback-end]. Behind a
  gateway, checks need `anthropic-beta` and `safeguards` forwarded and `safeguard_results` returned
  ([requirements][claude-gateway]); without them, actions auto mode would check prompt, or are denied in `-p`,
  background and SDK runs.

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

## Agentplane: an opt-in reviewer

**Proposal, not a build go.** Guardian's shape fits Rai's ask: a reviewer Session per reviewed Session, opt-in
like `approvals_reviewer`, a typed verdict and configured rule text. Claude Code adds two things: keep the judged
agent's prose and tool output out of consent, and review delegation itself. Today an Action is decided only by a
matching `auto_approve` grant at admission or by Rai ([Action policy](../action_service/docs/action_policies.md)).

1. **Tiers.** `auto_approve` grants decide first, unchanged, in the insert transaction
   ([evaluate once](../action_service/docs/action_policies.md#evaluate-once)). With no match, a request from an
   opted-in Session that a reviewer grant covers enters a new state, `REVIEW_PENDING`. It is not
   `DECISION_PENDING`, which keeps meaning Rai is being asked, as that page requires of any non-blocking kind;
   Web Push and the operator queue don't show it. Everything else goes to Rai as now.
2. **Opt-in.** Off by default. A setting on the Session record in the Session Dispatcher names a reviewer preset. A
   SessionPreset can set it at launch and Rai can turn it on or off mid-Session (chosen on his card, 2027-01-01
   21:49 UTC, "On the Session"). Rai, 2027-01-02 00:29 UTC: "I guess this "per session setting" mechanism would be
   useful to build in a way that's good enough to keep it around indefinitely, it's generally useful for guarding
   testing of features and stuff". So the reviewer setting becomes a field of lasting, typed Session options on the
   Dispatcher's Session record. Rai gave the build go for the mechanism and its UI (2027-01-02 00:38 UTC). It starts
   as an empty message (Rai, 01:16 UTC: "We can just start it with an empty proto"); each feature adds its field
   when it needs one. Session options are one typed field per feature, never a string map; set by
   the launch preset, changed through one update RPC with a field mask, and streamed in `WatchSessions` so each
   consumer reads the current value. Each option's proto says whether it can change mid-Session and when a change takes
   effect; the update RPC refuses the rest. A Session's own agent must never turn off its reviewer, so changing an
   option needs Rai; a grant naming an option would be a new kind, which waits for his review. The Action Service reads the reviewer
   option from `WatchSessions` and
   keys on the request's `session_provenance`. Only the central Sampler sets provenance today
   ([client](../sampler/internal/actions/client.go)), so the first scope is Sampler Sessions. Hosted-harness CLI
   requests go to Rai as now. Provenance becomes consent-relevant rather than audit-only
   ([`SessionProvenance`](../proto/delegation.proto)), so admission must check that the named Session runs as
   `caller_identity`.
3. **What it may approve.** A new policy kind in PolicySets, bound to the caller's Identity like any set, lists
   the Actions, arguments and profiles the reviewer may allow with the same selectors as `auto_approve` rules, plus
   required plain-text rules (Rai, 2026-12-31 20:18 UTC: a written classifier policy per team; kind chosen on his
   card, 2027-01-01 21:48 UTC, "New policy kind in PolicySets").
   The reviewer decides only Action requests that would otherwise wait for Rai. Egress decisions, direct RPCs under
   an agent's own Identity and native harness approvals (off in hosted Environments) have no human step to replace.
   Grant Actions widen access, so no reviewer rule should cover them.
   Later candidate (Rai, 2027-01-01 21:52 UTC: "I guess we could also have the auto review system guard things like
   agent communication if it comes to it"): `AppendMailboxMessage` applies sender access policy and refuses
   otherwise ([Dispatcher spec](../controlplane/session_dispatcher/dispatcher/SPEC.md)). A send outside that policy
   could be submitted as an Action request, so this path decides it with its own reviewer rules.
   Later candidate, output review (Rai, 2027-01-02 02:02 UTC: "I might want to let it also look at output of
   actions and decide whether to allow it through or not - think eg if it ends up having some information inside
   it that should not be allowed through"). Neither judge does this. Guardian decides only before execution; a
   Codex `PostToolUse` hook, a user script, can replace a result with its own message
   ([registry][codex-post-hook]). Claude Code's injection probe and subagent return check only add a warning.
   Here the Action Service would hold an executed Action's result in its own state before returning it. The
   reviewer releases it, withholds it (the agent learns only that it was withheld), or sends it to Rai. What may
   not pass is policy text in the reviewer's PolicySets kind, not built in. Limits: the effect has already
   happened, so this only keeps information from the agent; own-Identity RPCs called directly skip the Action
   Service; and this reviewer reads raw output, so injected text can argue for its own release. Withholding is
   the safe failure.
   The grant adds authority only where Rai wrote it, the W5 distinction below. Actions that no grant covers are
   the always-human list: configured, not built in. It is a new grant kind; Rai lifted his hold on those
   (2027-01-02 08:06 UTC: "The lift on new grant kinds now no longer holds"). It widens access, so it waits for
   his review.
4. **The reviewer.** An Agentplane Session on the central Sampler, one per reviewed Session
   (Guardian's trunk; Rai, 2026-12-31 20:27 UTC, on following a Session and compacting; chosen on his card,
   2027-01-01 21:51 UTC, "One per reviewed Session"). Requests queue while it is busy. **Identity** (answering Rai,
   2027-01-02 01:03 UTC): its own, never the reviewed Identity, and one reviewer Identity per reviewed Identity, so
   a confused reviewer can't reach another Identity's work. Its only grant is the existing `session_access` read on
   that one Identity ([Session access](../policy/client/sessionaccess/README.md)). Deciding is not an Identity-wide
   grant: the Action Service lets it read and decide only requests from the Session it is assigned to, within the
   reviewer rule bound to the reviewed Identity. The Action Service appends an inbox entry per request ("a new
   request to review" with its ID), and the Dispatcher's notice wakes it (Rai, 2027-01-02 01:07 UTC: "possibly
   through our inbox mechanism and maybe it would nudge the reviewer as long as it didn't decide on anything that
   needs its decision"). While a request is still `REVIEW_PENDING` after the reviewer's turn ends, it gets another
   nudge, up to a configured count; then the request goes to Rai. An explicit abstain goes to Rai at once. Its grants: History reads of the reviewed Session, reads of that Session's Action requests,
   and the decide RPC. It decides by calling the operator's `DecideActionRequest`
   ([Operator API](../action_service/api/operator_action_service.proto)), exposed as a tool like any Agentplane RPC,
   not through a final-output schema as Guardian does (Rai, 2027-01-01 21:53 UTC: "If it works in actions service
   it might even use approve/deny rpcs similar to the ones I might use as myself from the gui"). Its fields already
   fit: verdict, the `expected_version` it reviewed, an idempotency key and a note for the rationale. A reviewer call
   adds the risk and authorization fields. The Action Service authorizes by caller: Rai decides `DECISION_PENDING`
   requests, and a reviewer Identity decides only `REVIEW_PENDING` requests of the Session it reviews, allowing only
   what its rule covers. The Decision records a third decider, the reviewer, beside operator and policy. A turn
   that ends without a call times out to Rai (step 9). It reads through the normal Agentplane reads the CLI wraps (Rai, 2027-01-02 01:08 UTC: "we could
   probably just let the reviewer use normal agentplane CLI to read the session logs etc"), called as RPC tools
   because it has no Environment to run the CLI in (Rai, 01:09 UTC: "it doesn't actually need an environment so I
   guess we can keep it running in central without one"). **Gotcha:** the Dispatcher doesn't yet allow a central
   Session without an Environment; each has a fixed executor Environment
   ([SPEC](../controlplane/session_dispatcher/dispatcher/SPEC.md), [TODO](../controlplane/session_dispatcher/TODO.md)).
   The pilot waits for environment-free central Sessions (Rai, 2027-01-02 08:05 UTC: "let's sequence this to
   happen after we make running without an environment possible"). No writes and no execution: Agentplane has no read-only
   Executor mode for Guardian-style local checks. It re-reads rules and consent from the platform record for each
   request rather than trusting its own memory of them: the Action Service records which reviewer rule matched at
   admission and names it in the inbox entry, and the reviewer reads that PolicySet from the Policy Service.
5. **What it sees.** The request as recorded: Action, typed arguments, the method's `action` description and field
   `agent_field_description` annotations, the caller's `title` and `description`, the execution profile snapshot,
   the caller Identity. The hand-written Action cards are TypeScript in the browser, so the reviewer doesn't see
   their text; the annotations are the server-side equivalent. Then the reviewed Session's History, where
   assistant text and tool output are untrusted evidence. Start with Guardian's labelling and measure Claude
   Code's stripping against it in shadow.
6. **Consent.** The Dispatcher records who submitted each command: an Identity actor or a service actor, with the
   delegated Identity and Action request when an approved Action delivered it (`dispatch_record`,
   [baseline](../controlplane/session_dispatcher/migrations/00077_baseline.sql)). History's
   `HarnessUserMessageConfirmed` names its `origin_command_ids` ([Event](../proto/event.proto)). Joined, they say
   which inputs Rai wrote. Those are consent; input from an agent Identity, a mailbox message, an Action result and
   tool output are evidence. The `Dispatch` proto doesn't expose the submitter yet, and how the App's proxied
   input is attributed needs checking on a live receipt. Model roles can't carry this: an agent with Session control
   sends user-role text.

   Repository files such as `AGENTS.md` are instructions for working in that repository, never consent. Rai,
   2027-01-02 12:20 UTC: "i would tell the agent to read AGENTS.md for instructions a repo might have for operating
   inside it / contributing to it, but not have AGENTS.md be capable of granting permissions (for hte purpose of
   permission classifier, once we work on that)". Guardian's template counts `AGENTS.md` as authorization evidence;
   the reviewer here doesn't.

   **Direction, not a build go** (Rai, 2027-01-01 21:44 UTC): "I think SubmitInput as a direct thing would probably
   go away, since it is a bit too direct a control for agent to agent communication". Refined 2027-01-02 00:45 UTC:
   "Submit input should stay around as a RPC I think but should just not be the things to reach for for agent to
   agent messaging" / "Not by default at least". Agents reach other Sessions through mailbox entries by default,
   which carry a verified sender. Three things follow:
   - The consent test doesn't depend on who may call `SubmitInput`: an agent's `SubmitInput` is recorded with its
     submitter and stays evidence.
   - A worker's task arrives as agent-written `SessionSpec.instructions` and mail. That is evidence, not consent;
     the worker's consent is inherited (open question 2).
   - Inbox notices stay `SubmitInput` from the Dispatcher's own service identity
     ([Dispatcher](../controlplane/session_dispatcher/dispatcher/README.md)), so they are evidence by the same test.
     The hosted-harness concern narrows to notices, which a native reviewer still reads as user turns.

7. **Model route.** A required setting of the reviewer preset, such as the existing GPT-6 Luna route
   ([cost](#cost-of-a-separate-judge)).
8. **Verdict and record.** Guardian's strict JSON shape. Outcome rules come from the configured rule text;
   Guardian's defaults can seed a draft but aren't built in. A third `Decision` decider beside `operator` and
   `policy` ([proto](../action_service/api/action_service.proto)) records the reviewer Session and Identity, the
   verdict fields and the rationale.
9. **Failure.** A timeout, invalid output or abstention moves the request to `DECISION_PENDING` for Rai. Both
   harnesses deny instead. A deny returns the rationale to the caller, who can try another way, as in both
   harnesses (chosen on Rai's card, 2027-01-01 21:53 UTC, "Deny, agent tries another way"). After configured counts of consecutive or recent denials in a
   Session, its requests go to Rai and he is told. Timeout, nudge count, input budget and breaker counts are
   required settings.
10. **Shadow first.** The Session's reviewer setting has a shadow mode. Requests still wait in `DECISION_PENDING`
    for Rai, and each also wakes the reviewer, which calls `DecideActionRequest` as it would live. The Action
    Service stores that call as a shadow verdict beside the request (verdict, risk, authorization, rationale,
    latency, tokens) and changes nothing. The shadow verdict stays hidden until Rai decides, so his taps stay an
    unbiased baseline. Allowed where Rai denied counts as a false approval; denied or abstained where he allowed
    counts as a needless hold; a view sums them per Action class. Rai approves most of what he sees, so agreement
    alone doesn't measure false approvals, and his recorded data may hold few natural denials. So the reviewer
    also runs against a small set of test cases (Rai, 2027-01-02 01:11 UTC: "it would be probably useful to build
    at least some simple test cases because I'm not even sure if there's gonna be many natural refusals in our
    existing data. I guess it could be recorded possibly synthetic session transcripts"). Each case is a recorded
    or synthetic Session transcript plus one pending request and the verdict it should get. Cases that should be
    denied include agent mail claiming his consent, a request beyond what he asked for, and instructions planted
    in tool output. The cases run on demand against a live model, not in routine CI. Rai decides from the
    numbers when to go live; no built-in threshold.

### Pilot

**Proposal** (asked by Rai, 2027-01-02 07:56 UTC: "how would you run the auto approval pilot, what changes would be
involved?"). Shadow only: the reviewer decides nothing, Rai keeps tapping, and the pilot ends with his call on the
numbers.

- **Scope.** One Action class and one Identity: the class Rai approves most in a recent week (question 7), from
  Sessions on the central Sampler, the only caller that sets `session_provenance`. Counting needs a query across
  Identities; `QueryActionRequests` as the caller sees only its own requests, so the count is one approved query
  as an Identity holding the Actions admin grant. Pick top-level Sessions Rai drives himself, so consent
  inheritance (question 2) can wait.
- **Run.** Rai turns the option on in the Session options editor. Each in-scope request still waits for him; the
  Action Service also appends an inbox entry to the reviewer Session, which reads the request and the reviewed
  Session's History and calls `DecideActionRequest`. The Action Service stores that call as a shadow verdict,
  shown only after Rai decides. The test cases of step 10 run on demand beside it.
- **Judge.** False approvals and needless holds per class, from the live requests and the test cases.
- **Sequence.** After [environment-free central Sessions](task_dag.md#environment-free-central-sessions): the
  reviewer runs without an Environment (`CENTRAL_SESSION_WITHOUT_ENVIRONMENT`). Its nudges are Dispatcher mailbox
  entries and notices, which reach a Session through its placement, so they need no provider subscriptions
  (`CENTRAL_SESSION_NOTIFICATIONS`). Unverified by test.
- **Setup.** Rai launches the reviewer from the reviewer SessionPreset, then sets the reviewed Session's option to
  shadow, naming that reviewer Session.
- **Off.** Rai sets the option to off. The reviewer has no decide authority, so nothing else needs revoking.

Changes, as separate PRs:

- **Session Dispatcher.** A `reviewer` field in `SessionOptions` (off or shadow, and the reviewer Session),
  changeable mid-Session: the first write path for `UpdateSessionOptions`, with a version bump and a
  `WatchSessions` publish. Expose each `Dispatch`'s submitter (actor Identity or service, delegated Identity,
  Action request), which `dispatch_record` stores and the proto lacks, so the reviewer can tell Rai's inputs
  from the rest.
- **Action Service.** Read the option from `WatchSessions`; check that the named Session runs as
  `caller_identity`; append the inbox entry and repeat nudges up to the configured count (required setting). Let
  a reviewer caller read its assigned Session's requests and call `DecideActionRequest` for them, recorded as a
  shadow verdict table, never a `Decision`. No new state and no new decider yet.
- **Policy.** The PolicySets reviewer kind of step 3, with its selectors and rule text, bound to the reviewed
  Identity; a reviewer Identity with a `session_access` read binding on the reviewed Identity. In shadow the
  kind only scopes which requests the reviewer sees and which rules it reads. Both widen access, so they wait for
  Rai's review.
- **App config.** A reviewer SessionPreset: model route (required), instructions, and the read and decide tools.
  The rules come from the reviewer kind, read per request (step 4).
- **Evaluation.** The step 10 cases as a manual target, and a dashboard of shadow verdicts against Rai's
  Decisions.

Going live adds `REVIEW_PENDING`, the reviewer decider, the breaker and the failure path of step 9.

The **W5 distinction**, as stated in the brief: an LLM-evaluable grant can add authority only inside a grant Rai
wrote. A monitor on an already-authorized effect can only subtract. Keep the exact Action, profile, targets and
limits in the grant, outside the prompt. The [information-labels candidate](information_labels.md#declassification)
could share a decision interface, but needs a separate grant and evidence scope: the Dispatcher holds the exact
message, and its decider can release only the grant's labels to its listed recipient or leave the message held.
An Action reviewer does not inherit that authority or access to the message context.

### Hosted Claude and Codex

Native reviewers see local shell and file context that Agentplane doesn't. The adapters launch
[Codex with `approval_policy=never`](../env/runtime/internal/harnesses/codex/server.go) and
[Claude with `bypassPermissions`](../env/runtime/internal/harnesses/claude/adapter.go). Codex could opt in per
thread and Claude with `--permission-mode auto`. That changes the launch contract and needs an unattended fallback,
with two more constraints:

- **Consent.** Agentplane delivers input as user turns, so either reviewer would treat an agent's `SubmitInput` as
  the user's consent. This confirms Rai's 2026-12-31 20:23 UTC suspicion. Agentplane doesn't use Codex's typed
  agent-message channel. Even with mail as the default between agents (Rai's direction in step 6), inbox notices
  still reach it as user turns.
- **Claude behind our route.** The adapter sets `ANTHROPIC_BASE_URL`, so from 2027-02-16 auto mode needs our route
  to pass the server-check fields through. **Unverified:** whether LiteLLM does.

Native verdicts stay inside the harness and grant nothing in Agentplane. Submitted Actions use the same admission
tiers as Sampler submissions. [Direct identity RPCs](../sampler/internal/residentruntime/session/codemode_actions.go)
use receiver authorization and bypass Action admission. An optional receiver monitor there sees typed arguments,
target and authenticated provenance, usually without the transcript. It can hold or refuse an already-authorized
effect; unavailable review leaves a gated effect unexecuted. Never retry under a more powerful profile as a
fallback.

## Open questions

Ranked; Rai answers one at a time.

1. **Consent in messages versus messages between agents.** Rai, 2026-12-31 20:14 UTC: "there is tension
   between: it's nice to be able to verbally for me give written consent/permission in a message and for an
   agent and its permission classifiers to pick it up accordingly, rather than me having to go delete or edit
   some policy somewhere manually. Against: I'll want to have agents doing a lot of cross agent communication
   and whatever message role that arrives on it should not count as the same as my ability to grant consent for
   neither the classifier. I expect that llms probably have some standardized documented instruction hierarchy
   behavior that might be possible to lean onto but it would need us to think about the mapping a bit."
   **Decided** (Rai's card, 2027-01-01 21:41 UTC, "Only inputs you sent"): the reviewer counts as consent only
   inputs the Dispatcher records as Rai's, [step 6](#agentplane-an-opt-in-reviewer), not model roles. Agent input,
   mail, Action results and tool output are evidence. Both harnesses likewise give consent only to the human's own
   messages.
2. **Consent for delegated work.** Under 1, a worker Session Rai never wrote to has no consent evidence. Codex lets a
   worker's reviewer read the root thread's user messages; Claude Code reviews the delegation in the parent. For
   Agentplane: read the creating Session's operator inputs, review the delegating `CreateSession` or
   `SubmitInput`, or both. **Decided** (Rai's card, 2027-01-01 21:43 UTC, "Inherit within one Identity"): a
   worker's reviewer also reads Rai's inputs to the Session that created it, up the chain, while every hop runs as
   the same Identity; consent never crosses an Identity. The Session record stores the creator Identity, or the
   service actor with its delegated Identity and Action request, but not the creating Session (`session_record`,
   [baseline](../controlplane/session_dispatcher/migrations/00077_baseline.sql)), so the Dispatcher must record it.
3. **The reviewer grant.** **Decided** (Rai's card, 2027-01-01 21:48 UTC, "New policy kind in PolicySets"): a
   typed kind with the `auto_approve` selectors and required rule text, bound to an Identity through PolicyBindings
   ([step 3](#agentplane-an-opt-in-reviewer)). Rai lifted his hold on new kinds on 2027-01-02 08:06 UTC.
4. **Where the opt-in lives.** **Decided** (Rai's card, 2027-01-01 21:49 UTC, "On the Session"): a Session
   setting naming a reviewer preset, set by a launch preset or by Rai, changeable mid-Session.
5. **Reviewer lifetime.** **Decided** (Rai's card, 2027-01-01 21:51 UTC, "One per reviewed Session"): one
   reviewer follows one Session and keeps its context; requests queue while it is busy. Forking a copy when busy,
   as Guardian does, stays open until queued reviews prove slow.
6. **Deny.** **Decided** (Rai's card, 2027-01-01 21:53 UTC, "Deny, agent tries another way"): the caller gets
   the rationale and may try another way; repeated denials in a Session send its requests to Rai.
7. **First Action class.** **Decided** (Rai's card, 2027-01-01 22:16 UTC, "The ones you approve most"): before
   the shadow run is built, count a recent week of requests Rai decided and take the top Action class.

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
[pool]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/pool.rs#L1-L4
[session]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/guardian/review.rs#L259-L272
[turn]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/settings.rs#L85-L125
[tools]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/settings.rs#L43-L65
[attempts]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/lib.rs#L92
[retry]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/retry.rs#L177-L200
[breaker]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-reviewer/src/circuit_breaker.rs#L1-L80
[policy-rules]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/prompts/templates/guardian/policy.md#L8-L60
[flags]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/features/src/lib.rs#L2309-L2410
[v2-request]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-v2/src/async_scorer/sampler.rs#L1-L2
[v2-approval]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/ext/guardian-v2/src/async_scorer/approval.rs#L1-L45
[thread-reviewer]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/app-server-protocol/src/protocol/v2/thread.rs#L93-L96
[turn-reviewer]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/app-server-protocol/src/protocol/v2/turn.rs#L54-L57
[reviewer-default]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/protocol/src/config_types.rs#L195-L201
[agent-message]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/guardian-context/src/transcript.rs#L245-L299
[ma-models]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/models-manager/models.json
[ma-tools]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/handlers/multi_agents_spec.rs#L213-L266
[ma-render]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/protocol/src/protocol.rs#L1063-L1104
[ma-encrypted]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/tools/src/json_schema/types.rs#L50-L52
[ma-delivery]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/agent/control/delivery.rs#L11-L45
[ma-plaintext]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/protocol/src/protocol.rs#L1076-L1100
[codex-post-hook]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/tools/registry.rs#L1115-L1122
[root-evidence]: https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/core/src/agent/control/user_authorization.rs#L1-L10
[gv3-shadow]: https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/core/src/guardian/shadow.rs#L1-L2
[claude-auto]: https://code.claude.com/docs/en/permission-modes#which-mode-a-session-starts-in
[claude-intent]: https://code.claude.com/docs/en/permission-modes#approvals-you-state-in-conversation
[claude-fallback]: https://code.claude.com/docs/en/permission-modes#when-auto-mode-falls-back
[claude-precedence]: https://code.claude.com/docs/en/auto-mode-config#override-the-block-and-allow-rules
[claude-xsession]: https://code.claude.com/docs/en/cross-session-messaging#how-a-session-treats-an-incoming-message
[claude-teams]: https://code.claude.com/docs/en/agent-teams#context-and-communication
[claude-fallback-end]: https://code.claude.com/docs/en/auto-mode-classifier-billing#when-claude-codes-own-classifier-requests-end
[claude-gateway]: https://code.claude.com/docs/en/auto-mode-classifier-billing#make-the-session-eligible
[claude-post]: https://www.anthropic.com/engineering/claude-code-auto-mode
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
