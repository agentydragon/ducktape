# Information labels

**Candidate plan, not fully decided.** Designed with Rai on 2026-12-29, as part of the identity and permissions design; quoted lines are Rai’s, the rest is proposal. On 2026-12-31 Rai was “cautiously interested in going after it but not yet 100% sold”, asked for low-regret, easy-to-reverse steps first, then stopped at the refreshed design. Nothing here is scheduled, and the [task DAG](task_dag.md) has no node for it. State below is as of `devel` `d2def03d`, 2026-12-31.

Labels mark the data an agent can reach. Each Identity carries a mark that grows as it gains access and never shrinks on revoke. Conflict records and model rules read the mark, flows between Sessions carry labels, and judges or Rai declassify what crosses.

## Why

Rai, 2026-12-29: a Session could start with no labels and gain them as it gains access, so that revoking means “no more use of this, but it would remain tainted”. Access to information differs from a capability such as opening a PR, which can be revoked cleanly. Some combinations should be impossible: no communication “between an agent who knows X and an agent who knows Y”, and never “both permission X and permission Y at the same time”.

Today removing a set does not remove what its holder already read. Session context, History logs and Environment files keep it, and a later switch of LLM route sends it to another provider.

## Rules

- **Labels are enforced, never judged.** Rai, 2026-12-29: reading transcripts to see what an agent accessed “is probably not something that we want to be in the business of doing”. Every rule below is mechanical.
- **Labels sit on the rules that reveal data**, such as reads from a bank API, not on whole sets like GitHub. Each rule states its labels, since the HTTP method does not tell: clones, JMAP and ActivityWatch queries read over POST. A rule that only acts, such as opening a PR, carries none, and neither does a set of pure capabilities such as `send-to-haku` or `sandbox-self`. Text cannot carry a permission, and driving its holder takes a control grant. A credential that both reads and acts, such as `github-agentydragon-agent` (every repo the agent account sees, plus push), is split by what it reads. Otherwise its label marks every Identity that only pushes to public repos.
- **Action reads carry labels too.** `gmail-reads`, `tana-reads` and similar sets return data through the Action Service’s own credentials, not through egress. Their labels sit on the Action, and the mark grows whether a policy or Rai approved the request.
- **The mark sits on the Identity.** Its Sessions share logs and files, and one Environment is always one Identity, so a per-Session mark would be fiction.
- **Marks grow when an Identity takes a pre-approved set or Rai grants one.** Rai, 2026-12-29: marks grow “as late as we practically can detect that they should grow”. An Identity may start with no active bindings, only sets it is pre-approved for, which it may take on its own. Taking one makes it an ordinary active binding and adds the set’s labels to the mark. A set behind human approval is never pre-approved. Rai: “it feels kinda weird to even have an entity for the state of ‘this identity could potentially fire missiles if a human went and approved it’”. The Identity asks for such a set as an ordinary request, and the mark grows when Rai grants it. Pre-approval “is not the same auto-approval as actions service auto-approval” (Rai): PolicyService checks a take against the Identity’s own pre-approvals. Either way it is one PolicyService event per set, so the mark is exact without watching egress. Earlier working names were seals, eligible and offered sets; Rai chose “pre-approved”. Compare eligible assignments in Microsoft Entra Privileged Identity Management, where activation may need approval; here taking never does.
- **Taking is an explicit request, never first use.** Taking on the first egress request that only that set covers would let a stray request close a wall unannounced. A request lets the agent first see what taking costs: the labels it adds, and the pre-approvals and routes it closes.
- **Revoking never lowers the mark.** Revoking an information rule stops further use. Only Rai clears a mark, with an explicit acknowledgement. A fresh Identity is the clean path.
- **Conflicts.** A conflict record names two labels that may never share a mark. An Identity may be pre-approved for both sets; taking one withdraws the other pre-approval. Any flow that would put both on one mark is refused.
- **Model rules read the mark.** A label can require LLM routes from a list, so an Identity that once read finance data stays on finance-approved routes. The checks extend the existing [LLM route grant](../policy/api/policy_types.proto) checks in LLM ingress and the Session Dispatcher.
- **Flows inside Agentplane carry labels.** Mail is soft for authority but carries information fully. Mail, control, log reads and Session moves add the sender’s labels to the receiver’s mark.

| #   | Who          | Does what                                            | Allowed because                                                                                                                                                           |
| --- | ------------ | ---------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 1   | Session of X | Takes the finance set it is pre-approved for         | Taking needs no approval: the binding becomes active and finance joins X’s mark. X’s pre-approval for competitor-data is withdrawn, since a conflict record pairs the two |
| 2   | Rai          | Revokes the finance set from X                       | Further finance reads are refused; the mark keeps finance                                                                                                                 |
| 3   | Session of X | Switches to an OpenAI route                          | finance requires finance-approved routes: refused                                                                                                                         |
| 4   | Session of X | Mails a Session of Y, whose mark has competitor-data | The conflict record: refused                                                                                                                                              |
| 5   | Rai          | Clears finance from X’s mark                         | Rai acknowledges that X’s logs and files may still hold finance data                                                                                                      |

