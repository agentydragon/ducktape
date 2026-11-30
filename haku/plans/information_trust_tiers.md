# Information trust tiers — which provider may see what, and who enforces it

**Status: design needs a new implementation baseline.** The Console-hosted session runtime,
Matrix channel, and Console Recall integration were retired; the former Haku recall index
was removed. The Matrix and Console mechanics below describe the earlier design, not existing
controls or a dispatchable implementation. Before using it, choose the conversation and
agent runtime, identify every cross-tier read and write boundary, and design enforcement there.
Trust-tier labels, grants, membership enforcement, and classifier backstops remain open.

Operator, 2026-08-15: several agent kinds, each cloning a different workspace repo, talking to
each other in Matrix rooms the operator is also in, with the high-trust agent delegating
unsensitive work down.

**The proposed v0 covers the structural half** — workspace repos, room tiers, enforced membership — and
governs message content by instructing agents not to share, with a classifier added later as a
backstop. What that bet does and does not rest on is § v0 below; the classifier's design is kept
here because deferring it is not the same as leaving it unshaped. Git-content classification is
out of scope and lower priority, with its findings parked for the plan it needs.

**This supersedes the zone experiment.** <../archive/2026_08_multi_agent.md> — the dispatch plane and its
zai/oai/local zones — is retired (operator, 2026-08-15), so it is cited below only for the
observations that outlived it, never as pending work. It also carried a dangling forward
reference to a `capability_dispatch.md` that was never written; that reference's subject is this
document's.

## The reframing that makes this tractable

The ask reads "agents at different trust levels", but the agent is not where the trust lives.
**Everything in an agent's context reaches its model provider.** The tier is a property of the
_provider_; the agent is the vehicle that carries data to one. Two consequences:

- **The thing to label is the corpus, not the message.** `haku-state` is Anthropic-only because
  it is the personal-data motherlode; ducktape is public; k8s diagnostics is neither. A label on
  a corpus is durable and checkable.
- **Candidate enforcement points** include the workspace mount, reflected credentials, the
  LiteLLM route available to the harness, and its egress perimeter. Verify the selected
  runtime enforces each control for each tier.

That is enforceable. "Classify each message before it crosses" is not, by itself — it is a
probabilistic filter on output from an author assumed adversarial. Both are wanted; only the
first is the boundary.

## An agent kind is its workspace repo

Operator, 2026-08-15, and it is the right mechanism: **agent kinds are distinguished by which
repo they clone as their workspace.** That makes the corpus label above operational rather than
notional — the tier of an agent is a fact about its manifest, checkable from outside, not a
judgment about its behaviour. It also composes with everything this deployment already has per
kind: a SandboxTemplate and claim, a ServiceAccount and RBAC, an egress perimeter, a LiteLLM
route. The workspace clone is already how the Haku sandbox bootstraps, so this is the existing
mechanism carrying one more meaning rather than a new one.

Two things it does not do, and both matter:

- **A repo is a label only while its contents are homogeneous.** The moment a lower tier needs to
  touch part of a higher-tier repo, the answer is to split the repo, not to subdivide the label —
  which is exactly what 2026_08_multi_agent.md already anticipates in wanting `ui/` out of `haku-state`
  before frontend chores can be offloaded. Expect the tier boundary to force repo splits, and
  treat that as the design working rather than as friction.
- **The workspace is not the only inflow.** MCP tool results, room history, and anything another
  agent says all land in context regardless of which repo was cloned. So the repo bounds the
  **starting** corpus, not the accumulated one — which is precisely why the channels between
  agents need their own check, and why that check cannot be inferred from the mount.

## v0 is structure only, and the classifier is a later backstop

Operator, 2026-08-15: agents will mostly be well behaved and will follow an instruction not to
share sensitive information, so **v0 ships without any classifier** and the classifier arrives
later as a backstop. That is a smaller bet than it sounds, and it is worth being precise about
what it does and does not rest on.

**What v0 still enforces structurally**, with no reliance on any agent behaving:

| Control                           | Enforced by                          |
| --------------------------------- | ------------------------------------ |
| Which corpus an agent starts from | its workspace repo, a manifest fact  |
| Which credentials it holds        | what is reflected into its namespace |
| Which hosts it can reach          | its egress perimeter                 |
| Which model provider it can reach | its LiteLLM route                    |
| **Which rooms it can be in**      | the room's tier, console-enforced    |

