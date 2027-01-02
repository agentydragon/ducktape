# Notifications: reliable wake, watch lifetime and filtering

**Direction set 2027-01-02; mechanism not chosen.** The operator wants to replace the current notification model
with one the agent controls (their words below). How is open, to be found by trying it out. The 2027-01-01 entries
were recorded as "inputs to record for design". [`NOTIFICATION_WAKE_FILTER_DESIGN`](task_dag.md#notification_wake_filter_design--reliable-wake-watch-lifetime-and-notice-filtering)
tracks it. When the next notice goes out stays in [notice delivery](notice_delivery.md); standing agents and cron
stay in [persistent agents](persistent_agents.md).

## Operator inputs, 2027-01-01 UTC

Three things in tension (20:14):

1. "i want to have some things reliably waking up sessions, e.g. things like ci failing on their pr"
2. "natural way that it looks like agents like codex/claude behave by default without harness adding stuff is they
   finish one pass and then they do not e.g. leave behind armed monitors/watches checking for things happening say
   30 min after they have completed their pass"
3. "the thing we've built over-delivers notifications including all that spam we've sseen like highly granular per
   session updates and such - for which a nice thing might be something like letting agents write their own
   filtering scripts or such to run, but then that would be running agent-written code, or proliferating a bunch of
   filtering options or whatever that would live in notifications machinery"

Around them:

- **Decided, 20:09:** "we should make sure that agents know that their subscriptions are theirs to manage, i.e. if
  they subscribed to something and the reason is no longer there, they should unsubscribe from it". This is an
  instruction in the agent-facing text, with no new mechanism.
- 20:09, on the Session subscription below: "even if it had kept watching it, i don't think that the watching
  session would have cared about it to the degree that it was told about every single notice". They asked whether the
  watched worker was "its to send prompts to or hand off tasks to". The feedback entry records a narrower
  example: telling an orchestrator that a Session it started has just completed its turn.
- 20:14: "i know claude code has Monitor, which runs a script in harness container and also has some upper deadline
  iiuc." 20:16: "codex also has a thing called "persistent mode"". 20:17: "it might be one of our inputs".
- 20:20: "code-mode-style either long-running cells or v8 isolate pieces of code the agent can write that can process
  how its notifications get handled; code mode is nice in that it has basically 1 model for how everything works, so
  if we could also fold handling of notifications in code mode into one model, that would be nice too". 20:21: "you
  can send a piece of code here and it will run with every notification you get" is "more likely than a cell that
  would run basically indefinitely".
- 20:22: "maybe one way might be something like letting the agent set up a callback that runs every N secs or
  someting from which it can do things like read notifications, send itself notices, etc.?"
- 20:43, after reading how Codex's Persistent mode works (below): "Wonder if we should maybe try that. I guess that
  together with something like an instruction to by default deliver prs and to get them to green might maybe be
  enough without even having to hang on a separate notification mechanism - ie letting the model handle it, but it
  would probably need me to actually test it out". 20:48: "If we go test it it might also mean having to change
  things like the agentplane guide or telling the agent to disregard the subscription requirements or such, so
  testing the things in parallel with normal sessions might be annoying".

## Operator direction, 2027-01-02 01:19 UTC

"replacing notifications with something more agent controllable like potentially persistent mode style stuff where
agent runs its own notifications or Claude code style stuff however they actually do it. Main pain around the current
notification model is we still have spam in it. I expect current models should be completely capable of correctly
managing their own notifications, if given the opportunity. We would just need to try out how exactly we would make
it work."

## Evidence: the January 1 inbox flood

From the [orchestration feedback log](../x/feedback/orchestration_feedback.md), January 1 entry (counts from
[#30086](https://github.com/agentydragon/ducktape/pull/30086)):

- The Actions worker got 2,232 inputs from Dec 31 08:44 to Jan 1 19:51. 2,165 were notices, and 419 of its 460 turns
  started from notices alone. From 15:06 to 19:45 its inbox gained 306 Session status entries from one subscription,
  310 GitHub entries from five PR subscriptions and six Action events. None needed action.
- Two watches outlived their reasons. One was a Session subscription on a peer, made for a handoff and never
  cancelled. The other was the peer's `rendered` branch watch, which waited for an image pin that landed at 13:10.
  222 commits reached `rendered` after the watch was created.
- The watches amplified each other. A notice delivered to the watched Session changes its pending count and active
  turn, which is a new snapshot for the watcher. One push to `rendered` led to one Runtime worker turn, then several
  entries and turns for the Actions worker. Two Sessions watching each other would keep waking each other.
- Most notices steer a running turn. 917 of the Runtime worker's 1,041 notices arrived during a running turn, 124
  started one and none queued. Still, 120 of its 152 turns had only notices as input.
- Filters are uneven. The Session source takes only a Session ID ([`SessionSource`](../subscriptions/api/notifications.proto)).
  It reports every change to materialization, admission, readiness, command counts, setup, failure cursor and active
  turn ([Session status subscriptions](../controlplane/session_dispatcher/README.md#session-status-subscriptions)).
  GitHub sources filter by event and action, default to completed checks, and mark their observations batchable.
  Staging holds batchable entries 15 s (30 s cap) and others 2 s (10 s cap)
  ([notice classes](../controlplane/session_dispatcher/dispatcher/README.md#contract)).
- Earlier that day an orchestrator told the flooded worker to stop reading routine notices. The worker then skipped
  notices for its own PRs for four hours.

## What exists

| Topic                                               | Where                                                                                                                                    | Bears on                                                                     |
| --------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------- |
| Next-notice timing, coalescing during busy turns    | [notice delivery](notice_delivery.md); `SESSION_ACTIVITY_STREAM`, `SAMPLER_NOTICE_DELIVERY_DESIGN`, `CI_WAKE_BASELINE`, `CI_WAKE_PACING` | When a notice goes out, not which entries matter                             |
| Reconciler-restored watches, minimum interval, cron | [persistent agents](persistent_agents.md); `SCHEDULED_AGENT_WAKE_DESIGN`, `MANAGED_SUBSCRIPTION_PROTECTION`, `SESSION_GOAL_LOOP`         | Input 1, for declared agents only                                            |
| An agent's command run on a schedule                | `COMMAND_WATCH_SUBSCRIPTION_DESIGN`                                                                                                      | Nearest to agent-written filters; location, Identity and limits still open   |
| Who may subscribe to what                           | `SUBSCRIPTION_AUTHORIZATION_DESIGN`                                                                                                      | Authority, not relevance                                                     |
| Whether delivery starts an Environment              | `WAKE_ON_DELIVERY_DESIGN`, `WAKE_ON_MESSAGE_REVIEW`                                                                                      | Cost of each wake                                                            |
| Deferred pacing, per-event wake, automatic expiry   | [freezer](task_freezer.md): `NOTIFICATION_NOTICE_PACING`, `ENVIRONMENT_EVENT_WAKE_POLICY`, `NOTIFICATION_SUBSCRIPTION_LIFETIME`          |                                                                              |
| Agents forgetting to follow their PRs               | [feedback log](../x/feedback/orchestration_feedback.md), 2026-12-23 entry                                                                | Input 2 observed; lists subscribing automatically on an observed PR creation |

## Open questions

No order, nothing chosen.

1. **Who arms the watch for "CI failing on their PR"?** The agent following guidance, as today; the platform on an
   observed PR creation; or a declared agent's reconciler. Which Session owns follow-up when several share an
   Identity and a GitHub account?
2. **When does a watch end?** Today the agent cancels it (the operator's rule), a default 7-day expiry ends it, and
   close cancels it. Should creation name an end condition, such as PR merged or closed, a named Session idle, or a
   deadline? Or is the instruction enough?
3. **What is a watcher told?** Every status change, or narrower events such as a turn completed or failed, or the
   Session needs input. Is that a new Session source event, a filter on today's source, or a handler's job? Any
   option must not report changes the watcher's own notices caused in the watched Session.
4. **Where does filtering live?** Directions the operator named:
   - Filter options in the notification machinery, per source like GitHub's. The cost is options proliferating per
     provider. Prior art sits in between: a restricted expression over each event (CloudEvents SQL in Knative
     Triggers, below), not general code. Agentplane already evaluates CEL in protovalidate rules.
   - Agent-written filter scripts. The cost is running agent-written code: where, as whom, under what limits.
   - A Code Mode handler run once per notification, the operator's likelier shape.
   - A callback the agent sets up to run every N seconds, reading notifications and sending itself notices.
5. **Is the handler and the callback one primitive?** (Coordinator's note, not the operator's.) A handler invoked on
   events, with a timer tick as one event kind, would run only when something arrives or a tick is due. It would
   match cron as an inbox subscription in [persistent agents](persistent_agents.md#cron-source-recovery-and-overlapping-work).
   A fixed every-N-seconds run costs a run whether or not anything changed.
6. **What would a Code Mode handler need from today's [Code Mode](../sampler/plans/code_mode_isolates.md)?**
   - A run outside a turn. A cell starts from an `exec` call in a turn, and `notify()` needs an active turn. What may
     a handler do with an entry: drop it, hold it, deliver it in a notice, summarise it, start a turn?
   - Limits that fit bursts. Staging stops a cell after 120 s (`cell_max_run_time`) and allows 12 live cells per
     Session. A handler runs per entry or per tick.
   - State across runs. `store` and `load` keep per-Session values in PostgreSQL, for example a last-seen state.
   - Reach. A cell's tool calls go through its Session's Sampler owner and tool catalog. Should a handler read
     sources (the PR, the watched Session), or see only the entry?
   - Harness coverage. Code Mode serves central sampler Sessions. Wrapped Codex and Claude Sessions don't use it.
   - Failure. On a handler error or timeout, deliver the entry unfiltered, hold it, or drop it? Who sees the error?
   - Registration. Per subscription or per inbox? Is it cancelled with the subscription and on close?
7. **What to measure.** `CI_WAKE_BASELINE` counts missed work and duplicates. Should it also count notices that
   needed no action and notice-only turns, as the January 1 evidence does?
8. **Is one long turn enough?** The operator's 20:43 direction: a Persistent-style turn that sleeps between checks
   and wakes on new input, plus a default "deliver PRs and get them green" instruction, with no separate notification
   mechanism. The operator would trial it beside normal Sessions (20:48). On `devel` `2fa50ffe`:
   - Wrapped Codex: the Environment image's Codex is 0.174.0 (`pkgsUnstable.codex`, nixpkgs `a349d4b3`). It has the
     `persistent` effort, sends it as Responses effort `disabled`, and turns on `sleep` for Persistent turns. The
     24 h turn budget came later. LLM ingress serves GPT-6.3 Astra's entry from the pinned upstream catalog
     (`openai/codex` `219674a3`), which lists `persistent` and its instructions. Dispatcher and Runtime pass any
     effort to Codex; the App holds launch-form and preset efforts to the route's `low`…`max`. Input during a turn
     reaches Codex as a second `turn/start`, which joins the running turn and ends a `sleep`
     ([harness protocols](../env/native/docs/harness_protocols.md)).
   - Central Sampler: refuses efforts outside the model's list, which comes from the same route declaration as the
     App's. No sleep: a cell stops after 120 s. Queued input makes a foreground cell yield.
   - Instructions: platform instructions and guides are one text per deployment. They say to end the turn and let a
     notice start the next (`/platform.md`) and to subscribe to each worker (injected platform instructions).
     `ducktape_pr_instructions.md` sends each PR to `/notifications/github.md`, which says to subscribe. A
     SessionPreset's `instructions` come after the platform instructions, so a trial preset can override them for
     its Sessions but not remove them.

## Prior art, checked 2027-01-01

**The agent writes a watch; the harness bounds it.**

- Claude Code [Monitor](https://code.claude.com/docs/en/tools-reference#monitor-tool): Claude "writes a small script,
  runs it in the background, and receives each output line as it arrives". "Every watch Claude starts has a deadline:
  5 minutes by default, at most 30 minutes". At the deadline Claude "gets one notice, so it can start the watch again
  if it's still needed". The agent writes the filter. The docs name no flood limit.
- Claude Code [background commands](https://code.claude.com/docs/en/tools-reference#background-commands) get 30
  minutes, up to 2 hours, in unattended sessions only. Monitors and background commands are not restarted when a
  session resumes ([scheduled tasks](https://code.claude.com/docs/en/scheduled-tasks)).
- Claude Code [scheduled tasks](https://code.claude.com/docs/en/scheduled-tasks): `/loop` and cron prompts fire
  "between your turns", only while the session is running and idle. A session holds up to 50. Recurring tasks
  expire after 30 days, and missed fires are not caught up. Self-paced waits are one minute to one hour.
  [Cloud scheduled tasks](https://code.claude.com/docs/en/web-scheduled-tasks) outlive the session and run at most
  hourly.
- Claude Code [hooks](https://code.claude.com/docs/en/hooks): an `asyncRewake` hook "runs in the background and wakes
  Claude on exit code 2", under its `timeout`. This is a harness-run script that decides whether to wake the agent.
- Codex background terminals keep a process across turns. The agent polls it with `write_stdin`, each poll waiting at
  most `background_terminal_max_timeout`, 5 minutes by default ([`core/src/config/mod.rs`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/core/src/config/mod.rs)).

**The agent keeps going instead of arming a watch.**

- Claude Code [`/goal`](https://code.claude.com/docs/en/goal) is a session-scoped Stop hook. A small model checks the
  condition after each turn. The user writes any turn limit into the condition. The loop also stops after several
  turns without a tool call, idle check-ins are capped at three, and background work gets a check-in after 30
  minutes.
- Codex [Persistent mode](https://learn.chatgpt.com/codex/long-running-work?surface=app), as documented: it "can keep
  a task open while Codex waits for new input. Tell Codex what to check, what to do when something changes, and when
  to stop." While **Resting** it "uses no model tokens". It is off by default, and `/persistent` or `/goal` turns it
  on. The docs give no duration, interval or token cap.
- Codex Persistent mode in the code (`openai/codex` at `cfbdbdcc`, 2026-12-28) is one long turn, not a loop.
  - It is the reasoning effort `Persistent` ([`protocol/src/openai_models.rs`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/protocol/src/openai_models.rs)).
    The bundled [`models.json`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/models-manager/models.json) gives it a `persistent_turn_budget` of
    `budget_seconds: 86400`, renewed every `43200` s. The code uses it only to compute the deadline the model is shown, beside "Use your 24-hour time budget
    fully" and "The task deadline is {{ deadline }}"
    ([`core/src/session/time_reminder.rs`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/core/src/session/time_reminder.rs)).
  - A `<persistent_mode>` developer block ([`prompts/templates/persistent_mode.md`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/prompts/templates/persistent_mode.md))
    tells the model to "Prefer an existing completion notification or product-provided wait mechanism. Otherwise,
    schedule the next useful check", "often 1–3 minutes for active near-term work, and back off when slower progress
    justifies it", and to give each follow-up "a stopping condition justified by the original task".
  - "Resting" is the `clock.sleep` tool ([`core/src/tools/handlers/sleep.rs`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/core/src/tools/handlers/sleep.rs)):
    up to 12 hours, in the harness, racing a timer against the turn's input activity. New input for the turn or an
    agent mailbox message ends it early. No scheduler runs checks: the model calls the tool and decides what to check.
- Codex goals are separate ([`ext/goal`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/ext/goal/src/extension.rs)). A goal is a `thread_goals` SQLite row
  ([`state/migrations/0029_thread_goals.sql`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/state/migrations/0029_thread_goals.sql)). When a turn ends and the
  thread is idle ([`core/src/tasks/lifecycle.rs`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/core/src/tasks/lifecycle.rs)), the goal extension starts a new
  turn with a continuation prompt. The code ends a goal after three empty automatic turns or three failed ones
  ([`ext/goal/src/accounting.rs`](https://github.com/openai/codex/blob/cfbdbdcc4a6308425c91e70d30fca332f1bdd530/codex-rs/ext/goal/src/accounting.rs)), on a non-retryable error or usage limit, or at
  `[goals] max_goal_token_budget`, which has no default.

**The product, not the agent, arms PR watches.**

- Claude Code on the web [auto-fix](https://code.claude.com/docs/en/claude-code-on-the-web#auto-fix-pull-requests) is
  a per-PR toggle. Claude "receives GitHub events for the PR including new review comments and CI check failures".
  It stops when the toggle is off or Claude is told to stop. "GitHub does not emit a webhook when the base branch
  advances." [PR Steward](https://code.claude.com/docs/en/pr-steward) refuses a second watcher on the same PR.
- GitHub Copilot's [cloud agent](https://docs.github.com/en/copilot/how-tos/use-copilot-agents/cloud-agent/review-copilot-prs)
  responds to `@copilot` only from users with write access. For comments on its own PR it decides whether to start
  a new session. It stops responding after merge or close.
- Devin wakes a sleeping session when its PR gets comments or fails lint
  ([2024 release notes](https://docs.devin.ai/release-notes/2024)). [Automations](https://docs.devin.ai/product-guides/automations)
  trigger on a completed check filtered by conclusion.
- Cursor has [CI autofix](https://cursor.com/workflows/autonomous-agents/ci-autofix) and
  [review-comment](https://cursor.com/workflows/autonomous-agents/autofix-pr-review-comments) automations. A staff
  [forum reply](https://forum.cursor.com/t/doesnt-follow-the-pr-and-automatically-fix-check-failures/160886) says
  the built-in CI toggle covers only PRs its cloud agent created.
- The common shape: the watch belongs to the PR the agent made. Events are filtered to a few kinds, mostly failed
  checks and human review comments. Each event starts a fresh run, and merge or close ends the watch.

**Filters as data, durable waits.**

- [Knative Trigger filters](https://knative.dev/development/eventing/features/new-trigger-filters/) follow the
  CloudEvents Subscriptions API dialects: `exact`, `prefix`, `suffix`, `all`, `any`, `not` and `cesql`, an expression
  like an SQL `WHERE` clause evaluated per event.
- Temporal waits for a signal or a durable [timer](https://docs.temporal.io/workflow-execution/timers) with a timeout.
  The wait and its deadline survive restarts, and a signal can move the deadline
  ([updatable timer](https://docs.temporal.io/design-patterns/updatable-timer)).