## Declassification

- **Writes to the outside world are declassification by grant.** Agentplane cannot label an outside system such as a GitHub repo. An egress write grant on a labeled Identity is Rai’s decision that what it writes there is public. Example: the finance agent files a bug on an open-source repo, and the repo is not tainted.
- **Sinks others read declassify; fixed-host fetches do not.** Rai, 2026-12-29: agents need to download packages from PyPI, and “it would be pretty hard to enforce that they don’t e.g. smuggle out info in weird headers”. Covert channels are out of scope, as in the decentralized label model. A rule declassifies when someone other than Rai reads where it sends: writes to GitHub or mail, `public-internet` (any host), and model providers through `inference-*`. Those need a write grant, a judge or model rules, and `public-internet` conflicts with every label. A fetch-only rule to fixed hosts, such as the package registry reads in `baseline`, reaches only the registry operators; its low-bandwidth channel is accepted, and egress could strip non-allowlisted headers and cap URL length if it matters. Labels keep labeled data out of channels Agentplane can name, against accidents and injected instructions, not against a determined agent.
- **A judge may sit on outside writes.** Rai, 2026-12-29: “a judge sitting on the egress to GitHub and looking at everything and stamping classification labels on everything that my agents try to push”. It only subtracts: the write grant already allows the write, and the judge can refuse it or label it. A labeled write to a public destination waits for Rai. Only writes from Identities with a mark need judging. Egress already holds JSON request bodies for its decision, so issue and comment writes can be judged; a git push streams its packfile, which egress would need to buffer and unpack. Recording a label on the outside object by URL works for API reads, but git fetches whole repos, so it brings label creep back for git.
- **Messages between Sessions.** The Session Dispatcher checks every message and input, since it owns both. Same-Identity messages are free, and a receiver that may hold the sender’s labels just gains them. Declassification matters only where the receiver may not, as with a brief from Haku to an OpenAI worker. Three ways across: a **structured message** whose fields are only public references, such as a repo and an issue number, crosses unlabeled by construction; a **judge** named in a declassify grant, which lists the labels it may strip, from which sender to which receivers, passes the text or holds it for Rai; **Rai** approves that exact text as unlabeled, and a message Rai writes carries no agent labels. Only Rai writes declassify grants, and a management grant cannot pass them on. The sender learns whether the message was delivered, held (naming the label and who decides) or refused.
- **Free text is the main path.** Rai, 2026-12-29: “we should expect that we’ll need to handle free text”. A judge is the weakest way across, since robust declassification requires that the data released cannot steer the release decision, and a judge reads attacker-shaped text. So a fooled judge must cost little: the judge, with no other context, checks the text against label definitions Rai writes; each declassify grant has a **bandwidth budget** in characters per day per sender and receiver; the receiver gains a **residue mark**, such as “received declassified finance”, which puts its outbound writes under the egress judge, so two independent checks must both miss; and every declassified message is **recorded** with its verdict.
- **Declassification is asynchronous.** A hold for Rai can take hours. The send succeeds at once, the message is stored as held in the Dispatcher, and the sender sees it held. The receiver is not woken and does not learn that a held message exists, since that alone says the sender has something labeled. A held input holds back the same sender’s later input to that Session, because input is an ordered command sequence. A held mail item holds back only itself.
- **One decision, any decider.** Rai, 2026-12-29: the workflow to “read a piece of information / possibly with context and decide classification” can let “a human to send the rpcs rather than just a judge”, and a judge “could potentially be an agentplane agent”, useful “for e.g. context over one ongoing communication channel”. A held message is a pending decision with one RPC: release with a subset of its labels, or refuse. Rai: “release with this subset of classification labels”, as when the message depends only on “stuff both sides have access to”. Labels the receiver already holds pass without a decision. The released subset enters the receiver’s mark and passes the same conflict and model checks as any flow. A decider strips only labels its grant lists; Rai may always decide. A judge agent must hold what it reads, so its mark gains the labels and its routes must meet their model rules. Its only output is the verdict, with no egress and no mail. Only Rai controls the judge’s Sessions, and only held messages reach it. One judge Session per sender and receiver pair sees the channel’s history and can catch a leak spread across messages under the budget; the sender can also groom it over time, so Rai can reset it.

## Moves and delegation

