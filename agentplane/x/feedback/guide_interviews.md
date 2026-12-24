# Were two agents rereading the subscriptions guide unnecessarily?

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

**A separate question is why A returned to the page at all.** Its earlier 55-line output
already contained the entire later excerpt, and both fields reached the model then. We
didn't establish whether the excerpt was still in context at the later lookup. B's keyword
search was its first recorded subscriptions lookup. The retrospective answers explain
the immediate expansion of each search; they don't establish a cause for every revisit.

For another case, follow the [sampler interview procedure](../../sampler/cmd/interview/README.md#investigate-an-unexpected-action).
