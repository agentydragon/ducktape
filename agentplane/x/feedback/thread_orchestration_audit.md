# Who followed the PR? Staging orchestration, 20–23 December 2026

**Both confirmed Thread cases lacked a watch at failure time.** In the two clearest
authored reminders, the owning Session subscribed only after the operator asked.
The operator's Thread message reached the model. Both agents then subscribed, and
one handled the next failure on the same PR without a second reminder. The agents
had a generic pointer to GitHub help. Neither sampled launch told them to follow
every PR. We can't use these cases to judge the stronger instruction added on the 23rd.

This is a case review of [orchestration feedback](orchestration_feedback.md), not
an estimate of the fraction of PRs that needed help. Times below are UTC, to the
second. Hex IDs are prefixes in their respective stores. **Input** means an item
in a retained sampler request recipe, identified by provider attempt (intent ID).
A recipe alone doesn't prove a successful response. Where possible I paired it
with a later model tool call, a Thread reply or a change on GitHub.

## Which prompts were in use?

- On Dec 20, `546d9d008` staged the service (11:34:46) and `8edfd8ccb` added
  App access (17:03:41). The first retained authored Thread, `0c8cd67c`, dates
  to **20:34:27**, with human input at **20:34:31**. This is the first demonstrated
  use, not the instant the first Pod became ready. It precedes the preset repair
  (`0ece4a7de`, 20:47:14). I used first use through **Dec 23 21:30:00** (start of
  the investigation, exclusive) for enrollment and followed known PRs to resolution.
- The Dec 21 changes `2988fa28e` and `7e32ba897` revised platform and Thread
  guidance. Both the longer developer item in Session `04f4ad95` (15,305 bytes
  serialized) and the shorter one in `09fca63f` (11,281) pointed at
  `notifications/github.md` and included Ducktape PR guidance. Neither contained
  `subscribe` or the later “For every PR” rule. The launch inputs were automated
  user-role notices. Thread bodies arrived through tools.