**What rests on instructions, and it is exactly one thing:** the content of a message the
high-trust agent chooses to type into a lower-tier room. Everything a lower-tier agent can
_reach_ is structural; the only path from the high corpus to a low room runs through Haku
deciding to write it down. That is a narrow trusted surface for a v0, which is what makes this a
reasonable place to start rather than an optimistic one.

**The deviation, recorded rather than glossed.** <../docs/security.md>'s doctrine is enforcement
at the perimeter, never by in-agent rules, and its threat model assumes Haku can be steered by
prompt injection through any source it reads. v0 governs message content by instruction alone,
which is an in-agent rule. That is a deliberate, scoped exception for one channel — not a
revision of the doctrine — and the condition for closing it is the classifier below. Anyone
reading the invariants and finding this inconsistent is reading correctly.

**A structured task envelope helps more here than it did before.** It was proposed as a way to
make a classifier's job tractable; with instructions as the primary control it does something
better, which is make compliance easy. "State goal, inputs and acceptance criteria in fields" is
a far more followable rule than "be careful what you mention", and it keeps free narrative — where
inadvertent detail actually lives — out of mixed rooms by construction.

## Corpus separation covers past conversations, not just repos

An agent should read only conversations its tier permits, including through search and
retrieval. Label conversations and retained derived data, fail closed for unlabelled legacy
content, and enforce the label on every read and search path. The old Console conversation
and Recall implementation was retired, so these controls need owners in the chosen replacement
runtime rather than a change to the former Console reader. Decide how cross-tier access is
authorized before exposing shared history.

## Running several agents: constraints that outlive the Matrix design

Operator, 2026-08-15: several agent kinds, each in its own conversation, plus rooms shared with the
operator. The Matrix/Console machinery that made this cheap (`channel_attachment`, one sync loop
over N rooms, on-demand sandbox allocation) was retired; what transfers to a replacement runtime:

- **Distinct identity per agent kind is load-bearing.** Room-tier policy keys on membership, and
  membership means nothing if agents share an identity. Provisioning follows the Forgejo-token
  doctrine: GitOps produces each credential, drift is fixed in the provisioner, and each identity
  joins only invites from the operator.
- **A DM's tier is derived, not asked for:** a two-party room of operator + agent X is created at
  X's tier. Only multi-party rooms declare a tier. Conversation lists must name the agent too.
- **One transcript home, many subscriptions.** Auto-forwarding the end-of-turn reply is 1:1 by
  construction, so at most one conversation is _attached_ (wakes a turn, replies implicitly) and
  the rest are _subscribed_ (context in, explicit room-addressed send out). Enforce it as a
  partial unique index on a role column so two transcript homes are unrepresentable.
- **Subscriptions belong to the agent, not the session**, which rotates on compaction/failure. A
  replacement session must be told its subscription set and which conversation is home; without
  that, room-stamped provenance is uninterpretable and addressed replies are guesses.
- **Loops are stopped by a per-room turn and budget cap, not by mention gating.** Agents addressing
  each other by name loop just as well. Wake on every message; debounce and serialized turns
  already coalesce bursts. Each agent ignores its own sends and other agents' unless addressed.
- **The send tool takes a room id; the console validates it against the agent's subscription set**,
  which the tier policy already bounds. Reaching up is refused by the rule that governs
  membership. Both sends go through the outbox, so the classifier gates them identically.
- **Membership and attention are separate tools.** Membership (what the agent can read) is owned by
  the console/operator and tier-enforced; an agent never gets join/invite/leave. Attention
  (mute/unread over rooms it is already in) is safe to delegate. A self-mute shows a notice in
  the room and expires, so the default drifts to listening; the attached room cannot be muted.

## What this inherits from doctrine, including the uncomfortable parts

<../docs/security.md> already states the test, and it applies here unchanged: **every new write
path is evaluated against its destination's trust independently of the egress allowlist.** A
lower-tier agent _is_ a destination, and handing it context is a write path to another company.
So "may Haku delegate this?" is the same question as "may this land in a public CI artifact?",
asked of a different endpoint. This design adds a destination class; it does not need a new
principle.

Two inheritances that constrain the classifier specifically:

- **Haku is assumed adversarial**, so the delegating agent is an untrusted author of the
  delegation payload. The classifier is not reviewing a trusted party's summary — it is reviewing
  output from something a prompt injection may be steering. That is the strongest argument for
  putting the check outside the agent, and equally the reason it cannot be the only control: an
  author who can observe the classifier's behaviour can iterate against it.
