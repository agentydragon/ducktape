# What should an inbox notice show?

A green check and a request to change course look identical in the
[current input](../../controlplane/session_dispatcher/internal/store/mailbox_notice.go).
The agent sees an inbox ID and two cursor snapshots. It has to
[fetch the entries](../../subscriptions/docs/agents/inbox_handling.md) to tell
them apart. It can skip that step, or fetch a page, assume it's all CI, and
acknowledge past a correction. Neither a confirmed input nor an advanced
cursor measures that failure.

Changing the timer alone can't distinguish these cases. The
[staging settings](../../../cluster/cdk8s/agentplane/control_plane_workload.py)
allow 2 s of quiet for default entries and 15 s for routine CI. The respective
10 s and 30 s caps bound batching time. Neither bounds a tool wait or time to
action. See the [replay](README.md#timing-replay) for why even a longer
cooldown can produce more prompts.

## What other agents do

- **Claude Code on the web.** A [PR watch fix](https://github.com/anthropics/claude-code/blob/705f5bd48dadf27760f57b10db3c4b70f8691dc7/CHANGELOG.md#L1912)
  removed a redundant second update after inline review comments without a
  review summary. Compare the information in successive updates, not just
  their arrival times. This confirms a watch in a running cloud session.
  [Starting a scheduled task on a new PR](https://github.com/anthropics/claude-code/blob/705f5bd48dadf27760f57b10db3c4b70f8691dc7/CHANGELOG.md#L1238)
  is a separate path. Neither entry specifies the batching window, prompt
  format or acknowledgement protocol. [Stop defers a queued notification](https://github.com/anthropics/claude-code/blob/705f5bd48dadf27760f57b10db3c4b70f8691dc7/CHANGELOG.md#L367)
  until after the user's next turn, a useful case for testing wake policy.
- **Claude Code CLI.** [Monitor](https://github.com/anthropics/claude-code/blob/705f5bd48dadf27760f57b10db3c4b70f8691dc7/CHANGELOG.md#L7284)
  combines a script's final output and exit in one notification to save a
  model turn. This suggests combining a check's conclusion and short failure
  detail when both are already available. A [channel startup fix](https://github.com/anthropics/claude-code/blob/705f5bd48dadf27760f57b10db3c4b70f8691dc7/CHANGELOG.md#L663)
  also shows that messages can arrive before tool discovery completes.
  Test a wake when the mailbox tools aren't ready yet.
- **OpenClaw.** [Collect mode](https://github.com/openclaw/openclaw/blob/aae756616060006c9b67279c84a979e05193edd2/docs/concepts/queue.md#L20-L29)
  batches only compatible routing, permissions and execution settings.
  Channels with durable intake keep separate turns. [Steering](https://github.com/openclaw/openclaw/blob/aae756616060006c9b67279c84a979e05193edd2/docs/concepts/queue-steering.md#L34-L44)
  can put a person's message alongside tool results before the next decision.
  Its [queue overflow policy](https://github.com/openclaw/openclaw/blob/aae756616060006c9b67279c84a979e05193edd2/docs/concepts/queue.md#L77-L83)
  called `summarize` keeps full text and sender for each grouped message.
  Batching can save turns without reducing the text the model must read.
- **Codex.** Its [inter-agent delivery modes](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/core/src/agent/control/delivery.rs#L18-L44)
  separate attributed content from triggering a turn. Queue-only, waking
  a non-root worker and starting a new task have different semantics.
  [Completion routing](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/core/src/agent/control/completion.rs#L97-L142)
  can queue a result without waking the parent. This is internal Codex
  behavior, not a capability we can assume for ordinary app-server input.

## Experiment: vary content before timing

Keep debounce fixed. Compare today's pointer with two opt-in renderings,
selected by subscription or authenticated source and message type:

1. **Summary.** For CI, group by repository, PR and head. Show counts and
   changed conclusions. Keep a review, cancellation or failure visible even
   when newer checks pass. Example: “PR 42 at abc123: 9 passed, lint failed,
   1 review. Read through cursor 35.” A mixed batch must mention other
   sources even when their bodies don't fit.
2. **Full text when it fits.** For a short direct message, show the exact
   body with its cursor and authenticated sender. Mark quoted data as such.
   An event about a Thread edit can point to a revision without containing
   its text. Fetch the current revision before acting. A preview can go stale.

Set a total size limit. For overflow or restricted content, identify omitted
entries and keep a pointer to the complete mailbox. Never infer who sent an
entry from its text, promote provider text to instructions, or let a sender
choose its own delivery privilege. Keep the prepared notice stable on retry.
Presentation doesn't advance acknowledgement or replace source checks.

Independently compare immediate wake, ordinary debounce and waiting for the
next turn with a bounded fallback. Queue-only needs an explicit wake plan
when the worker is idle. Don't require native activity hints for correctness.

Repeat the [correction task](README.md#did-the-worker-change-course) with
the correction first, buried among checks and just beyond the preview cap.
In each case also append a correction after preparation. Track whether the
worker fetched the relevant page, changed its choice before acting, and
acknowledged only handled entries. Compare tokens, wakes and time to action.
The scripted worker scores choices; testing whether a model ignores a notice
requires trials with the different renderings.