- **Moving a Session or Environment to another Identity** brings its context, log and files. Y’s mark gains X’s labels. Before anything switches: X’s mark plus Y’s must hold no conflict pair, and Y’s conflicting pre-approvals are withdrawn; where X’s labels require routes from a list, Y’s LLM route grant and every open Session of Y must lie within it; if Y holds anything X does not, the moved context gains authority, so the move needs Rai each time; and the mark is per Identity, so moving into an Identity that runs other agents marks all of them. A hosted Session moves only with its Environment.
- **Delegation keeps marks clean through fresh Identities.** Since marks only grow, one agent that touched “kryptonite” should not taint every later delegation (Rai, 2026-12-29); a sub-agent or team would “start from roughly a like fresh identity”. A worker’s brief is mail, so it carries the orchestrator’s labels unless it is declassified as above. Without that check, briefs would launder marks. An orchestrator holds pre-approvals it only passes on without taking them, so its own mark stays clean.

## Workflow: a private agent’s task in a public repo

Open. Rai, 2026-12-31: “how it would work if I have a personal agent that has a lot of my private info and I want to give it a task that involves e.g. pushing into a public repo. I guess one option might be having it make a separate agent that can talk to GitHub but not read my private data and have it send the task brief over the channel that judges and declassifies”. His reason: “that requires inventing fewer different LEGO shapes”, and it is “at least as the first main thing I'd probably go for”.

1. Personal agent P, whose mark holds private labels, gets a worker Identity W with GitHub access to the repo and no private sets. Today `CreateIdentity` makes W with Rai approving; on P’s own it needs the management grant.
2. P sends W the brief. W may not hold P’s labels, so the Dispatcher holds it until a judge or Rai releases it unlabeled, or refuses it.
3. W does the task and pushes. W holds no labels, so its GitHub writes declassify nothing.
4. W mails its result to P, which gains W’s labels: none.

This uses worker Identities, held messages (step 6) and the declassify judge (step 8), and needs no egress write judge. Proposed: the egress write judge waits until a walkthrough shows this route too slow or awkward.

**Variant: a judged channel into a clean Environment.** An option Rai is considering, not a decision. Rai, 2026-12-31: “I guess one could potentially also do something like judge judging a channel where the channel is how the agent talks to a container in which it has e.g. GitHub access. Where it could deny commands and such, refuse to allow info through if it's classified, or close the channel”. P drives an Environment E bound to W directly, with no second agent, and a judge sits on that channel.