- **Enforcement at the perimeter, never by in-agent rules.** An LLM classifier is in-band and
  probabilistic — structurally closer to an in-agent rule than to a perimeter. It belongs as
  defense in depth on the one channel that must cross, not as the thing that makes crossing safe.

**So the primary control is never "the classifier approved it".** It is that the lower tier never
had the higher corpus mounted, never held its credential, and cannot reach it over the network.

## The classifier, when it comes

### What it is for

The threat is **not primarily a malicious lower tier extracting secrets**. It is the **high-trust
agent volunteering something that should never have reached a room a lower-tier agent is sitting
in** — Haku mentioning the operator's embarrassing medical condition while coordinating work, in
a room where an OpenAI-backed agent is a member and therefore its provider sees every word. It is
inadvertence rather than attack: a helpful agent supplying context. That is also why v0 can defer
it — an instruction is a reasonable control against inadvertence, and a poor one against an
adversary, which is the residual the backstop closes.

### Halt and catch fire

Operator, 2026-08-15: a triggered classifier may simply **halt** — no redaction, no
continue-without-that-sentence, no negotiating with the agent about what it may rephrase. That
choice deletes most of the design:

- **No withheld-message rendering, and no incoherent-room problem.** An earlier draft wanted a
  `withheld` event kind so the room stayed readable and the other agents were not left waiting.
  If a trip ends the conversation, incoherence is the correct outcome.
- **No "what does the agent learn" dilemma.** Telling an agent precisely why a message was
  refused hands an adversarial author the decision boundary; telling it nothing invites a
  rephrased retry. Halting answers both: nothing continues, so there is nothing to iterate
  against.
- **Recall matters more than precision.** A false positive costs an interrupted session and an
  operator's attention — annoying, safe, and visible. A false negative is unrecoverable, because
  a federated event cannot be unsent and the provider has already received it. Tune accordingly;
  this is the rare case where a jumpy detector is the right failure direction.

### The outgoing queue, which is what makes it async

Operator, 2026-08-15: outgoing messages go into a **queue**, the classifier consumes the queue and
decides, and the first failed message halts — for that agent.

**This dominates both options an earlier draft weighed**, and it is worth seeing why rather than
just taking it. That draft posed synchronous (prevents the message, costs latency on every message
forever) against after-the-fact (costs nothing, but the message has already federated and is
unrecoverable). A queue in front of the room is **neither**: it is asynchronous with respect to the
_agent_, which never waits and does not know the check exists, and still strictly before the
_room_, because nothing has been posted when the classifier sees it. The latency moves from the
turn to the delivery — the room sees a reply a beat later — which is the cheap place to put it in a
chat surface.

Four properties it needs, and one of them is not obvious:

- **Ordered drain, per room.** A held message must not be overtaken by the ones behind it, which
  is what makes "the first failed message halts" a coherent rule rather than a race.
- **Hold, do not discard, what was queued behind the failure.** Those messages are the evidence
  for working out what happened, and they cost nothing to keep.
- **Halt scoped to the agent** is the right default here, narrower than the "widest is safest"
  this document argued before. The disclosure is one agent volunteering the operator's data, so
  stopping that agent stops the source; other agents in the room continuing is a feature, not a
  gap. Widen only if a failure is ever found that is not attributable to one sender.
- **The queue is the room outbox, and it is not new.**
  `session_outbox` turned the Matrix pacer's deque into rows for delivery reliability, and
  <../console/plans/conversation_layers.md> § 5 wants the same rows for channel reconciliation. This makes a third consumer, and the one that changes the priority: an outbox is
  a prerequisite for the classifier rather than a tidy-up, because a classifier needs somewhere
  durable to **hold** a message while it decides.

**So v0 builds the queue and no classifier — and the queue is already built.** `session_outbox`
and `channels/matrix/outbox.py`'s `RoomOutboxDrain` landed as stage 5 (#4104), with nothing
consuming them but delivery, which is exactly the reliability improvement that stage wanted. The
classifier lands later as a stage in front of the drain. That is a clean seam, it means the v0/v1
boundary costs no rework, and this half of v0 costs nothing at all now.

### Where it runs: local is a preference, not a requirement

An earlier draft of this document argued that the classifier had to run on local GPUs or it would
disclose the content to the party it was deciding about. **That is wrong for the topology
actually wanted** (operator, 2026-08-15: Anthropic would be fine), and the reason is worth
keeping because it is what makes any future placement decision easy.