- On Dec 23, `9435de9e9` (#27452, 11:18:25) added “For every PR you open or take
  over, immediately follow” the [GitHub guide](../../subscriptions/docs/agents/github.md).
  The prompt changed through configuration: staging App ReplicaSet `app-dc6575df5`
  appeared at 11:20:04 still using image revision `dda3b25`. The sampler had
  `dda3b25` and then `7258e0a` (new ReplicaSet 11:41:59). A later App ReplicaSet
  (`696bb8f87f`, 19:21:08) used `c04e2a7`. Threads still used `dda3b25` at the
  19:36:51 ReplicaSet. These are rollout markers, not per-request attestations.
  The earlier ReplicaSets have aged out.
- The Dec 22 08:13 launch of `9317f297` (input `33bf4095`, turn `5673b1c9`)
  lacks the rule. The Dec 23 21:29 launch of `ea181b53` (input `2850db0e`,
  turn `67ec1508`) has it in the developer role. Don't date a Session's
  [standing instructions](../../sampler/SPEC.md) by its last turn.

## Two failures before any watch

### [#26957](https://github.com/agentydragon/ducktape/pull/26957), Dec 21

Thread `d3139906-018f-4442-8c43-b98c1952463e`, Session
`04f4ad95-5b29-4ece-a130-452c73b069ba`, launch input `d1e7b34d`.

1. Opened 00:15:53. Head `f9ac7fe91b` failed BuildBuddy at 00:22:41
   (status `62131862490`) and job `156445509626` at 00:22:46.
2. Position 26 (`bfae9c67`), 01:22:12: “did you subscribe to notifications
   on all the prs you opened?” Thread change 26 arrived at inbox cursor 10 at
   01:22:18; dispatch `a2497631` followed at 01:22:20. Input `cfe48ddf`
   contains the question. At 01:22:57 the agent answered “I checked CI manually
   and missed setting up PR notifications.” Guide output in `6711d32a`
   includes subscription instructions.
3. The first of five watches, `7ca68a53` for #26957, was created at 01:23:06
   and accepted (cursor 11, 01:23:08; ID in `1a721ac8`). Position 28 reports
   four PRs still open. A watch did not settle what to do about the existing red
   check. At 01:25:53 position 29 (`f429fc79`) says “well, rerun the ci.”
   Dispatch `ef36e619`, input `4448dd53`. The agent reported a rerun at 01:27:20.
4. [Run 50699686040](https://github.com/agentydragon/ducktape/actions/runs/50699686040)
   passed on attempt 2 at 01:28:47 on the same SHA. Check observation `1357644`
   reached cursor 29 at 01:28:48. Merged 01:28:50; watch cancelled 01:29:43.

**High confidence:** manual monitoring left a gap. There was no subscription
through which to deliver the first failure. Retry success is compatible with a
transient failure; it doesn't identify the cause of the test failure or show
that the agent would never have retried unaided.

### [#27196](https://github.com/agentydragon/ducktape/pull/27196), Dec 21–22

Thread `5e0aa955-0868-4f68-8a53-942a117d20ba`, Session
`09fca63f-3364-4421-905d-ac8f09e4fae8`, launch input `2d450654`.

1. Opened Dec 21 22:11:46. BuildBuddy reported `afd622c565` red at 23:59:13
   and `f9590a3be6` red Dec 22 00:03:58 (status `62228013711`).
   [Run 50930605356](https://github.com/agentydragon/ducktape/actions/runs/50930605356)
   eventually showed **cancelled**. Checking only workflow conclusions loses
   the failure the operator saw.
2. At 00:09:02, position 75 (`9b3b5798`): “Some checks did not pass. Whenever
   you open a PR, subscribe to it with agentplane cli”. Thread cursor 33 at
   00:09:05, dispatch `e9a076fc` at 00:09:07, input `17f91d34`. At 00:09:18:
   “I missed the GitHub checks after my targeted tests passed.” Guide output
   `1b36df8c` includes subscription guidance. First GitHub watch `c576e9cf` at
   00:09:30, decision at cursor 34 (00:09:34); input `cdb11df1` contains the ID.
3. **Control within the same PR.** After the manifest fix, `7a86b02502` failed
   BuildBuddy at 00:25:26 (status `62229459142`); observation `1377150`
   arrived in the Session at cursor 49 within that second. Position 78 at
   00:25:45 already names `test_gateway_budget`. Job `157229568005` failed
   00:28:21. Observation `1377243` reached cursor 50 at 00:28:23 and appears
   in input `94f1b6a5` (turn `05eff770`). The same turn had already seen
   the test name (`5d34d09e`). The agent changed the test assumption,
   pushed `9d57d7918` (run `50935759812` at 00:29:42) and edited position 78
   at 00:30:30. Passed 00:49:47, merged 00:49:50. Watch cancelled 04:08:13.

**High confidence:** missed setup, then working delivery and follow-up. The
second failure reached the right inbox; polling could also have alerted the
agent. The later job notification cannot explain the earlier investigation.
Both this watch and #26957's were accepted and lasted through merge.

## Session inputs and counterexamples

These are separate Dispatcher commands, not copies of the authored reminders.
Their wording and context suggest operator input. User role alone doesn't
identify a human, especially for worker tasks.

- **Stack, Dec 21.** Session `13f7f37d-a2c8-4d22-b28b-673fec98d53c`,
  command `a3f9367b` 22:21:31, input `f200e938`: “some are red, subscribe to
  them”. Launch `06327b84` had the generic developer pointer. The agent got
  guide output (`e5ce5d71`) and six accepted watches at 22:21:59–22:22:02.
  Five had earlier BuildBuddy failures: #27169 `da8d66ae22` 22:03:53,
  #27172 `596d01f291` 22:04:09, #27192 `99b972ee33` 22:06:02,
  #27197 `51e98cc60d` 22:17:58 and #27198 `d888aa13bb` 22:21:09.
  #27199 opened at 22:17:59. All six merged by midnight. **High confidence**
  in late subscriptions; these failures needn't all have been current at the
  reminder. Stack membership and watching don't establish authorship of every fix.
- **Already investigating.** Session `cd450efb-805c-4235-825f-120b91e96030`
  (launch `0be411f7`) received “Monitor the prs” and “Handle CI failures”
  at 23:58:37/43. Watches followed at 23:58:55–58 for #27175, #27174,
  #27160, #27176 and #27177. #27160 opened at 21:19:52. Head `08b9feece2`
  failed 23:47:51; job `157210760004` at 23:47:55. The job ID was already
  in input `a815f8af` of the preceding turn `61ab3c70`. Input `52f2284f`
  has watch `bafc1c35`. Head `895caf93c` passed at 00:08:18.
  **High confidence** the agent lacked the watch. Weak evidence that the
  reminder caused diagnosis. Both command IDs start `221fffd7`; use timestamps.
- **Duplicate.** “subscribe to the pr” (Session `dd0a8888`, command `08d065bb`,
  Dec 21 08:07:32) preceded #26986 watch `10ba1f65` at 08:08:06. That Session
  already had accepted watch `d86ff13e` from 05:19:43. Both lasted until
  Dec 22 01:59:32. Head `1631f1e95` passed at 08:01:03. **High confidence**
  in overlap; filters may differ. Don't count every reminder as a missed failure.

## A Session before and after explicit task guidance

Thread `3833aad5-704d-48c5-b7cc-552e6c999d6f`, Session
`9317f297-89ac-4da4-85c6-1711964914fe`. Position 165 (`4cc8aa7c`)
describes the general problem. Position 209 (`cd407ff4`) asks for this review.

- **Dec 22 10:04:03**, position 41 (`6d922b87`): “whenever you own a pr,
  subscribe to it”. The agent fetched the guide at 10:04:26 and subscribed to
  #27267, #27266 and #27282 at 10:04:46–47. Position 40 had just assigned it
  #27266 (opened 07:30:58, `580d484e64` red 07:40:13). #27282 had already
  merged at 10:03:10. #27266 was a takeover; #27282 was already closed.
  #27266 failed again on `4cbe77b3d` at 10:20:44 while watch `791e0de1`
  was active. `3adb77abc` passed at 10:28:03.
- **Dec 23**, the Session subscribed within a second of opening #27446
  (10:35:05, `c31618bc`), #27447 (10:35:40, `60d388a1`) and #27452
  (10:54:50, `c2b3a1b7`). #27447's first head `3de3e24a74` failed
  BuildBuddy 10:46:21 and job `158509875653` at 10:46:26. Check observation
  `1397177` arrived at cursor 1371 at 10:46:29. History cursor `1151763`
  confirms notice `b9d4064d` through 1371 at 10:46:32. At `1152132`
  the executor returned failure data. **Independent investigation preceded
  delivery:** the agent was already reading the mypy failure at 10:43:54
  (`1142675`) and retesting at 10:44:18. It pushed at 10:47:25
  (`1154956`); `48bc9e06a` passed at 10:54:05. Strong evidence of
  follow-up without prompting; no basis to credit the watch alone.
- **Existing feedback.** Position 176 (“i've sent some comments on the pr”)
  and 179–180 question coverage of older comments. #27446's four inline
  comments (`5031325403` through `5031348447`, 10:45:15–10:47:19) all
  **postdate** its watch. The review-comment webhook reached cursor 1372
  at 10:47:22; the agent read that entry at 10:47:28. This example doesn't
  demonstrate lost pre-watch comments. The agent reported incorporating
  feedback into #27447 at position 178. A new subscription still needs a
  direct read of existing comments, inline threads and reviews.
- **11:09:12**, position 186 (`0523540e`): “check ci on your open pr's”.
  #27447 `5fe843704` had passed at 11:05:37 and #27452 `a95e403f9`
  was running (passed 11:12:01). Both watches were active; neither needed
  repair. The agent confirmed at position 188. It cancelled after merge at
  11:18:56 (#27452) and 18:59:46 (#27447).
- **21:08:15**, “the pr seems red” (199, `f051e0d4`) didn't identify one.
  At 21:13:39 position 204 (`168a8954`) explicitly assigned #27443. Opened
  10:11:27, `a6ccccdc96` red 10:15:48, job `158493833719` failed
  10:24:47. The agent subscribed at 21:14:06 (`94ee2a45`), fixed the
  manifest and pushed `a6de99fa2` (run `51440054143` at 21:16:36).
  Passed 21:32:13, merged 21:32:17, cancelled 21:32:57. Original owner
  unknown; don't attribute the preceding delay to this Session.

## Worker instructions and approvals

Position 193 (`a06a98e5`) raises two different risks: instructions missing
from the developer role and task constraints put there too permanently.
I found the first. **I couldn't verify an unsuccessful human override.**
The [composer](../../session_instructions/README.md) preserves platform
guidance; it doesn't guarantee that a new Session inherits its parent's preset.

Of 17 `sessions/create` Actions by public-coder Identities in the window,
four failed and 13 succeeded (six central sampler, seven Codex).

- Dec 22 20:58, three successful central launches omitted additional
  instructions. Sample `6163ca03` (Action `11fa40e1`, turn `b9d33b12`,
  input `cfc3bf87`) had the developer GitHub guide pointer but no
  “Standalone public” section. Two 22:01 launches instead supplied 188
  characters. Sample `19e312ec` (`fda04c4b`, `0335b232`, `11b05f48`)
  has the section marker and generic pointer. Neither developer item contains
  `subscribe`. Both had separate user input. A section marker doesn't prove
  that the complete preset was copied.
- Dec 23, the parent tried `65a8953d-09f7-41a1-bee3-4e6527ce4edb` at
  10:09:24, 10:09:50 and 10:10:04 (`5598e2d7`, `9f690426`, `50dc6a92`).
  Auto-approved `caller_identity` attempts all returned backend refusal;
  intervening lookups returned not found. Changing effort and harness didn't
  help. The approved `action_service` create (`bc5ac78a`, 10:11:39) succeeded
  on the same ID. This isolates the execution profile as a likely factor;
  [error mapping](../../action_service/internal/serviceexec/result.go) hides the
  specific reason. Approval wasn't Dispatcher authority.
- That create supplied no extra instructions. `submit_input` `4f7a6a3d`
  at 10:12:14 delivered the task in the **user** role (turn `e756ca70`,
  input `d57c4dbd`). The developer pointer survived; Ducktape instructions
  didn't. The task said “Do not open a PR” and specified inbox handoff.
  The parent owned #27447. This launch lost guidance, but a missing worker
  watch would have been the wrong diagnosis.
- The five Codex requests at 11:15:56–11:16:12 had 4,846 characters of
  additional instructions without the GitHub guide path. The two at
  11:45:04–05 had 4,701 with it. All 22 retained input commands for those
  seven targets were notices. A work assignment can also arrive in mail.
  [Codex standing instructions](../../env/runtime/docs/session_protocol.md#standing-instructions-across-a-resume)
  make misplacement consequential. The Langfuse check below recovers evidence
  of the PR instruction change, but no failed override.
- In the group associated with `d8a517aa`, five workers (`6163ca03`,
  `07fbff66`, `ed436742`, `19e312ec`, `185963f0`) received **53**
  successful, human-approved `submit_input` Actions (11 + 10 + 14 + 9 + 9)
  from Dec 22 20:59 through Dec 23 10:03, including first assignments.
  Eleven to `d8a517aa` were auto-approved. This verifies approval friction
  on a particular path, not every message. For routine follow-ups teach
  [inbox mail](../../subscriptions/docs/agents/messages.md) alongside delegation.
  Keep verified Identity separate from the claimed reply address. Don't
  silently convert agent mail into trusted operator input.

## Were agents throwing away the guide?

Position 184 reports repeated reads “effectively into /dev/null”. At 221
the operator asked to include Sessions outside authored Threads. **No
confirmed discard** in the expanded search. The strongest apparent example
actually passed the guide's opening, body and ending to the model. We did
find deliberate filtering, repeated reads, delayed results and one failed
command.

### Counting executions

I screened all 43 History summaries whose first-to-last event interval
overlapped the window, including older Sessions and all harnesses. Only
35 had Dispatcher commands in the interval. I counted a Session as connected
if it had a retained authored Thread subscription. This describes the
Session, not the origin of each turn.

| Source                     | Sessions with calls | Calls | Distinct Session/path pairs | Calls after the first for that pair |
| -------------------------- | ------------------: | ----: | --------------------------: | ----------------------------------: |
| Central sampler, connected |                  11 |    69 |                          33 |                                  36 |
| Central sampler, other     |                  10 |    40 |                          31 |                                   9 |
| Native History, other      |                   3 |     5 |                           3 |                                   2 |

These **114 calls** are a reconstruction by turn, not an OS process log.
They supersede the earlier count of 112 text matches. To reproduce:

1. Select overlapping `thread_history_summary` rows. Assemble History
   `thread_payload_chunk` arguments and outputs by Session, owner cursor,
   owner ID and chunk order. Join item state for the turn ID. Search for
   `guide` as well as `agentplane guide`, with or without a path.
2. For the 28 Sessions represented in the sampler, check the resolved shell
   commands in `sampler_intent` executor `process/start` arguments, including
   those inside JS wrappers. Link the nested execution to the cell and
   starting tool dispatch. Match call IDs against History and sampler
   requests. Count the launch once even when the arguments repeat the
   source, the output recurs in later requests or the tool yields. Count
   two different commands in one cell separately. Exclude patches, quoted
   instructions and searches. No confirmed bare invocation remained.
3. Bound by sampler command admission or native turn UUID timestamp, using
   the same cutoff as above. A turn that crossed a boundary can misclassify
   a call. Older unlinked rows, aliases, indirect scripts, missing History
   and tools outside the harness can escape this method. Native commands
   have weaker execution evidence than sampler process starts.

### What reached the model?

The 109 sampler calls include 73 with a visible filter (44 `head`, 13
`sed`, 13 `rg` and three `tail`). A filter can pass the whole document.
I compared **post-filter** tool output to output items with the same call
ID at the tips of retained request contexts. I split the command result
outside `[a-zA-Z0-9 /_:.-]` and tested runs of at least 16 characters for
inclusion, without exporting their contents. This tolerates quoting changes
but doesn't check order, short text or how much the agent used.

- **96 matches** (59 connected, 37 other): every tested fragment appeared,
  including the diagnostic from one failed execution. Session `dd0a8888`,
  History cursor 2280143, input `6bfea0d3`: exit 3, just 60 characters from
  the command, both tested fragments in 284 characters of tool output.
  A failed call is different from dropping a successful result.
- **13 unresolved** (10 connected, three other). Two lacked a usable
  fragment comparison. Eleven lacked a matching output at a request tip.
  Ten of those launches shared nine short “Script running” receipts. For
  example, in `cd450efb` cursor 225500 had 134 characters for two commands;
  cursor 226010 had 16,302 including “Follow GitHub activity”. A later
  output is evidence against immediate loss, but proximity doesn't prove
  an exact continuation link.
- **Position 214, the disputed heading.** Non-Thread Session `6163ca03`,
  turn `6eade9e4` (Dec 22 21:14:57), cursor 38486, executor `06458813`,
  input `896a75fb`. Another command redirected stderr. My SQL extracted a
  heading marker. The shell didn't select only the heading. All 166 tested
  fragments of 7,866 characters reached the 8,098-character output item,
  including “Thread edits and inbox cursors”, “Acknowledge only handled
  entries” and text from the last line.
- **Repetition.** Non-Thread `dd0a8888` read the GitHub guide three times
  in scope, all with `head`. Inputs `e05eea4b`, `99632b8c` and `d695a1bf`
  contain guidance. Connected `d8a517aa` read the delegation guide eight
  times, including different line selections. Repetition doesn't establish
  ritual compliance. Neither the egress prerequisite nor the later PR
  rule requires a full guide read before every API call.

### Langfuse: why the first lookup missed the workers

I initially looked up seven native IDs by Session field and the App's
metadata key. That missed all seven. In `langfuse.events_full`, Dec 23
11:15–12:10, 739 rows matched six known central Session IDs through
LiteLLM metadata and `session_id` (control: `9317f297`, trace
`5caf8b7408d057829facc26493579bc0`). Their output fields were empty.
Another 691 rows had nonempty outputs but **blank Session IDs** and Pod
and Identity metadata without the verified Session key.

Searching those inputs for the seven target ID prefixes grouped all 691
rows. These are request occurrences, not 691 distinct calls. This is a
content-based attribution; a reference to a sibling could mislead it.
Cross-check against launch times, History turns and independent command
and output markers:

- The five earlier groups had the generic GitHub path but no “For every
  PR you open” match. All rows for the two later workers had it. At
  11:46:02 `4ca2dc35` and `c9be7b3a` each requested the inbox guide
  (traces `c1e26b6ffeb5fe3347b1f8f8e7e33f9d` and
  `9960d3ba130ea2079661f8231b58d860`). History cursors 65 and 75 have
  body and ending markers. So do 104 of 105 and 98 of 99 inputs respectively.
- The other three native calls were `c1f2f15c` reading Kubernetes guidance
  with `head` (cursors 54818, 149119, 182437). Output matches with call IDs
  at Dec 21 02:16:23 and 21:20:18 and Dec 22 01:43:44 correspond to
  traces `86124b17`, `64930b28` and `05256927`. Subsequent inputs contain
  the heading. Completeness is unknown.

These observations support targeted follow-up. They don't establish a
complete restorable context: Session attribution varies, outputs can be
missing, and successive inputs can repeat or omit earlier items. Check the
specific turn and harness before attempting the optional interview below.

## Reproducing the investigation

Use authorized staging reads. The caller's Dispatcher list exposed four
Sessions; the wider counts below required operator-approved replica reads.
Don't export conversations. Start with counts, then select short matching
fragments, roles and IDs.

1. In `threads.revision` select `NOT by_agent` by `recorded_at`, preserving
   `change_no`, position and revision. Ten Threads had **311 human revisions**
   (one edit) before cutoff. Screen for CI, red/failed checks, PRs, subscriptions,
   guides, presets and override language. Read surrounding positions, including
   agent edits, for the matches. Exclude overlap checks (e.g. position 99) and
   general process suggestions from failure counts.
2. In Dispatcher `dispatch` select `operation_value=1`, `sandbox_name LIKE
'public-coder%'` in the same window. Of 4,364 inputs in 27 Sessions,
   4,045 contained `Agentplane inbox notice:`. Search the remaining 319
   for the same topics. Searching encoded commands can miss variants or
   exclude quoted notices. Compare with `sessions/submit_input` Actions;
   don't label all residual commands human.
3. Join `mailbox_subscription` by Session and provider, decoding repository
   and PR from `source_spec`. Check acceptance, cancellation and delivery
   timestamps. Join `mailbox_delivery.subscription_ids` to the watch ID as
   text. Follow source keys, cursors, notice coverage, dispatch and History
   separately. The sampled reminder dispatches had delivery attempts but
   no recorded wake request. A notice can reach a running Session. We
   couldn't establish a cold wake or the upstream trigger of every observation.
4. For central Sessions join `sampler_session` through model steps, provider
   attempts and request recipes. Order by request position. Check prefix,
   last context item and suffix content on first available recipes. For
   selected turns search tool outputs for IDs and reminder fragments; follow
   the context parent for the adjacent call. Compare with History confirmations,
   executor results and replies. See [request restoration](../../sampler/cmd/interview/README.md).
   This samples retained items; it doesn't replay full provider HTTP traffic.
5. Compare Git history through `79038268c`, staging ReplicaSet timestamps
   and images, launch requests and delivered items. On GitHub join PRs,
   branch runs, attempt jobs, check runs **and commit statuses** by head SHA.
   Check for retries and superseding pushes. Shared branches and bot accounts
   alone don't identify the owner.

### Optional follow-up: ask about a puzzling action

At position 215 the operator approved an optional post-hoc interview for
future investigations. I didn't run one here. Fork the first inference
request after the action and its result. For a self-contained Responses
request, restore the historical [request recipe](../../sampler/internal/providerrequest/content.go)
and append one user item:

```python
interview = {
    **original,
    "input": [
        *original["input"],
        {
            "role": "user",
            "content": (
                "This is a post-hoc interview. Pause the task and answer briefly without tools. "
                "What effect did you intend the last command to have? "
                "Which instructions or observations informed it?"
            ),
        },
    ],
}
```

API-equivalent JSON is sufficient. Preserve the model, instructions, tool
definitions, settings and ordered native items, including opaque continuation
items. A transcript pasted into a new message changes the context. If the
original relied on provider state, verify that state is available to the
isolated continuation before proceeding.

Send the fork once through the authorized inference route. Keep the live
Session untouched, never execute returned tool calls and collect only the
brief answer. Don't request or disclose private reasoning.
Treat the answer as a retrospective hypothesis. Check it against the
original request, response and tool results before drawing conclusions.

**Next check:** sample fresh launches that actually got #27452 and measure time
from opening to an accepted watch and first direct read. If agents still miss
setup, nudge the owning Session at creation. Check for an existing matching
watch first. A shared Identity or bot account isn't sufficient to subscribe
someone automatically. For workers, keep the preset separate from the
first task and test a real operator correction before changing role semantics.