- Built from: [Executor over gRPC](../controlplane/environments/runtimeproxy/SPEC.md#environment-runtime-proxy-authorization), enabled on staging, which runs processes only in an Environment bound to the caller’s own Identity and refuses any other with `PERMISSION_DENIED`. Missing: a grant letting P call Executor on W’s Environment, a new grant kind, and a decider on the calls that carry P’s data in, `StartProcess` (command line and environment) and `WriteProcess` (stdin). Closing the channel is the decider refusing from then on, or Rai revoking the grant. What comes back through `ReadProcess` and `ReadFile` carries W’s labels: none.
- Against the worker route: P keeps its own context, so no second agent has to work without it. But every command and stdin write is a decision rather than one brief per task. Each is short and structured, which may be easier to judge than free text but is far more frequent. It adds two shapes, the cross-Identity Executor grant and a decider in the Executor path, where the worker route reuses mail and held messages.

Friction to test in the walkthrough:

- Every follow-up brief goes through the decider again.
- W cannot be given private context, so a task that needs some stalls or comes back to P.
- How many briefs could be made only of public references, such as a repo, an issue and file paths, and so pass mechanically without a decider.
- For the variant: how many commands per task reach the decider, and how slow that is.

## Where staging stands

- LLM route grants exist and refuse: LLM ingress since 2026-12-30 ([#29254](https://github.com/agentydragon/ducktape/pull/29254)), the Dispatcher at Session creation and model changes ([#29532](https://github.com/agentydragon/ducktape/pull/29532)). Model rules would add a check of the mark to these.
- Inbox sends are gated by the recipient’s Identity ([#29073](https://github.com/agentydragon/ducktape/pull/29073)), in the Dispatcher that would hold messages.
- Each Volume has an Identity and attaches only to that Identity’s Environments ([#29543](https://github.com/agentydragon/ducktape/pull/29543)), so files stay under one mark.
- Every launch from one preset group runs as the group’s Identity, `public-coder`, `haku` or `finance-agent` ([#29105](https://github.com/agentydragon/ducktape/pull/29105)). A group’s launches would share one mark.
- `inference-experiments` is in `DEFAULT_POLICIES` ([`egress.py`](../../cluster/cdk8s/agentplane/egress.py)), so every preset Identity, `haku` included, reaches the cheap-experiments routes (Gemini, Mistral, Haiku 5.5, GPT-6 Luna; [`policies.py`](../../model_catalog/policies.py)) through LiteLLM egress, outside route grants. Rai, 2026-12-29: “Inference-\* should be separate from 1 actually, if I want to change the LLM inference things I can do that manually differently”.
- Would-be conflicts: `finance-agent` and `claude-ai` hold finance reads and every route set; `haku` holds finance reads and the local and Anthropic routes. The `claude-ai` and `haku` GitHub writes are the bug-report case.
- PolicyService keeps no history: a revoke deletes the `policy_binding` row and `policy_set` keeps only the current spec ([baseline](../policy/migrations/00054_baseline.sql)). A mark that revoking never lowers cannot be derived yet.

## Before implementing

Workflow walkthroughs with Rai, when he calls for them. Rai, 2026-12-31: “Things that I will want to walk through before actually implementing will probably be something like helping you walk me through some workflows I'd want to run and how they would work, see where there would be friction, etc - later”.

## Design constraint: an additive layer

Rai, 2026-12-31: “it would be nice if it could apply as an additive or flag guarded additional layer or something like that, possibly a set of features - so decisions stay reversible if wrong”.

So labels never change what a grant means. With every switch off, Agentplane decides exactly as it does today. Each feature, such as conflicts, model rules, held messages, pre-approved sets and each judge, has its own required setting in the service that applies it, like the route grants’ `OBSERVE` and `ENFORCE` modes. Turning a feature off stops its effect at once and keeps the facts it recorded, so turning it back on loses nothing. Removing a feature is ordinary code and schema removal, with any table drop in its own PR.

## Steps, lowest regret first

Steps 1 to 4 add no grant kind and refuse nothing (Rai, 2026-12-31: “For now hold off on adding the grants that don't yet exist”). Marks can grow from Rai’s grants alone, so they need no pre-approved sets.

1. **Label catalog.** Each label, the rules and Actions that reveal it, the conflict records, and the routes its data may reach. Text only. Off: delete the text.
2. **Exposure report from Git.** The catalog as constants beside [`llm_route_sets.py`](../../cluster/cdk8s/agentplane/llm_route_sets.py), and a report of each Git-declared Identity’s would-be mark, its conflicts and every route it can reach, `inference-*` egress included. It renders nothing into manifests, so no runtime change. Bindings granted through Actions wait for step 3. Off: delete the constants and the report.
3. **Binding history in PolicyService.** An append-only record of every grant, revoke, expiry and set edit, from which marks are derived. A new table written beside the existing binding writes, behind a PolicyService setting; nothing reads it yet. Bindings live when it starts are recorded as of that moment, and earlier revokes are lost, so marks can only cover what happened after it starts. Off: stop writing. Removal: drop the table in its own PR.
4. **Observed marks.** Labels as an optional field on the rules and Actions that reveal data, where absent means no label. Marks derived from the history. LLM ingress, the Dispatcher and egress log what they would refuse, as route grants observed before they refused. Each checking service has an `OFF` or `OBSERVE` setting. Off: set `OFF`. Removal: drop the field, reserving its number.
5. **Enforce conflicts and model rules.** Two separate `ENFORCE` settings, so either can run alone. Off: back to `OBSERVE`; refusals stop at once, and marks and history stay.
6. **Held messages, with only Rai deciding**, plus the budget, residue mark and record. A Dispatcher setting; with it off, every message is delivered as today. Off with messages still held needs a choice for those messages, release all or leave them for Rai, made before this ships.
7. **Pre-approved sets**, independent of 1 to 6. Every policy reader ignores non-active bindings before anything writes one, since a stale reader would treat a pre-approval as a grant. A binding state beside today’s active bindings. Off: stop writing pre-approvals and delete the existing ones, which grant nothing until taken; taken sets stay ordinary bindings.
8. **Judges:** the declassify judge agent, then the egress write judge if a walkthrough calls for it. A judge decides only through a grant Rai writes, and the egress judge has its own setting. Off: revoke the judge’s grant, so its held messages fall back to Rai, and turn the egress judge’s setting off.

## Deferred and out of scope

- Paraphrasing declassified messages, which would destroy most hidden encodings: Rai would skip it “at first at least”.
- Covert channels in fetches, such as package downloads: out of scope.
- Approval judges for Actions: “relatively lower priority” (Rai, 2026-12-29), a separate design.

## Open

- Whether to build any of it.
- Where labels, conflict records and label definitions live: Git-declared beside the PolicySets, or PolicyService records.
- A central Session attached to the moved Environment and another one: move everything it touches, or refuse.

## Prior art

Decentralized label model (Myers and Liskov, 1997); Chinese Wall policy (Brewer and Nash, 1989) and separation of duty in role-based access control; robust declassification (Zdancewic and Myers, 2001); paraphrasing against encoded reasoning (Roger and Greenblatt, 2023); information-flow control for agents, such as Microsoft’s FIDES and CaMeL; eligible assignments in Microsoft Entra Privileged Identity Management.