The tiers are not peers with symmetric ignorance. The **high tier is Anthropic** — Haku runs
there with `haku-state` mounted — so the sensitive content has already reached Anthropic by
construction, before any classification happens. A classifier hosted there discloses nothing new;
it is the top of the order, exactly as the archived plane assumed. The peers-with-different-
allowlists framing was about OpenAI's access being whitelist-shaped, and that is a statement
about what OpenAI may **receive**, not about a corpus Anthropic lacks.

So placement is an ordinary engineering choice, and both options are live:

- **Anthropic** — strongest model on the hardest judgment (paraphrase, inference chains, oblique
  reference), no GPU contention, no extra moving part.
- **Ollama on the operator's GPUs** — cheaper per call, lower latency, and no dependency on a
  provider being reachable to decide whether another provider may be spoken to. Its cost is real:
  a small model is the weakest link guarding the strongest secrets, and GPU model residency is a
  known constraint — <../x/dispatch/local_dispatch_zone.md> reached for a scheduler because
  running agents across several models thrashes it. A synchronous classifier in the send path is
  one more resident model, and one that must answer **now** rather than when a slot frees.

**The one condition that would make local structural**, worth writing down before it is
forgotten: a tier whose corpus Anthropic must not see. Nothing in the current design has one, and
if one is ever added the classifier's placement has to be revisited before that tier is.

### Where it hooks in, and what it does not cover

The former Console-owned Matrix send path was a proposed choke point, but it was retired with
the hosted session runtime. A replacement needs an operator-controlled send boundary that the
agent cannot bypass before a classifier can enforce anything on outbound messages.

It covers **outbound** only. A lower tier's messages and results coming back are an **integrity**
concern, not a confidentiality one, and need no classifier — they need the treatment every
adversarial source already gets. 2026_08_multi_agent.md made the same point about sensor output, and it
survives that document's retirement.

### Git content: its own plan, and lower priority

**Out of scope here** (operator, 2026-08-15) — it needs a plan of its own and is not urgent.
Three findings to carry into that plan rather than re-derive:

- **The egress proxy is the wrong layer for content.** Classifying pushed content
  means parsing git's smart-HTTP protocol and unpacking packfiles inside the proxy, on a path
  that has to stay fast, for payloads that are large, compressed and delta-encoded.
- **The destination already has the content unpacked.** A **Forgejo pre-receive hook** is
  synchronous and refuses the push, which is the semantics actually wanted; a **required CI
  status** on PRs is weaker (the content has already landed on a branch) but needs no protocol
  parsing at all.
- **Repository scoping is separate.** Whether an agent may push to a repository is a metadata
  decision; evaluate whether the selected egress policy can enforce it on each Git transport.

Per-repo push scoping and runtime-steerable egress grants remain open in <../TODO.md>.
The former Haku proxy and Console approval queue are retired; choose the enforcement and
approval owner against the current Agentplane egress architecture before planning either.

## Shared rooms, with the operator in them

The chosen shape (operator, 2026-08-15): agents talk to each other in Matrix rooms the operator
is also a member of, and messages pass the classifier on the way in. This section is what that
requires — the objections that mattered are absorbed as requirements rather than as reasons not
to.

**The room carries a tier, fixed at creation, and membership is enforced against it** (operator,
2026-08-15). The room's tier is the maximum sensitivity that may be said in it; an agent may join
only if its provider is cleared for that tier. A `low` room can hold Anthropic- and
OpenAI-backed agents together; a `high` room admits only agents cleared for `high`.

**This is strictly better than deriving a floor from current membership**, which is what this
document proposed first, and it is worth being explicit about why so it does not drift back:

- **The classifier checks against a constant.** A message is judged against the room's declared
  tier, not against whoever happens to be present, so the same message gets the same answer
  regardless of who joined since. Under the derived-floor version, membership changes
  re-parameterized every future message in the room.
- **Structure and content separate cleanly.** Membership enforcement is a structural control
  deciding **who may hear**; the classifier is the in-band residual deciding **what may be said**.
  Two layers, each doing one job, and only the second is probabilistic.
- **The downgrade problem disappears.** A room could previously be spent permanently by adding one
  cheap agent to it. An immutable tier makes that unexpressible: the invite is simply refused.
