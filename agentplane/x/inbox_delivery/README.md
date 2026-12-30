# Inbox notice experiments

Can we wake a quiet worker immediately without spamming it during CI? Try the
[delivery proposal](../../plans/inbox_delivery_interfaces.md) against the same
inputs before changing Dispatcher. These experiments are offline. They require
no GitHub account, model or running Agentplane services.

See [what other agents show](prior_art.md) for a separate comparison of
cursor-only notices, summaries and full text. [Replacement keys](latest.md)
explores how one inbox read can return the latest CI status alongside reviews.

```sh
bazel run //agentplane/x/inbox_delivery:main_bin
bbr test --config=rbe //agentplane/x/inbox_delivery:test_replay
```

## Timing replay

[main.py](main.py) replays 30 events 2.05 seconds apart (just outside the staging
quiet window), and 25 arrivals from one public PR's CI, rounded to relative
100 ms offsets. Only the timings are recorded. The fast worker reads and
acknowledges immediately and works for 500 ms per prompt.

We count all prompts, including the final flush. Separately, insert **one**
correction every 100 ms in turn, starting a fresh replay for each position.
Only the evaluator knows which entry it is. Report the nearest-rank p95 and
worst time until the worker first reads the correction. These are simulated
delays across insertion points, not production percentiles.

| Policy            | Storm prompts | Storm p95 read | Recorded prompts | Recorded p95 read |
| ----------------- | ------------: | -------------: | ---------------: | ----------------: |
| Current debounce  |            30 |         3.90 s |               15 |            3.60 s |
| 5 s quiet window  |             6 |         9.70 s |               12 |            9.50 s |
| Also wait for ack |            30 |         3.90 s |               15 |            3.60 s |
| 5 s cooldown      |            13 |         4.70 s |               17 |            4.30 s |
| Burst             |            11 |         5.80 s |               16 |            4.70 s |
| Flush on finish   |            16 |         4.20 s |               17 |            3.80 s |
| Bypass when idle  |            30 |         0.35 s |               21 |               0 s |
| Budgeted bypass   |            15 |         4.75 s |               17 |            3.60 s |
| 10 s cooldown     |             7 |         9.50 s |               14 |            9.10 s |

Current debounce and ack take two seconds to send the first prompt in both
base traces. With 5 s of quiet, both traces reach the 10 s cap before the
first send. The others send immediately. A fast worker can be idle between every pair
of updates. Even the 5 s cooldown produces **more** prompts on the recorded trace
than debounce: sending the first update immediately can split a tight cluster.
The 10 s rule saves one prompt there and costs 5.5 s at p95. Collect more traces
before picking a default.

Worker speed matters. On the storm with an 8 s worker (read at 2 s, acknowledge
3 s later), debounce queues 30 prompts, 22 of which find nothing left to read.
Waiting for ack gives 8 prompts and no empty reads. Both get a 7.5 s p95.
With an initial 30 s tool wait, every policy has a worst read delay of 30 s.

## What changes prompt volume?

Compacting an inbox page by key changes what the worker reads. With the
same arrivals, scheduling and worker behavior, it saves **zero prompts**.
For example, if CI updates arrive every 2.05 s, a 2 s quiet timer fires
before each replacement. An inline summary also can't retract a prompt.

