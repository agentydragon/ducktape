# Night shift: Haku's overnight goal loop

**Proposed 2026-12-04.** Rai's original picture for Haku: always-on agents running something like
`/goal make Rai happy and self-actualized`, collecting small pieces of value while Rai sleeps. This
plan turns that into a loop that can run unattended without burning quota on nothing, nagging Rai, or
acting outside Haku's consent surfaces. A one-night trial ran 2026-12-04; its results are in
haku-state `log/2026-12-04.md` under `## Night shift`.

The per-run method (gates, queue format, verify rules) belongs in haku-state
`memory/procedures/night_shift.md`, like the daily run's `run.md`. This file covers the runtime,
the guardrails that must be enforced outside the model, and the open decisions.

## Why not one long `/goal` session

[`/goal`](https://code.claude.com/docs/en/goal) runs turns until a small model judges a condition
met. That evaluator sees only the transcript; it runs no tools. A condition like "Rai is happy" never
becomes provably true, so the loop ends only on usage limits, errors, or several idle turns. That is
the failure mode of the long parsimony runs (see <../../x/goals/README.md>). One long session also
accumulates context until compaction, so each step gets more expensive and drifts further from the brief.

So the open-ended goal stays at the **outer** loop, which is a scheduler plus a queue in git. Each unit
of work is a **bit** with its own checkable `done_when`, run by a fresh worker. `/goal` fits inside a bit
when `done_when` can be shown in output (for example, "validate passes and the item's status note is
dated today").

## Shape

```text
scheduled fire ──► gates ──► pick ≤3 bits ──► for each: claim → do (fresh worker) → verify → record
     (every 2h, 00:37–06:37 PT)                                                        │
                                                    push haku-state ◄──────────────────┘
08:52 daily run ──► reads memory/nightshift/digest/<SF-date>.md ──► ≤3 lines to Rai
```

- **Trigger.** A cloud scheduled task with `create_new_session_on_fire`, firing at 00:37, 02:37,
  04:37 and 06:37 PT (`CRON_TZ=America/Los_Angeles 37 0-6/2 * * *`; the cloud minimum interval is
  one hour). Each fire is a fresh session that does at most three bits and stops. Short sessions bound
  context and make every fire a checkpoint. The prompt is the entrypoint
  <../runtime/claude_web_env/night_shift.md>.
- **Queue.** haku-state `memory/nightshift/queue.yaml`. A bit links back to its surface item where one
  exists, so the item stays the single home of the fact. Bits are added by the daily run's delegation
  scan ("could an agent do this alone, tonight?"), by the weekly look-back, by Rai, and by the night
  shift itself (at most one follow-up per finished bit, so the queue can't grow by itself).
- **Pick.** Highest `value × p_success / cost` among `ready` bits within the night's tier. Soonest
  `act_by` breaks ties. Reality checks on stale high-value items (value ≥ 60, untouched for 30+ days)
  get a bonus, because a wrong item costs Rai attention every time they read it.
- **Do, then verify separately.** The worker gets a brief that holds only the bit, the rules and the
  return format. The orchestrator then checks the result against `done_when` and the house rules
  (second-person voice on `surface/`, no personal data sent to outside services, claims backed by
  observed evidence). Only the orchestrator writes to haku-state, so parallel workers never race on git.
- **Record.** Update the item's status note, add a `## Night shift` section to the day log, write a
  run manifest, set the bit's `result` and `value_check`, and push.

## Guardrails

### Action tiers

| Tier  | Allowed at night                 | Examples                                                                                                                                                                                    |
| ----- | -------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| T0    | Yes                              | haku-state content, scratch files, read-only `kubectl`, auto-approved read Actions, public web research with no personal data in queries                                                    |
| T1    | Yes, never merged                | Draft PRs to ducktape and haku-state code; files under project files                                                                                                                        |
| T2    | **No.** Prepared for the morning | Any agentplane Action that needs approval. An approval request at 3am is a notification, so the night shift writes it up as "ready to approve" and the daily run files it once Rai is awake |
| Never | —                                | Messaging any person, push notifications, purchases, deletes, calendar writes, edits to `SOUL.md` or `playbook.md`                                                                          |

**Enforce tiers by the perimeter, not by trust** (<../docs/security.md> doctrine). Create the scheduled
task with `connectors: ["Agentplane staging"]` so the fired sessions never hold the project's direct
Gmail, Calendar, Drive and Grocy connectors (those bypass agentplane approval; see the orientation
note's open question). `kubectl` runs as `haku`, whose RBAC is already the boundary. The only rules the
model has to keep by itself are about haku-state content and work quality, and the morning digest is
where Rai would notice a lapse.

### Budget: spend what would expire

aiquota (haku-state `sources/aiquota.md`) serves each weekly window's `used_percent`, `reset_seconds`
and `window_seconds`. The projection at reset is linear, as in aiquota's own
[`compute_pace`](../../aiquota/pace.py): `used ÷ elapsed fraction`. The gate at each fire:

- **Claude window resets within 12 hours:** spend up to 95% used. Whatever is left over would be lost.
- **Otherwise:** spend only the projected surplus, `100 − projected_at_reset − 10`, divided by the
  nights left before reset, so Rai's own daytime use is never short.
- Per bit: S/M/L caps of 30/60/120 tool calls and 45 minutes. A bit that overruns stops, records what
  it has, and is marked `blocked` with the reason.
- Per night: stop at 07:30 PT; after two bits in a row whose verify says "no material change"
  (diminishing returns); or after two failures.

On 2026-12-04 the Codex weekly windows were 12–15% used with a reset on Dec 10. That is a second pool
of surplus, suited to repo-maintenance bits (<../../x/goals/README.md>).

This also answers a specific pull. Rai named use-it-or-lose-it quota windows as something that keeps
them up (haku-state `memory/operator-model/operator.md`, "Rai in brief"). If the night shift reliably
spends that remainder, the reason to stay up goes away. That holds only if Rai can see it happened, so
the digest says in one line what the expiring quota went to.

### No nagging

- Night output lands only in haku-state. No push notifications, no new Now cards, no `Daily ask:` lines.
- A new surface item needs value ≥ 60 and a passed verify. Otherwise the night shift updates existing items.
- The digest has at most 5 bullets, results first, one link each. "Nothing needs you" is a valid digest.
  The daily run relays at most 3 lines of it, and nothing on a hard day (playbook § 7).
- No work tallies, no streaks, and no collating Rai's own wins ("the noticing must be Rai's").

### Stopping and learning

Each finished bit records the verifier's `value_check`. Within 3 days, the daily run sets `used: true`
if Rai acted on it (responded, changed the item's status, or opened the linked file). The weekly
look-back reads hit rates by bit kind and adjusts values. **Kill criterion:** after two weeks, if fewer
than 1 in 5 bits led to something Rai used, cut the night shift down to reality checks only, or pause it
with `memory/nightshift/PAUSED`.

## Open decisions (Rai)

- **Turn it on?** It draws on the weekly quota, but only on the surplus the gate allows.
- **Fresh sessions with one connector (recommended) or project threads.** Threads can post in the chat,
  but they carry every project connector, so tier enforcement would go back to relying on the model.
- **T2 at night ever?** For example, filing Gmail drafts silently if agentplane can approve without
  notifying. Off until the approval path can be made quiet.