- **So does the history trap, which was the sharpest requirement here.** Under a derived floor,
  `m.room.history_visibility` had to be `joined` at creation, because Matrix's default `shared`
  lets a new member backfill everything said before it arrived — unclassified against its
  presence. With an immutable tier, **anyone permitted to join is already cleared for the room's
  entire history by construction**, so backfill discloses nothing new. Still worth setting
  `joined` as defense in depth; it stops being load-bearing.

**What enforces membership.** Not the homeserver: Matrix membership is whoever gets invited, and
the operator can invite from Element by hand. The console is the enforcement point: it holds every
agent's credential and no agent has a join tool, so no agent can put itself in a room. The
operator's own mistaken invite needs **membership reconciliation**: the console compares each
room's members against its tier and removes one that should not be there, the same reconcile loop
<../console/plans/conversation_layers.md> § 2 describes, over membership instead of messages.

**Operator presence is detection, not prevention.** By the time the operator reads a leak, the
event has federated to every member's homeserver and its provider has already seen it. That is
the argument for the classifier being synchronous and fail-closed rather than an audit log — and
equally the argument for keeping the operator in the room anyway, because their reaction is the
only calibration signal the classifier will ever get.

- **A withheld message has to be visible as withheld.** Silently dropping one leaves the operator
  unable to tell whether the agent answered, and leaves the other agents waiting on a reply that
  is never coming. It wants its own `RoomEventKind` in the tag vocabulary
  (<../console/channels/matrix/client.py>) so the room shows that something was said and held.
- **Loop protection stops being optional.** Several bots in a room need the per-room turn and
  budget cap above: the operator being a **member** does not mean the operator is **watching**.

Recorded so the trade is explicit rather than forgotten: the archived dispatch plane's job/result
shape had none of these problems, because request/response has no shared store to sit at a floor.
What the room buys instead is that the operator can watch the coordination happen and can join in,
which the job shape never offered.

## The named workloads need less than the classifier

The three the operator named are well chosen: each is already low-trust-shaped, and **none of
them requires the classifier to be good**, because none hands the lower tier any of the higher
corpus.

- **k8s diagnostics.** `cluster-diagnostics-reader` is deliberately **secret-free** — no
  `secrets`, no `pods/log`, no `configmaps` — which is exactly what makes it delegable. The line
  to hold is that the other readers (`logs-configmaps-reader`, `secrets-reader`) are separate
  bindings and must not follow it down. "Nonsensitive k8s stuff" is not a property of Kubernetes;
  it is a property of that one ClusterRole, and the split already exists
  (<../../cluster/docs/agent_rbac.md>).
- **ducktape code.** Public, and trusted-by-**review** rather than by author — so a lower-tier
  agent proposing a PR is safe by construction, since the operator's review is the boundary. The
  prerequisite is plumbing, not trust: 2026_08_multi_agent.md's Forgejo mirror automation plus PR rights.
- **Kitchen.** The [stocking subagent plan](kitchen_stocking_subagent.md) calls for bounded writes
  with the credential held server-side. Its household data policy and provider still need review.

The pattern under all three, and the thing to build toward first: **delegate a capability, not a
corpus.** Everything that works this way lands before the classifier exists, and is not waiting
on it.

## Open questions

- **What exactly the instruction says.** In v0 this **is** the control, not a supporting detail,
  so the old "oai prompt line" question from 2026_08_multi_agent.md is promoted to the top: which
  categories never enter a lower-tier room, stated concretely enough that an agent can follow it
  and the operator can tell when it was not followed. Seed conservatively and widen from
  observation.
- **Who declares a room's tier?** The tier is immutable once set, which makes creation the only
  moment that matters and the one authority to name. Agent kinds get theirs from a ducktape
  manifest and so are not Haku's to change; rooms need the same answer.
- **Does a lower-tier agent's memory inherit the tier of what it was told?** Anything durable it
  keeps — a state repo, a scratch note, a session outliving the task — carries what it was told
  forward into unrelated work unless the tier travels with it. Its workspace repo bounds where it
  can write that down, which is one more reason the repo is the right label.
- **How much does the operator want to see?** Coordination chatter in a room the operator is in
  becomes a notification surface. Muting it defeats the point of being there; not muting it makes
  the room unusable for the operator's own conversation with Haku — an argument for inter-agent
  rooms being separate from the operator's DM even though the operator is in both. It matters
  more in v0 than later, because until the classifier exists **the operator is the only
  detector**: nothing else will ever notice a leak.