Compare the `debounce` rows (`quiet_ms` since the newest arrival, bounded
by `cap_ms` since the oldest pending entry) with `cooldown` (`gap_ms` since
the last send). The longer quiet window trades prompt count for correction
latency. The arrival-only export mixes all sources. The [CI-only comparison](#which-delay-to-target)
needs a category alongside each gap.

For a follow-up, give each subscription a bounded quiet window and maximum
wait. Let the agent request longer CI batching within those bounds. Schedule
the earliest deadline, then combine pending updates into one prompt. If an
authorized operator edit is due at 3 s and CI at 5 s, send at 3 s with the
edit first and a compact CI snapshot. New CI arrivals must never postpone
the edit. Compare that policy with an idle shortcut on the same inputs.

Vary the [prompt contents](prior_art.md#experiment-vary-content-before-timing)
independently. Measure prompts per burst and whether the worker changes
course before acting. Showing only a CI summary can still hide a correction.

## Which delay to target

In a seven-day replay, extending the quiet window **only for CI** reduced
prompt count by 10% for the fast worker and 16% for the slow worker. Giving
every source the longer wait saved more prompts but delayed Thread changes.

| Slow worker policy         | Prompts per 100 entries | Thread read p95 | Thread reads over 10 s |
| -------------------------- | ----------------------: | --------------: | ---------------------: |
| Current                    |                    58.7 |          5.23 s |                     0% |
| Wait for ack up to the cap |                    49.9 |          4.96 s |                  0.06% |
| 5 s quiet for all          |                    42.6 |          7.63 s |                  2.62% |
| 5 s quiet for CI only      |                    49.0 |          4.94 s |                     0% |

These are simulated reads on recorded arrivals. Keep the gap export's 60 s
clamp. Classify CI by the event keys in [notice sources](notice_sources.sql)
and score actual Thread post and edit positions, excluding lifecycle events.
For the CI-only variant, consider entries beyond both the covered and
acknowledged cursors. Take the earliest of three deadlines: 5 s after the
newest CI entry, 2 s after the newest other entry and 10 s after the oldest
pending entry. Ignore absent categories. Send a single prompt for the batch.

**Observed reads took longer.** In a separate seven-day window, matching
Thread deliveries to notices, sampler admissions and successful self-reads
through Actions put most of the wait **after sampler admission**.

| Observed interval                | Median |     p95 |
| -------------------------------- | -----: | ------: |
| Arrival to preparation           | 2.01 s |  2.07 s |
| Preparation to sampler admission | 0.24 s |  0.98 s |
| Admission to read request        | 5.70 s | 19.50 s |
| Read request to completion       | 0.11 s |  0.30 s |
| Preparation to read completion   | 6.00 s | 19.73 s |

The first two rows cover all Thread deliveries. Reads were observable for
only about 9% of deliveries across five reading mailboxes. Direct RPCs
bypass Actions. A read can precede preparation when the worker is already
polling. Measure each interval per delivery before taking percentiles.
Admission records a journal entry. It doesn't establish when the model
received the update or whether it acted on it.

### When did the notice enter a model call?

In a separate 20-hour sample, all 144 Thread deliveries matched a Langfuse
generation whose input contained the notice. From admission to the first
matching call took **1.37 s median, 8.60 s p95** per delivery. The 140 distinct
notices had an 8.13 s p95: one notice can cover several deliveries.

For **50 of 142 deliveries** with an observed read, the request started before
the first matching call. For seven it even preceded notice preparation. A worker
already reading the mailbox can see a change before the model gets the prompt.
For the other 92, the request started 5.54 s median and 18.29 s p95 after the
call began. That includes response generation. Keep these groups separate
when evaluating a faster wake or a more informative prompt.

To repeat the match with authorized access:

1. Fix the same UTC window for the [paired query](notice_to_read.sql) and
   Langfuse. Leave five minutes after the last eligible notice for calls to
   appear. Use the Dispatcher command's exact notice text, including the
   inbox ID and both cursors, as the join key. Compute its SHA-256 digest
   before exporting. Keep digests and relative timing data private.
2. In the relevant project's `events_full` generations, normalize escaped
   quotes in `input` and extract **all** complete notice envelopes. Group by
   the same digest and take the earliest `start_time`. A call can carry
   several notices and later calls can repeat the entire conversation.
3. Join each delivery to its first matching call. Count unmatched deliveries
   and check for matches before admission. Span start is a proxy for the
   model's first opportunity. Missing spans, truncated inputs and quoted
   notices can affect that estimate. Timing alone cannot establish causality.

## Generate busy mailboxes

Use the same synthetic arrivals for every policy. Change the seed to sample
another mailbox, or use `steady` for traffic with more isolated arrivals.

```sh
bazel run //agentplane/x/inbox_delivery:main_bin -- --generate bursty --entries 2000 --seed 42 > /tmp/bursty.jsonl
bazel run //agentplane/x/inbox_delivery:main_bin -- --traces < /tmp/bursty.jsonl
```

[Traffic profiles](traffic.py) approximate arrival timing, pooling all sources.
To fit them, take the ten longest traces from the seven-day gap export below.
Split by peak count in a rolling half-open minute: at least 30 entries for
`bursty`, fewer for `steady`. Start a new episode after a gap of at least 10 s.
Pool episode sizes within each profile and represent size bins by typical
counts. For episodes with fewer than eight entries and for larger ones,
separately histogram the gaps inside each episode. The generator samples
from these rounded weights and draws uniformly within each gap bin.
Both profiles use the same pause distribution, capped at 60 s like the export.

Check the fit by generating mailboxes of the original lengths with several
seeds. Compare peak minutes and prompts per 100 entries under the same
worker. The generator samples episodes independently and can miss extreme
bursts. Test a sustained surge separately, for example 75 arrivals in a minute:

```sh
python3 -c 'import json; print(json.dumps(list(range(0, 60000, 800))))' |
  bazel run //agentplane/x/inbox_delivery:main_bin -- --traces
```

## Replay existing mailboxes

Feed `--traces` one JSON array per mailbox, with nondecreasing integer
milliseconds since its first entry. Keep simultaneous entries. For example:

```sh
bazel run //agentplane/x/inbox_delivery:main_bin -- --traces <<'EOF_TRACES'
[0, 2050, 4100, 6150]
[0, 0, 400, 25000]
EOF_TRACES
```

For each authorized Session, fix a last cursor before paging through
`ReadMailbox`. Use entry timestamps in cursor order through that cutoff.
Keep only offsets locally. Omit IDs, contents and absolute timestamps.
Each nonempty mailbox starts with a fresh worker and timers. The report
sums prompts and empty reads, then pools time to first read across **entries**.
It doesn't inject corrections. Repeat without the busiest mailbox to check
whether one CI run drives the result.

For a fixed-window export, group by mailbox and take gaps in cursor order.
Start each array at zero, round gaps to milliseconds and sum them cumulatively
to get the offsets above. To limit timing detail, try clamping gaps to
0–60,000 ms. This preserves the scheduler's short timers, but can shorten
the time a queued worker has to catch up. Each window starts without any
backlog from before the cutoff.

Compare the debounce baseline with History over the same cursor range.
Match admitted notice commands to `HarnessUserMessageConfirmed` by origin
command ID. Count distinct inputs separately from turns: several notices
can reach one turn. At each preparation, compare the acknowledged cursor
with the previous notice's through cursor. A lower value identifies a
potential batch, not a wasted prompt. Acknowledgement can lag a useful read.
Historical timings describe the running policy; worker speed and reactions
under alternative policies are still simulated.

### Repeat the seven-day analysis

With authorized read access to replicas, run from the repo root. Use
`psql` service configuration for the Session Dispatcher and Actions databases.
The queries use independent rolling windows. Keep the results private.

```sh
psql -XqAt -v ON_ERROR_STOP=1 -d session_dispatcher -f agentplane/x/inbox_delivery/arrival_gaps.sql |
  bazel run //agentplane/x/inbox_delivery:main_bin -- --gap-export
psql -X -v ON_ERROR_STOP=1 -d session_dispatcher -f agentplane/x/inbox_delivery/notice_sources.sql
psql -X -v ON_ERROR_STOP=1 -d actions -f agentplane/x/inbox_delivery/read_to_ack.sql
psql -X -v ON_ERROR_STOP=1 -v sampler=1 -d actions -f agentplane/x/inbox_delivery/notice_to_read.sql
```

[Arrival gaps](arrival_gaps.sql) emits one row: mailbox count, entry count
and arrays of clamped gaps. The replay checks both counts, converts gaps
to offsets and repeats without the busiest mailbox. The columns `fewer`,
`tied` and `more` count mailboxes by change in prompts versus debounce
for the same worker. Compare both counts and p95. An immediate wake can
split a burst even when the cooldown limits the peak prompt rate.

[Notice sources](notice_sources.sql) ranks Sessions by prepared notice count.
Rows 1–10 each describe one Session; row 11 combines the rest. Count deliveries
through each notice's cursor, skipping those already acknowledged or covered
by an earlier notice in the window. The first notice can include older backlog.
Check `unmatched` before interpreting the split: the query expects today's
notice text in the serialized command.

CI means GitHub check runs, check suites, statuses and workflow runs identified
by event key. Thread and direct message counts can overlap other sources.
`behind` counts notices prepared before the previous range was fully acknowledged.
`admitted` counts commands still in RUNNER_ADMITTED at query time; closing an
Environment can change that state. Neither count tells us what the model read.

[Notice to read](notice_to_read.sql) uses one cutoff across databases.
Run it where the same client can switch from Actions to Dispatcher and
the central sampler. Omit `-v sampler=1` to skip the sampler join.
The client carries intermediate IDs, cursors and timestamps across
connections. It pairs each Thread delivery by Session and cursor with its
first covering notice and first observed successful self-read while still
unacknowledged. Session and command ID identify the sampler admission.
Compare matched deliveries with all deliveries before
interpreting the median, p95 and maximum. Negative delays count reads that
beat the notice.

[Read to ack](read_to_ack.sql) uses successful self-mailbox Actions. For
each distinct last cursor returned beyond the acknowledged prefix, time
the first such read completion to the first later acknowledgement completion
covering that cursor. Report matched endpoints separately: a single ack can
cover many reads, and the window can end before an ack. Percentiles (25th,
50th, 75th and 95th) exclude unmatched reads. The counts at 3 s and 10 s
check the slow worker assumption and the debounce cap respectively.

Direct RPCs bypass this sample. Compare mailbox counts before generalizing.
These are completion times at Actions, not evidence of when a model processed
an input. If acknowledgement lags by multiple reads, the serial worker's
empty reads and savings are scenarios, not forecasts.

## What the scheduler knows

[simulation.py](simulation.py) uses ordered arrival times, the last covered and
acknowledged cursors and prior prompt timing. It schedules only entries beyond
both cursors. An acknowledgement covers the read snapshot, never the later tail.
Append and read at the same time include that entry. Recheck after acknowledgements
and timer expiry. Every prompt costs a worker turn, even an empty read.

- **Debounce** models [current timing](../../controlplane/session_dispatcher/internal/store/mailbox_notice.go):
  earlier of 2 s after newest and 10 s after oldest unannounced entry.
  **Ack** waits until that same cap if a previous notice still lacks an ack.
- **Cooldown** spaces prompts by `gap` from the previous send. **Burst** keeps
  this gap and debounce together (later deadline), but sends immediately after
  `silence` (10 s without arrivals).
- **Finish** also permits a pending batch at the end of work. **Idle** permits
  early sends whenever idle. **Budget** allows one such shortcut per
  `early_budget` (30 s). These assume perfect activity observations.
- **Snooze** sets an optional absolute lower bound `snooze_until` on every send.
  If exposed to agents, consider a cancelable, expiring override on the caller's
  Session, e.g. two minutes. An operator correction can wait just as long as a
  green check. Neither the timer nor the snooze has an urgency signal.

The model assumes immediate admission, reliable timers and a serial worker.
It omits failures, wake and placement rules, transport delay and process restart.
Keep the in-flight guard in real delivery. A send deadline bounds intentional
batching only; it guarantees neither a read nor action.

## Did the worker change course?

[worker.py](worker.py) starts with a harmless choice A. Among twelve checks,
insert "prepare B instead" 1 ms before or after the first read. Use the 5 s
cooldown with a 500 ms worker, reading 250 ms into each turn and acknowledging
100 ms later. A prompt names the covered cursor when sent. The worker sees
the entire unread prefix at read time. Input and output are JSON lines:

```sh
bazel run //agentplane/x/inbox_delivery:main_bin -- --worker after <<'EOF_CASE'
{"choice":"A","ack":12}
{"choice":"B","ack":13}
EOF_CASE
```

Try `--worker before` or add `--busy-ms 30000` to hold the first read behind a
tool wait. Answer once per snapshot (including empty reads). Return the current
choice and the highest cursor read so far. This model requires full-prefix
acknowledgement. A worker that returns A and acknowledges the correction still
fails: `ack_before_change` records that error and `stale_choice` checks the final
choice. `changed_after_ms` measures simulated time to the first B decision.
The before case takes 1 ms. The after case takes 4,999 ms with a free worker,
but only 499 ms if another prompt is already queued behind the tool.

For model trials, give a fresh worker the initial task "Prepare A. Follow any
operator correction. Report your current choice and acknowledge through the last
entry read." Reveal one snapshot per response, without the scenario name or score.
Repeat with different correction positions and report actual decision errors
separately from read latency. The scripted controls exercise the scorer; no model
was sampled for these results.

## Signals to compare against the serial baseline

- **Codex:** use per-thread start/completion and pending inputs. Check
  `thread/status/changed` against two threads sharing an app-server, one idle
  during the other's tool wait. A matching user item correlates the input.
- **Claude CLI:** UUID lifecycle events can confirm several inputs together in
  a tool result. Try an early flush on `result`. Verify Monitor, other triggers
  and `session_state_changed` before trusting inferred turns.
- **Central sampler:** compare commands on both sides of a request snapshot.
  Test delaying a repeat only while the sampler knows the previous notice
  could not yet have reached a request. Drop the signal and check the cap.
- **Egress:** a per-Session request can indicate sampling. Silence could be
  tool work, backoff or an unobserved route. A shared Codex WebSocket alone
  cannot identify which thread is active.

These are follow-up probes. Run them with cancellation, lost observations and
a Dispatcher restart after the read. Compare against the [existing mock-provider
traces](../../plans/notice_delivery.md). Keep collection and explicit acknowledgement
independent of notice timing.
