# Were two agents rereading the subscriptions guide unnecessarily?

The [original orchestration feedback report](https://github.com/agentydragon/ducktape/blob/297d62d460db85b5e701ab3a5689e2e6f4b741a4/agentplane/plans/orchestration_feedback.md#L26-L31)
raised the possibility that agents were running `agentplane guide` repeatedly and discarding
the output. We investigated two apparent repeats involving the subscriptions guide.

**We found no evidence of unnecessary rereading in these two cases.** Each agent searched
the guide for keywords, then requested the lines around a JSON example. Both searches had
omitted fields or punctuation needed to see the complete request. These cases don't justify
a rule discouraging repeat lookups.

## Session traces

We matched 16 guide commands to retained provider inputs in two Sessions. Six requested
the first 54–115 lines, four requested an unfiltered page and three searched for keywords.
Each keyword search was followed by a specific line range on the same page. None of the
searches targeted headings. The commands show what reached the model, not what it skimmed.

In order of delivery to the model:

- **A (nine calls):** Inbox handling, GitHub (first 100 lines), Kubernetes (first 55, then
  unfiltered), subscriptions (first 55). Later: Kubernetes again, Action lifecycle (first
  65), subscriptions filtered for `action` or `Action`, then subscriptions lines 11–24.
- **B (seven calls):** Session delegation (first 115), GitHub, inbox handling (first 54).
  Later: delegation filtered for `history/`, `read_turns` or `profile`, then lines 65–90.
  Finally: subscriptions filtered for `action` or `request` ignoring case, then lines 11–21.

## What the interviews explained

For each subscriptions pair we restored the first retained request after the line-range
result on the original GPT-6.3 Astra route. We appended one question naming the two commands
and asking why the agent made the second read and whether an instruction influenced it.
Both forks ran independently of the live Sessions. No returned tools ran.

- **A** said it wanted the complete subscription request before following a pending Action.
  The search output lacked both `sessionId` and `idempotencyKey`. The agent cited the
  [Action lifecycle guide](../../action_service/docs/agents/action_lifecycle.md), which
  directs agents to the subscription workflow for approval waits.
- **B** said it wanted to verify the JSON structure. Its search returned `idempotencyKey`
  but omitted `sessionId` and the enclosing braces. It cited the general direction to
  consult the subscriptions guide when following Actions.

The recorded outputs confirm those omissions. Neither agent identified an instruction to
read the page twice. Comparing only matching text fragments had obscured the missing lines.

## Did A still have the example?

A's first 55 lines included the entire later excerpt. We checked the saved sampler inputs
for the original result's content ID, its call ID and the verbatim text of lines 11–24.

| Request boundary             | Input items | Original result | Verbatim excerpt |
| ---------------------------- | ----------: | --------------- | ---------------- |
| After the first 55 lines     |          14 | Present         | Present          |
| Before the keyword search    |         346 | Absent          | Absent           |
| Before the line-range lookup |         354 | Absent          | Absent           |
| After the line-range lookup  |         357 | Absent          | Present          |

The lookup restored the exact example to the visible input. Opaque compaction items
prevent us from telling which details a summary may have preserved. For B, the keyword
search was the first recorded subscriptions lookup.

For another case, follow the [sampler interview procedure](../../sampler/cmd/interview/README.md#investigate-an-unexpected-action).
