# AI subscription comparison

| Evidence                                                    | Question                                                                                 |
| ----------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| [October update](#october-update)                           | Which plans and benchmark results changed by October 31?                                 |
| [Weekly estimates](weekly_capacity_estimates_2026-10-31.md) | How much recorded usage could consume a weekly gauge, conditional on model and workload? |
| [August comparison](#august-comparison)                     | What constrained 5–10 coding agents?                                                     |
| [Proxy traffic](#proxy-traffic)                             | Which calls and cached tokens did Langfuse see?                                          |
| [Break-even](#break-even)                                   | How much of the claimed plan capacity would the workload have to use?                    |

## October update

Historical terms and [18 model rows](../../docs/artificial_analysis/cited_models_2026_10_31.csv)
as of 2026-10-31. [Artificial Analysis changed the suite](../../docs/artificial_analysis/README.md#methodology-breaks).
Scores and costs across index versions cannot establish a change in model quality or efficiency.

### OpenAI and Anthropic models

The table uses each model's highest listed reasoning setting (usually `max`) on
Artificial Analysis's Intelligence Index v5.0. Task cost is the API list-price cost
of one weighted benchmark run. It is not a subscription cost, a successful-task
cost, or a forecast for our repositories. The run's output volume is shown because
it materially affects the cost.

| Model / setting                                                                   | Index v5.0 | API cost / index task | API input / output per MTok | Output tokens in index run |
| --------------------------------------------------------------------------------- | ---------: | --------------------: | --------------------------: | -------------------------: |
| [Claude Opus 5.5 (max)](https://artificialanalysis.ai/models/claude-opus-5-5)     |         58 |                $10.04 |                    $4 / $20 |                       220M |
| [GPT-6 Astra (max)](https://artificialanalysis.ai/models/gpt-6-astra)             |         57 |                 $6.24 |                   $10 / $50 |                        54M |
| [GPT-6.1 Sol (max)](https://artificialanalysis.ai/models/gpt-6-1-sol)             |         55 |                 $1.27 |                    $2 / $10 |                        64M |
| [Claude Sonnet 5.5 (max)](https://artificialanalysis.ai/models/claude-sonnet-5-5) |         54 |                $10.02 |                    $2 / $10 |                       340M |
| [GPT-6.1 Terra (max)](https://artificialanalysis.ai/models/gpt-6-1-terra)         |         51 |                 $0.96 |                     $1 / $5 |                        99M |
| [Claude Fable 5.1 (max)](https://artificialanalysis.ai/models/claude-fable-5-1)   |         49 |                $12.99 |                   $10 / $50 |                       160M |
| [Claude Haiku 5.5 (max)](https://artificialanalysis.ai/models/claude-haiku-5-5)   |         36 |                 $0.41 |               $0.10 / $0.50 |                       300M |
| [GPT-6 Luna (max)](https://artificialanalysis.ai/models/gpt-6-luna)               |         28 |                 $0.15 |               $0.10 / $0.50 |                       110M |

On this index, GPT-6.1 Sol is 3 points below Opus 5.5 and costs about 7.9 times
less per benchmark run. Sol and Sonnet 5.5 are one point apart, while Sonnet's
measured run costs about 7.9 times as much. Those cost gaps partly reflect output
volume: Sonnet generated 340M output tokens and Opus 220M, versus Sol's 64M.
GPT-6.1 Terra is the lowest-cost model among the top ten scores in the v5
announcement, at $0.96 per run. These are benchmark workload results; subscription
allowances still need to be compared separately.

The v5 suite has nine evaluations: AA-Briefcase, AutomationBench-AA, GDP.pdf,
FrontierCode 2.0, Terminal-Bench 4.0, AA-Omniscience v1.1, HLE-Diamond, CritPt v2
hard subset, and Terminal-Bench-Science. It removed GDPval-AA v2.1, SciCode, and
AA-LCR v1.1. That is a material method change from v4.3.2.

### Other providers checked

| Provider | Current scored model                                                                   | Index v5.0 | API cost / index task | What changed for buying capacity                                                                                                                                                                                                                                                      |
| -------- | -------------------------------------------------------------------------------------- | ---------: | --------------------: | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Google   | [Gemini 4 Carbon (high)](https://artificialanalysis.ai/models/gemini-4-carbon)         |         59 |                 $7.76 | Highest score in the v5 snapshot, but currently restricted to selected cyber defenders and trusted partners. Google says general developer, business, and consumer access is still to come. AA's task cost uses $4/$20 per MTok; Google's announced introductory API price is $2/$10. |
| Google   | [Gemini 4 Argon (high)](https://artificialanalysis.ai/models/gemini-4-argon)           |         50 |                 $7.68 | New frontier model; keep its API score separate from the quota limits of Gemini subscriptions and CLI.                                                                                                                                                                                |
| Meta     | [Muse Wonder Full (max)](https://artificialanalysis.ai/models/muse-wonder-full)        |         50 |                     — | New subscription-only coding model; AA does not publish API task pricing for it. Muse Code Power is $50/month and Maximum is $200/month; both include Wonder Full.                                                                                                                    |
| Kimi     | [Kimi K3.1 Pro](https://artificialanalysis.ai/models/kimi-k3-1-pro)                    |         46 |                 $3.68 | New model across Kimi Code and other products. Kimi says full weights are scheduled for Nov 4, so it is not open-weight as of this refresh.                                                                                                                                           |
| xAI      | [Grok 4.7 (xhigh)](https://artificialanalysis.ai/models/grok-4-7)                      |         34 |                 $7.51 | New scored model; no subscription quota change found in this refresh.                                                                                                                                                                                                                 |
| Alibaba  | [Qwen3.8 Max (0902)](https://artificialanalysis.ai/models/qwen3-8-max)                 |         34 |                $10.02 | New scored model; no subscription quota change found in this refresh.                                                                                                                                                                                                                 |
| Z.ai     | [GLM-5.3 (max)](https://artificialanalysis.ai/models/glm-5-3)                          |         32 |                 $5.01 | v5 score replaces the old v4.3.2 comparison for current ranking purposes. It does not validate Z.ai's published coding-plan subsidy multiple.                                                                                                                                         |
| DeepSeek | [V4.1 Flash 1017 (max)](https://artificialanalysis.ai/models/deepseek-v4-1-flash-1017) |         32 |                 $0.60 | New open-weight model; among released weights it ties GLM-5.3 on v5 score at a much lower measured API task cost.                                                                                                                                                                     |
| MiniMax  | [M3.1-Flash](https://artificialanalysis.ai/models/minimax-m3-1-flash)                  |         29 |                 $0.49 | New open-weight model; no subscription quota change found in this refresh.                                                                                                                                                                                                            |
| Mistral  | [Large 4 (high)](https://artificialanalysis.ai/models/mistral-large-4)                 |         26 |                 $2.06 | New open-weight model; no subscription quota change found in this refresh.                                                                                                                                                                                                            |

These selected provider rows are not the whole leaderboard. Kimi K3.1 Pro's 46
currently leads models with weights announced but not yet released; among weights
already released, DeepSeek V4.1 Flash and GLM-5.3 lead at 32. Haiku 5.5 scores 36,
above either. Kimi's membership rollout and the new Meta plan are the material
subscription additions found in this pass; the other model releases do not by
themselves change the old plan-quota measurements.

### Subscription and product changes since the August analysis

- **Anthropic:** Max 20x is now called **Ultra**, still $200/month. Anthropic says
  Ultra provides 10x Pro usage per week and, for verified accounts, removes the
  five-hour limit. This supersedes the old claim that the plan's five-hour window
  absorbs the fleet. Max 5x remains $100/month. Ultra also includes $200 in monthly
  Claude Platform API credits ($100 for Max); these must be claimed, expire monthly,
  and do not increase interactive Claude or Claude Code limits. Haiku 5.5 added a
  $0.10/$0.50-per-MTok API model for high-volume work, and Anthropic halved Sonnet
  5.5 cache-read pricing, which it says lowers cost on most agentic work by about
  20%.
- **OpenAI:** Pro 500 is now available for $500/month with the highest included Pro
  usage and Ultrafast for Astra and Sol. Pro 100 and Pro 500 now include twice
  their previous Work/Codex allowance. OpenAI canceled the planned Pro 200
  reduction: all Pro 200 subscribers now have the higher allowance, with the lower
  allowance doubled to match as of Oct 29. Ultrafast remains Pro 500 only. Eligible
  Pro 100/200/500 subscriptions can separately claim $100/
  $200/$500 in monthly API credits. Those credits fund API calls and do not add
  ChatGPT or signed-in Codex usage. GPT-6.1 Terra, the latest general model release
  in this snapshot, is available in Work and Codex and by API, but not in Chat.
  OpenAI also released GPT-6 Rosalind Research on Oct 30 for approved life-sciences
  organizations; it is limited to Work/Codex and approved API access, and has no
  AA v5 score, so it is outside the general-purpose table above.
- **Kimi:** New membership plans renamed the tiers and now include Kimi Code from
  Plus upward. For new plans, the weekly quota is removed, but a rolling five-hour
  rate window and monthly total quota remain. Legacy subscribers keep the weekly
  window. Optional Extra Usage provides a separate paid fallback when a quota is
  reached; it is priced near API rates.
- **Meta:** Muse Code is a new flat-rate CLI subscription. Power ($50/month) and
  Maximum ($200/month) include Muse Wonder Full, scored 50 by AA but without a
  published task cost. The subscription's default Contributor mode shares prompts,
  code, files, context, and responses for model training; it can be turned off.
- **Google:** Gemini 4 Carbon is not yet a general developer or consumer purchase;
  its score is useful as a frontier reference, not an available subscription
  alternative today.

Primary plan details: [Anthropic Ultra](https://support.claude.com/en/articles/17728952-what-is-the-ultra-plan),
[Anthropic API credits](https://support.claude.com/en/articles/17154008-monthly-api-credits-for-max-ultra-and-team-plans),
[OpenAI Pro tiers](https://help.openai.com/en/articles/9793128-about-chatgpt-pro-tiers),
[OpenAI API credits](https://help.openai.com/en/articles/20001626-api-credits-benefit-for-eligible-chatgpt-subscriptions),
[GPT-6.1 Terra release](https://openai.com/index/introducing-gpt-6-1-terra/),
[GPT-6 Rosalind availability](https://help.openai.com/en/articles/20001193-gpt-rosalind-for-life-sciences-research),
[Kimi Code membership terms](https://www.kimi.ai/help/kimi-code/benefits),
[Meta Muse Code plans](https://dev.meta.ai/help/subscriptions/what-is-a-muse-code-subscription),
the [Claude Haiku 5.5 launch](https://www.anthropic.com/claude-haiku-5-5), and
[Google's Carbon announcement](https://blog.google/innovation-and-ai/models-and-research/gemini-models/introducing-gemini-4-carbon/).

## August comparison

Benchmark data from 2026-08-23, with proxy and quota observations dated below.
The workload already used Claude Max 20x and ChatGPT Pro. Compare additional
capacity on three axes — price per useful result, API value of the included
quota relative to the fee, and downtime or overflow cost at exhaustion.
The October update supersedes the plan terms and rankings here.

### The landscape

Five structurally different ways to buy AI capacity. The category predicts the failure mode better than the vendor does.

| Category                       | Examples                                                                             | Meter                                      |
| ------------------------------ | ------------------------------------------------------------------------------------ | ------------------------------------------ |
| **Frontier labs, own subs**    | Anthropic, OpenAI, Google (AI Pro $20 / Ultra $250), xAI SuperGrok, Mistral          | Opaque; 5h + weekly windows                |
| **Chinese labs, coding plans** | Z.ai GLM, Moonshot Kimi, Alibaba Qwen, MiniMax                                       | Credits or prompts; 5h + weekly            |
| **Inference hosts, flat-rate** | Cerebras Code, Featherless, Synthetic, NanoGPT, Awan, Chutes                         | Tokens/day, requests, or concurrency slots |
| **Agent & IDE products**       | Cursor, Windsurf (Devin Desktop), Copilot, Zed Pro, DevPass, Cline Pass, OpenCode Go | Monthly request pools                      |
| **Aggregators**                | Perplexity, Poe, Kagi                                                                | Chat-shaped; not agent-shaped              |

**Jurisdiction splits the table before price does.** Every vendor in the second row is PRC-hosted. Where the work is already public that is a non-issue and they are simply the cheapest capacity available; where it is not, the row is unavailable at any price and the comparison reduces to the frontier labs and the US inference hosts. Decide that first — it changes which half of this document applies.

#### Concurrency pricing — a fourth meter, and why it does not help here

[Featherless](https://featherless.ai/) charges for **in-flight request slots** rather than tokens: unlimited tokens, capped concurrency, $10 / $25 / $75+ tiers. That sounds built for a parallel fleet until the unit math lands — a 70B-class model costs **4 concurrency units per in-flight request**, so the $75 Scale tier's 8 units buys two simultaneous large-model requests. The category rule holds generally: flat-rate concurrency suits high-volume, low-concurrency work, and pay-per-token wins for highly parallel traffic.

[Synthetic](https://synthetic.new/pricing) ($30/mo) is the closest near-miss and worth recording so it is not re-investigated: excellent menu (Kimi K3 at 512k context, GLM-5.2, Qwen3.8, gpt-oss-120b), no per-token billing, and **both** OpenAI- and Anthropic-compatible endpoints, so it is a genuine Claude Code drop-in. It fails on volume: **500 requests per 5h**, one concurrent request per model per pack. At 10-20 RPM per agent that is roughly one agent-hour, and packs stack linearly, so even ten packs at $300/mo falls short of a saturated fleet. Excellent for one or two agents; structurally wrong for ten.

[Chutes](https://chutes.ai/pricing) is a hybrid rather than a flat plan — the subscription buys queue priority and frontier access, per-token billing still applies underneath, and total usage is capped at 5x the pay-as-you-go value. A far thinner subsidy than Z.ai's stated 15-30x.

### How to compare plans at all

No standard unit exists. Four published approaches, and what each cannot see:

| Method                            | What it computes                                                                                            | Blind spot                                      |
| --------------------------------- | ----------------------------------------------------------------------------------------------------------- | ----------------------------------------------- |
| **Artificial Analysis**           | Index vs. cost per task, with a Pareto frontier                                                             | API pricing only; models no subscription at all |
| **Quality-adjusted tokens/$**     | tokens x quality / price, quality being a z-score blend of Arena text ELO, Arena code ELO, and the AA index | Needs a published token quota                   |
| **Value multiple**                | API-priced value of the quota / price                                                                       | Vendor-self-reported or reverse-engineered      |
| **"Actually unlimited" taxonomy** | Splits flat-rate into metered-but-fixed-price, value-multiplier gateway, and genuinely unmetered            | Descriptive, not quantitative                   |

Quality-adjusted tokens per dollar is the strongest single number available, and its appeal is real: it puts a GPU, a $20/mo plan and a $0.07/M API on one axis. Five things defeat it:

1. **Units do not convert.** Tokens, prompts, credits, premium-requests-with-multipliers, concurrency units. No conversion exists without vendor disclosure.
2. **Unknown allowances.** The usage gauges lacked token denominators. A displaced bill cannot establish either plan's capacity.
3. **Quality is multiplied linearly when it is not linear.** A model that fails costs a retry plus the attention to notice. Index 34 is not half as useful as index 63.
4. **Realized usage is not purchased usage.** A quota you are afraid to spend is not capacity. No published method models this, and it is the largest term for a plan with a harsh failure mode.
5. **Workload shape swings the answer by multiples.** Concurrency, burstiness, cache-hit rate and input/output ratio all move effective cost several-fold. Featherless above is the clean demonstration: same plan, opposite verdict depending on parallelism.

Hence the three axes this document uses. Cost per intelligence and subsidy multiple are the field's existing tools; **failure mode is the third axis they omit**, and for a parallel fleet it dominates the other two.

### The cost-per-intelligence source

[**Artificial Analysis**](https://artificialanalysis.ai/) publishes the _Intelligence Index vs. Cost per Intelligence Index Task_ scatter with a Pareto frontier line — the chart that circulates on Twitter. The [Intelligence Index v4.1.1](https://artificialanalysis.ai/evaluations/artificial-analysis-intelligence-index) aggregates nine evals: GDPval-AA v2, τ³-Banking, Terminal-Bench v2.1, SciCode, Humanity's Last Exam, GPQA Diamond, CritPt, AA-Omniscience, AA-LCR.

Cost per task is derived from input, cache-hit, cache-write, reasoning, and answer token prices, divided by task count and weighted by each eval's index weight. **It is API pricing** — it says nothing about subscription economics, which is the gap the rest of this document fills.

Models are scored per reasoning-effort setting, so one model appears several times.

OpenAI's current generation is a size ladder — **Luna (small), Terra (medium), Sol (large)** — so GPT-5.6 rows are three different models, not three settings of one. Luna is the interesting end: index 52 at $0.20/$1.20 after an 80% price cut on 2026-07-30, and it turns out to dominate the whole cheap half of the frontier.

#### Intelligence Index vs. cost per task (2026-08)

The rows this document quotes are committed at
<../../docs/artificial_analysis/cited_models_2026_08_23.csv> — 53 rows across the 24 models named
below, from a 169-model snapshot fetched 2026-08-23 — so every per-model figure here is
checkable rather than a summary of a summary. Only the cited rows are committed:
Artificial Analysis licenses redistribution of the full set, so the population-level
findings state their result and the recipe to reproduce it instead of shipping the
corpus. Provenance, columns and that recipe: <../../docs/artificial_analysis/README.md>.

##### The frontier

The cheapest model at each new index high — the Pareto line of the chart, in full.
Nothing off this list is worth buying for capability per dollar, because something
on it is both smarter and cheaper.

| Index | Cost/task | Index/$ | Model                      | Publisher | Juris. |
| ----: | --------: | ------: | -------------------------- | --------- | ------ |
|  33.9 |   $0.0088 |   3,847 | GPT-5.6 Luna (low)         | OpenAI    | US     |
|  38.0 |   $0.0104 |   3,658 | MiMo-V2.5                  | Xiaomi    | PRC    |
|  38.9 |   $0.0113 |   3,443 | GPT-5.6 Luna (medium)      | OpenAI    | US     |
|  47.0 |   $0.0216 |   2,174 | GPT-5.6 Luna (high)        | OpenAI    | US     |
|  50.1 |   $0.0316 |   1,584 | GPT-5.6 Luna (xhigh)       | OpenAI    | US     |
|  52.3 |   $0.0471 |   1,111 | **GPT-5.6 Luna (max)**     | OpenAI    | US     |
|  53.2 |   $0.2521 |     211 | DeepSeek V4-Pro 0813 (max) | DeepSeek  | PRC    |
|  53.4 |   $0.2629 |     203 | Gemini 3.7 Flash (medium)  | Google    | US     |
|  55.8 |   $0.3601 |     155 | Grok 4.5 (high)            | xAI       | US     |
|  56.8 |   $0.3992 |     142 | Muse Spark 1.2 (xhigh)     | Meta      | US     |
|  57.3 |   $0.5477 |     105 | GPT-5.6 Sol (high)         | OpenAI    | US     |
|  59.0 |   $0.6679 |      88 | Grok 4.6 (medium)          | xAI       | US     |
|  59.5 |   $0.6829 |      87 | GLM-5.3 (max)              | Z.ai      | PRC    |
|  60.9 |   $0.8367 |      73 | Grok 4.6 (high)            | xAI       | US     |
|  61.5 |   $1.2268 |      50 | Claude Opus 5 (high)       | Anthropic | US     |
|  62.5 |   $1.8012 |      35 | Claude Opus 5 (xhigh)      | Anthropic | US     |
|  63.0 |   $2.3369 |      27 | Claude Opus 5 (max)        | Anthropic | US     |

Four things fall out of it, and three of them contradict what this document said
before the data was checked.

**Luna owns the whole cheap half of the frontier.** Every frontier point between
index 33 and 52 is a Luna effort setting; nothing from any other vendor is priced
competitively in that band. That is the durable finding, and it is worth separating
from the size of the step above it, which is easy to overstate.

**The step above Luna is a factor of 2-3, not 5.** The raw frontier arithmetic says
5.4x — Luna (max) at 52.3 for 4.7 cents against DeepSeek V4-Pro 0813 at 53.2 for
25.2 cents — but that number is an artifact of two things and should not be quoted
on its own. AA prices V4-Pro 0813 at DeepSeek's **peak** rate ($1.32/$3.96); off-peak
is half that, putting the step at about 2.7x. And comparing at equal index rather
than at the next frontier point, **DeepSeek V4-Flash 0731 scores 51.8 for 11.2
cents** — half an index point below Luna (max) at 2.4x the cost. Luna is meaningfully
cheaper than the nearest DeepSeek, by roughly 2-3x rather than 5x.

**Luna's advantage is overwhelmingly price, not terseness.** Cost per task factors
cleanly into the two, and against V4-Pro 0813 the split is lopsided:

    5.35x cheaper per task  =  4.28x cheaper per token  x  1.25x fewer tokens

| Model (effort)             | Index | Reasoning tok/task | Total tok/task |    $/M | $/task |
| -------------------------- | ----: | -----------------: | -------------: | -----: | -----: |
| GPT-5.6 Luna (max)         |  52.3 |             14,400 |        805,382 | 0.0585 | 0.0471 |
| DeepSeek V4-Pro 0813 (max) |  53.2 |             31,200 |      1,007,583 | 0.2502 | 0.2521 |
| DeepSeek V4-Flash 0731     |  51.8 |             37,100 |      1,369,243 | 0.0819 | 0.1122 |

Luna does use **less than half** the reasoning tokens for a comparable score, which is
real and worth having — fewer reasoning tokens mean lower latency and less context
pressure. But it barely dents the total, because reasoning output is only ~2.5% of
tokens once replayed context is counted; Luna's total is 80% of V4-Pro's, not the 40%
an earlier revision of this document claimed from a mis-derived input count. Terseness
contributes 1.25x of the 5.35x. **The other 4.28x is simply a cheaper token, and a
cheaper token is exactly the thing a competitor can match with a price cut.**

Where terseness does bite is cost mix rather than token count: output is 51% of Luna's
cost per task against 61% of V4-Pro's, despite being a rounding error in token terms.
Reasoning effort is the dial underneath that, and Luna's ladder is unusually wide —
624 → 1,416 → 4,865 → 8,726 → 14,400 reasoning tokens per task from low to max, index
33.9 → 52.3, cost $0.0088 → $0.0471. Choosing the effort setting is a bigger decision
than choosing between Luna and its neighbours.

**The frontier is mostly US-hosted.** Fourteen of seventeen points are US vendors;
only MiMo-V2.5, DeepSeek V4-Pro and GLM-5.3 are PRC. Ruling out PRC hosting for
sensitive work costs almost nothing on this axis — the frontier barely moves.

**GLM-5.3 is on the frontier but not distinctive on it.** Grok 4.6 (medium) sits
directly beneath it at index 59.0 for $0.6679 — half an index point and one and a
half cents apart, from a US vendor. On capability per dollar there is no measurable
reason to prefer one over the other. Any case for Z.ai has to be made on plan terms,
not model terms.

**Cerebras's model is off the frontier, and not by a little.** GLM-4.7 costs
$0.3586/task at index 34.5. Gemini 3.7 Flash (medium) is 19 index points better for
$0.2629 — cheaper _and_ far smarter. GLM-4.7 is not a budget choice; it is simply
dominated.

##### What a "task" is, and what the cost figure does not include

**A task is one benchmark item** — one HLE question, one Terminal-Bench episode, one
GDPval work product — not a unit of anyone's actual work. The headline figure is a
weighted average of the per-item cost across the nine evals, using the index weights:
summing each eval's `weightedCostPerTask` reproduces the total exactly.

**One attempt per item. Failures are not retried, and the cost of being wrong is not
in the number.** This is the single most important thing to know about the column, and
the data settles it two ways:

- **The prompt set is sent once, identically, to every model.** Across 582 model
  configurations, GPQA Diamond input tokens have a median of 49,132 and a p10-p90 of
  48,874-53,015 — a ±4% band spanning models from index 24 to index 63. HLE is the
  same (median 670,811, p10-p90 630k-776k). A model that gets a third of the items
  wrong sends no more input than one that gets them right, which is only possible if
  nothing is re-asked. Output tokens vary 46x over the same set — that is reasoning
  effort, not retries.
- **Cost rises with capability rather than falling.** Median cost per task is $0.195
  for models at index 20-35 and $1.041 for models at index 58+. If the figure priced
  attempts-until-success, the weakest models would be the most expensive.

So `$/task` is **the cost of one attempt, whether or not it succeeded.** Real work
pays for the failures too, and that gap widens as the model gets weaker. A first-order
correction — dividing by the coding solve rate, i.e. the naive cost of retrying until
one lands — shows how much:

| Model (effort)          | Coding | $/attempt | $/success (1st-order) | Penalty |
| ----------------------- | -----: | --------: | --------------------: | ------: |
| Claude Opus 5 (max)     |   78.0 |    2.3369 |                2.9968 |   1.28x |
| GPT-5.6 Sol (xhigh)     |   78.3 |    0.8072 |                1.0302 |   1.28x |
| Gemini 3.7 Flash (high) |   76.1 |    0.4022 |                0.5284 |   1.31x |
| GLM-5.3 (max)           |   74.8 |    0.6829 |                0.9135 |   1.34x |
| **GPT-5.6 Luna (max)**  |   71.5 |    0.0471 |                0.0659 |   1.40x |
| DeepSeek V4-Flash 0731  |   69.1 |    0.1122 |                0.1625 |   1.45x |
| GLM-4.7 (reasoning)     |   45.3 |    0.3586 |                0.7923 |   2.21x |

The correction is mild across the top of the table (1.28-1.45x) and does not disturb
the ranking there — Luna stays roughly 45x cheaper than Opus 5 rather than 50x. It
bites only at the bottom, where **GLM-4.7 more than doubles** and ends up costing more
per landed task than Gemini 3.7 Flash costs per landed task at 31 index points higher.

Treat that column as an illustration, not a measurement. Retries are not independent —
a model that fails a task usually fails it again, so `1/p` understates the penalty on
hard items and overstates it wherever you would give up or escalate instead. The point
is the direction: cheap-model ratios are flattered, and the flattery grows as quality
falls.

**One asymmetry worth knowing when reading Index/$.** Cost and score are not weighted
alike. Across models, 82-95% of the cost figure comes from just three evals — GDPval-AA,
Terminal-Bench and τ³-Banking, the agentic and long-context ones — while the index
those costs are divided by is diluted by five academic knowledge tests that contribute
almost nothing to spend. GPQA Diamond is 0.2-1.3% of cost and a ninth of the score.
So Index/$ divides an agentic-weighted numerator by a knowledge-diluted denominator,
which is another reason to read the coding and agentic columns instead.

##### What the index actually measures, and why it is the wrong column here

Worth being precise, because the number invites a reading it does not support.

**Mechanically it is close to "fraction of benchmark items solved."** The index is a
weighted mean of nine per-eval scores, each a solve rate in 0-1. So 0 means nothing
solved and 100 means everything solved, and the arithmetic is honest.

**But 100 is unreachable, so the scale does not mean what it looks like.** The best
model in the dataset scores 63.0, and nothing in 169 models exceeds it, because three
of the nine evals are built to resist saturation. Opus 5 (max) is made of:

| Eval               | Opus 5 (max) |
| ------------------ | -----------: |
| GPQA Diamond       |         93.2 |
| Terminal-Bench 2.1 |         89.1 |
| AA-LCR             |         75.7 |
| GDPval-AA          |         67.2 |
| SciCode            |         55.7 |
| HLE                |         54.9 |
| τ³-Banking         |         42.1 |
| AA-Omniscience     |         37.1 |
| CritPt             |         29.1 |

Index 52 is therefore not "half the tasks completed." It is 52 on a scale whose
practical ceiling today is 63.

**And the task mix is not this workload's.** Four of the nine are academic or
scientific knowledge tests (HLE, GPQA Diamond, CritPt, SciCode) and a fifth scores
knowledge with a hallucination penalty. Only three — GDPval-AA, τ³-Banking,
Terminal-Bench — resemble work. GPQA Diamond is PhD-level science multiple choice;
scoring 93 there says nothing about whether an agent run completes.

**AA publishes the columns that do fit, and they change the answer.** `coding_index`
and `agentic_index` are in the committed CSV:

| Model (effort)          | General | Coding | Agentic | $/task | Coding/$ | Agentic/$ |
| ----------------------- | ------: | -----: | ------: | -----: | -------: | --------: |
| Claude Opus 5 (max)     |    63.0 |   78.0 |    59.2 | 2.3369 |       33 |        25 |
| GPT-5.6 Sol (xhigh)     |    59.0 |   78.3 |    53.6 | 0.8072 |       97 |        66 |
| GPT-5.6 Terra (max)     |    56.6 |   76.7 |    50.2 | 0.5080 |      151 |        99 |
| Grok 4.6 (high)         |    60.9 |   76.8 |    58.7 | 0.8367 |       92 |        70 |
| Gemini 3.7 Flash (high) |    56.0 |   76.1 |    45.1 | 0.4022 |      189 |       112 |
| GLM-5.3 (max)           |    59.5 |   74.8 |    59.1 | 0.6829 |      109 |        87 |
| Claude Opus 5 (medium)  |    58.6 |   74.3 |    50.4 | 0.7243 |      103 |        70 |
| **GPT-5.6 Luna (max)**  |    52.3 |   71.5 |    46.9 | 0.0471 |    1,517 |       996 |
| DeepSeek V4-Flash 0731  |    51.8 |   69.1 |    48.4 | 0.1122 |      616 |       431 |
| GPT-5.6 Luna (high)     |    47.0 |   63.3 |    41.0 | 0.0216 |    2,932 |     1,900 |
| GLM-4.7 (reasoning)     |    34.5 |   45.3 |    26.2 | 0.3586 |      126 |        73 |

Four things this says that the general index hides.

**Coding is far more compressed than the headline suggests.** Luna (max) scores 71.5
against Opus 5's 78.0 — a 6.5-point gap where the general index shows 10.7 — at 1/50th
the cost. On coding per dollar Luna is twenty times better than anything else on the
board, and **Opus 5 (max) is off the coding frontier entirely**: Sol (xhigh) matches
its coding score (78.3 vs 78.0) for a third of the price.

**Agentic is where the spread is real, and where Luna is weakest.** Luna (max) drops
to 46.9 against Opus 5's 59.2 — a 12.3-point gap, twice its coding gap. Agentic
capability is what decides whether a long tool-use loop finishes, so this is the
number that should govern how much of the fleet moves to Luna. Expect it to do well
on bounded, well-specified work and to need supervision on long autonomous runs. It
is also the column that degrades fastest as models get cheaper, which is why picking
a bulk model on general index alone goes wrong — see the Haiku example below.

**GLM-5.3 ties Opus 5 on agentic** — 59.1 against 59.2 — at 3.4x less per task. That
is a stronger claim for it than anything in the general-index comparison, and it is
the one place in this document where Z.ai's model genuinely stands out.

**GLM-4.7 collapses on agentic to 26.2**, worse relative to the field than its general
index of 34.5 implies. For Cerebras that is the relevant number, because agent loops
are what the plan would be bought for.

**The caveat above still applies, harder.** These are benchmark aggregates, not this
codebase. They rank models; they do not tell you whether index 71.5 of coding clears
your bar on ducktape. Only running it does.

##### Worked example: Haiku 4.5 costs more than Luna and is far worse in a loop

A concrete case where the headline figures mislead and the sub-indices do not. Both
are "the cheap model" in their vendor's lineup, so intuition puts them in the same
class. They are not close.

|                        | Claude 4.5 Haiku (Reasoning) | GPT-5.6 Luna (max) |
| ---------------------- | ---------------------------: | -----------------: |
| Cost per task          |                  **$0.2174** |        **$0.0471** |
| General index          |                         29.9 |               52.3 |
| Coding index           |                         43.9 |               71.5 |
| **Agentic index**      |                     **16.5** |           **46.9** |
| τ³-Banking (tool use)  |                          9.3 |               31.1 |
| Terminal-Bench 2.1     |                         44.2 |               80.9 |
| Price /M in-out        |                $1.00 / $5.00 |      $0.20 / $1.20 |
| Cache read /M          |                        $0.10 |              $0.02 |
| Released               |                   2025-10-15 |         2026-07-09 |
| **Agentic per dollar** |                       **76** |            **995** |

Luna (max) is 2.8x Haiku's agentic score at 4.6x less per task — **13x the agentic
capability per dollar**. Three separate things produce that, and each is worth
extracting because each generalises.

**The cost inversion is price, not verbosity.** Haiku spends _fewer_ tokens per task
than Luna (88,626 input against 115,994; 17,216 reasoning against 14,393). It costs
4.6x more because it is priced 5x higher per token, cache reads included. **"The
vendor's cheap model" is a vendor-relative label, not a market position** — it means
cheap next to Opus, and says nothing about cheap next to another lab's small model.
The nine months between these two release dates covered an 80% cut to Luna, and
nothing in either model's name reflects that.

**Agentic capability collapses faster than coding as models get weaker.** This is the
structural finding, and it is why cheap models disappoint in agent loops more than
their benchmark scores suggest. Median agentic score by coding band, across all 169
models:

| Coding band |   n | Median agentic | Agentic / coding |
| ----------- | --: | -------------: | ---------------: |
| 70-80       |  34 |           49.5 |             0.66 |
| 60-70       |  22 |           40.8 |             0.63 |
| 50-60       |  29 |           30.6 |             0.56 |
| 40-50       |  23 |           21.6 |             0.48 |
| 30-40       |  19 |           11.1 |             0.32 |
| 20-30       |  21 |            4.6 |             0.19 |
| 10-20       |  15 |            1.9 |             0.12 |

The ratio falls monotonically: halving a model's coding score more than halves its
agentic score, and below coding ~40 agentic is essentially gone. A general index that
averages a gracefully-degrading skill with a cliff-edge one will always overstate the
weak end for this workload. **Read the agentic column, and treat coding 40 as the
floor below which a model cannot drive a loop at all**, whatever its other scores say.

**Haiku is weak even for its own coding level.** Among the eighteen models scoring
coding 40-48, its agentic 16.5 is second from bottom against a band median of 21.6.
Luna (low) — the cheapest setting of the cheapest frontier-adjacent model, at $0.0088
— scores coding 44.2 and **agentic 25.7**: the same coding ability, 56% more agentic
capability, at **one twenty-fifth the cost per task**.

So the surprise is not that the cost figures disagree with lived experience. It is
that the general index and cost per task were the wrong two columns to compare on, and
the dataset had the right one all along.

##### Off-frontier models worth naming

Included because they come up in plan comparisons, not because they compete on ratio.

| Model                   | Publisher | Index | Cost/task | Index/$ |
| ----------------------- | --------- | ----: | --------: | ------: |
| Claude Fable 5 (max)    | Anthropic |  62.1 |    $3.140 |      20 |
| GPT-5.6 Sol (max)       | OpenAI    |  60.9 |    $1.231 |      49 |
| Kimi K3 (max)           | Moonshot  |  59.7 |    $0.838 |      71 |
| Claude Opus 5 (medium)  | Anthropic |  58.6 |    $0.724 |      81 |
| Qwen3.8 Max             | Alibaba   |  58.1 |    $1.132 |      51 |
| GPT-5.6 Terra (max)     | OpenAI    |  56.6 |    $0.508 |     111 |
| Gemini 3.7 Flash (high) | Google    |  56.0 |    $0.402 |     139 |
| GPT-5.6 Sol (medium)    | OpenAI    |  55.6 |    $0.372 |     150 |
| Claude Sonnet 5 (max)   | Anthropic |  55.3 |    $1.717 |      32 |
| GLM-5.2 (max)           | Z.ai      |  52.6 |    $0.445 |     118 |
| DeepSeek V4-Flash 0731  | DeepSeek  |  51.8 |    $0.112 |     461 |
| GLM-4.7 (reasoning)     | Z.ai      |  34.5 |    $0.359 |      96 |
| Gemma 4 31B (reasoning) | Google    |  29.7 |      free |       — |
| gpt-oss-120b (high)     | OpenAI    |  24.1 |    $0.073 |     332 |

The last three are what Cerebras actually serves (see below), included to show the
gap rather than because they compete.

**Read Index/$ with care.** Index points are not linear in usefulness: a model that
scores 53 and fails your task costs a full retry, so the ratio systematically
flatters cheap models. The frontier view above is the honest one — the question is
not "best ratio" but "cheapest model that clears my quality bar."

#### Effort setting is a bigger lever than model choice

Opus 5 spans $0.72 → $2.34 per task (medium → max) for 59 → 63 index points. Dropping `max` to `medium` costs 4 index points and saves 69% of spend — a larger swing than switching vendors. Same for GPT-5.6 Sol: $0.37 at medium vs $1.23 at max.

### Quota shape, parallelism, and failure mode

The relevant variable is not how big a quota is but **how fast a parallel agent fleet drains it, and what happens at the wall.** A fleet of 5-10 concurrent agents burns 5-10x the tokens per wall-clock hour, which turns a short rolling window from a formality into a hard stop reached mid-session. It also pushes per-minute request ceilings — normally invisible — into the binding position.

That is what separates two plans with nominally identical 5h+weekly shapes:

- **Claude Max 20x** absorbs the fleet inside its 5h window; the weekly cap is what eventually binds.
- **Z.ai GLM Max** — the top tier — did not. Same shape, same usage, wall hit constantly.

So the earlier "undersized tier" reading is wrong. GLM Max is Z.ai's largest plan, and its 5h ceiling is simply low in absolute terms against a parallel fleet. Buying a bigger Z.ai tier is not available as a fix, because that was already the biggest one.

#### Failure mode is a first-class criterion

What the limit does when reached matters as much as where it sits:

| Failure mode                      | Plans                         | Cost when hit                                                        |
| --------------------------------- | ----------------------------- | -------------------------------------------------------------------- |
| **429, clears within the minute** | Cerebras TPM/RPS ceilings     | Retry-with-backoff absorbs it; the session continues.                |
| **Metered overflow**              | Pay-per-token APIs            | Usage adds cost and may hit separate API limits.                     |
| **Daily reset at a fixed hour**   | Cerebras token/day cap        | Predictable and plannable; you know when it returns.                 |
| **Weekly rolling cap**            | Claude, ChatGPT               | Bad, but visible in advance and amortized over days.                 |
| **5h rolling lockout**            | Z.ai GLM, MiniMax, Kimi, Qwen | Worst. Arrives mid-flow, unannounced, and parks the fleet for hours. |

**The 5h lockout costs more than the hours it blocks.** An unpredictable multi-hour stop in the middle of five parallel agents does not merely delay that work — it teaches you not to start work you might not be able to finish, so the plan gets used well below its nominal quota. Realized value falls far short of purchased value, and the gap never shows up in a tokens-per-dollar table. A plan that throttles gracefully at 80% of another's headline quota is worth more than the one that locks out.

#### Parallelism has its own ceilings

Per-minute limits, not just per-window quotas, decide whether a fleet runs. [Cerebras Code](https://support.cerebras.net/articles/9996007307-cerebras-code-faq) publishes both:

| Plan              | RPM | RPS (10% of RPM) |  TPM | Tokens/day |
| ----------------- | --: | ---------------: | ---: | ---------: |
| Cerebras Code Pro |  50 |                5 |   1M |        24M |
| Cerebras Code Max | 120 |               12 | 1.5M |       120M |

**RPS is not the binding one.** An agent spends most of a turn generating and running tools, not issuing requests, so its cadence is one request per several seconds to tens of seconds. Ten agents therefore sit in the low single-digit RPS, inside even Pro's 5 RPS, with occasional bursts that retry backoff absorbs.

**RPM and tokens/day bind first, and Cerebras's speed makes RPM worse rather than better.** At ~1000 tok/s a turn completes in seconds, so each agent cycles faster and issues more requests per minute than it would against a slower endpoint — plausibly 10-20 RPM each. Ten agents then land at 100-200 RPM, over Pro's 50 and at or above Max's 120. The daily token cap is the other real ceiling: 24M on Pro is reachable within a heavy session, 120M on Max within a long day.

Both are numbers to size against rather than verdicts — request cadence varies enormously with task shape, and a fleet-hour of real measurement beats this arithmetic.

#### What Cerebras actually serves

Three separate surfaces, and only one of them is a coding plan:

| Surface                        | Models                           |            AA index |
| ------------------------------ | -------------------------------- | ------------------: |
| Cerebras Code ($50 / $200)     | GLM-4.7 only, all tiers          |                  34 |
| Public pay-as-you-go endpoints | gpt-oss-120b                     |                  24 |
|                                | Gemma 4 31B                      |                  30 |
| Dedicated endpoints            | "many additional model families" | enterprise contract |

That is the whole self-serve menu. There is no GLM-5.2, GLM-5.3, Kimi, Qwen, or DeepSeek option at any price short of a reserved-capacity contract.

**This is the same quality tier that already disappointed.** GLM-4.7's index 34 sits in the neighbourhood of the GLM generation that prompted this whole review — so buying Cerebras to escape the 5h lockout means accepting roughly the quality that was rejected on its own terms. The quota shape is genuinely better; the model is not better, and the earlier framing of "two generations behind" understated a 26-point gap.

It also runs into the feedback loop noted above: a weaker model bills for its retries, so 120M tokens/day of index-34 output completes fewer tasks than the headline number implies. The tokens-per-dollar advantage shrinks by however much rework the model causes.

**The served context window is undocumented, and every Cerebras figure that _is_
documented is 131K.** GLM-4.7's native window is
[204,800 tokens](https://openrouter.ai/z-ai/glm-4.7). Cerebras Code
[launched at "131k-token context window"](https://www.cerebras.ai/blog/introducing-cerebras-code),
the [current FAQ](https://support.cerebras.net/articles/9996007307-cerebras-code-faq)
states no window at all, and both public endpoints cap at
[131K on paid tiers](https://inference-docs.cerebras.ai/models/overview). Whether a
subscription serves the full 200K is unknown — ask before buying. If it is still 131K,
the plan sells a third less window than the same weights get elsewhere, and that
compounds with the cap rather than sitting beside it: a smaller window forces compaction
sooner, and each compaction re-sends context against the same 24M/120M tokens/day. It is
a second multiplier on the token cap, independent of the retry loop above.

**Where it still earns a place:** mechanical bulk with a cheap correctness check — codemods, test scaffolding, log triage, bulk summarisation — where index 34 is sufficient and 1000 tok/s with no rolling window is the point. Not for work where a wrong answer is expensive to detect.

**Upgrade path, worth tracking.** Cerebras serves open weights and has swapped the
served model across vendors, not just versions: Cerebras Code
[launched on Qwen3-Coder](https://www.cerebras.ai/blog/introducing-cerebras-code)
(Alibaba's 480B coding model), then moved to GLM-4.6 and to 4.7 in June 2026. The
[current FAQ](https://support.cerebras.net/articles/9996007307-cerebras-code-faq) is the
only live statement of what a plan buys, and it is the thing to re-read before renewing —
a launch announcement will not tell you. GLM-5.3's weights are due roughly two weeks after its 2026-08-14 launch. A 5.3 migration would move Cerebras from index 34 to 60 and change this verdict entirely — so prefer monthly billing and re-check the model list before renewing.

**Z.ai still moved the wrong way on shape.** The [2026-07-30 plan revision](https://docs.z.ai/devpack/notice/usage-revision) switched GLM Coding Plans from prompt counts to credits, kept the 5-hour rolling window, and added a peak-hour multiplier: GLM-5.3 and GLM-5-Turbo bill at **3x during 14:00-18:00 SGT weekdays**, 1x off-peak. A 3x drain rate against the window that was already the problem.

**Claude's escape valve has a price tag.** [Extra usage credits](https://support.claude.com/en/articles/11049741-what-is-the-max-plan) let Pro/Max keep working past the cap, drawn down automatically, capped at $2,000/day redemption. They bill at **standard API list rates** — no subscription discount whatsoever — so they solve the availability problem by abandoning the economics one. For a Max 20x workload, an overrun priced at Opus 5's $5/$25 reaches three figures in a session and four in a month, which is the bill the subscriptions were bought to replace. Useful as a capped emergency valve; ruinous as a capacity plan.

Two pools are easy to confuse: interactive sessions draw subscription first, then extra usage; unattended Agent SDK work draws its own monthly pool that does not roll over.

### Cost of one Claude Code session

One 788-assistant-turn session in the August study.

|                |          Tokens |
| -------------- | --------------: |
| Cache reads    |     311,444,006 |
| Cache writes   |       6,176,800 |
| Output         |         954,205 |
| Uncached input |           1,576 |
| **Total**      | **318,576,587** |

At the study's Opus 5 rates ($0.50/M reads, $10/M one-hour writes,
$5/M fresh input, $25/M output), replaying that mix cost $241.35 at list,
or $0.76/M. Reads accounted for 97.8% of all tokens, about 326 per output
token. The AA Opus 5 max run reported 95.9% of **input** cached and
$1.2544/M effective. A long thread reusing one prefix cannot establish a
monthly token budget for short-lived agents.

#### What 100M tokens/month costs at API rates

Blended 80/20 input/output, **no cache hits** — so these are worst-case rates, useful for ranking models against each other rather than for predicting a bill. Real agentic traffic runs far under them, per the measurement above.

| Model                           | $/M in | $/M out | 100M tok/mo | AA index |
| ------------------------------- | -----: | ------: | ----------: | -------: |
| **GPT-5.6 Luna**                |  $0.20 |   $1.20 |     **$40** |       52 |
| DeepSeek V4-Pro 0813 (off-peak) |  $0.66 |   $1.98 |         $92 |       53 |
| Gemini 3.7 Flash                |  $0.75 |   $3.75 |        $135 |       56 |
| Muse Spark 1.2                  |  $1.25 |   $4.25 |        $185 |       57 |
| DeepSeek V4-Pro 0813 (peak)     |  $1.32 |   $3.96 |        $185 |       53 |
| GLM-5.3                         |  $1.40 |   $4.40 |        $200 |       60 |
| Grok 4.6                        |  $2.00 |   $6.00 |        $280 |       61 |
| Claude Sonnet 5                 |  $3.00 |  $15.00 |        $540 |       55 |
| Kimi K3                         |  $3.00 |  $15.00 |        $540 |       60 |
| Claude Opus 5                   |  $5.00 |  $25.00 |        $900 |       63 |
| GPT-5.6 Sol                     |  $5.00 |  $30.00 |      $1,000 |       61 |

**Sol has since been cut.** A spot-check of AA's data API on 2026-08-28 reports GPT-5.6
Sol at **$4.00 / $20.00** (cache read $0.40, write $5.00), against the $5.00 / $30.00 in
this document's 2026-08-23 snapshot — so the row above is ~$680/mo, and every Sol
`$/task` figure here reads about a third high. Nothing else among the models quoted
moved: the rest of the differences between snapshot and API are the API's one-decimal
rounding. The snapshot is deliberately not refreshed from that API, which cannot
reproduce the derived columns (<../../docs/artificial_analysis/README.md>).

**This is the finding that reframes the API question.** "API is ruinously expensive" is true at frontier rates and false a few index points down. The same volume that costs $900/mo on Opus 5 costs $40 on GPT-5.6 Luna — OpenAI cut Luna 80% on 2026-07-30 — and $135 on Gemini 3.7 Flash. A fear calibrated on Opus and GPT-5.6 Sol does not transfer to the models a bulk tier would actually use.

Two things move these numbers materially. **Prompt caching** bills reads at roughly a tenth, and agent work re-sends large stable prefixes, so a well-cached loop can land far under the table. **Reasoning effort** moves spend several-fold on the models that expose it, in the same direction.

### Subscriptions, side by side

Every plan below is agent-usable; chat-only products are omitted. Blank cells are unpublished, which is itself a finding — a plan whose capacity cannot be stated cannot be compared, only tried.

| Provider    | Plan                  |       $/mo | Models (AA index)                      | Quota                               | Concurrency             | Endpoint             | Juris. |
| ----------- | --------------------- | ---------: | -------------------------------------- | ----------------------------------- | ----------------------- | -------------------- | ------ |
| Anthropic   | Max 20x               |        200 | Opus 5 (63), Sonnet 5 (55)             | 5h + weekly, sizes unpublished      | —                       | native               | US     |
| Anthropic   | Max 5x                |        100 | same                                   | same, 1/4 the size                  | —                       | native               | US     |
| OpenAI      | ChatGPT Pro           |        200 | GPT-5.6 family (52-61), Codex          | 5h windows, 20x Plus                | —                       | native (Codex)       | US     |
| OpenAI      | ChatGPT Pro           |        100 | same                                   | 5x Plus                             | —                       | native               | US     |
| Google      | AI Ultra              |     199.99 | Gemini 3.1 Pro, Deep Think             | **2,000 req/day, 120 RPM**          | —                       | CLI / Antigravity    | US     |
| Google      | AI Ultra (5x)         |      99.99 | same                                   | lower                               | —                       | same                 | US     |
| xAI         | SuperGrok Heavy       |        300 | Grok 4.5, Grok 4 Heavy                 | "maximum", unpublished              | —                       | —                    | US     |
| xAI         | Grok Build SuperHeavy | 99 (intro) | Grok Build                             | unpublished                         | **8 sub-agents**        | —                    | US     |
| Cerebras    | Code Max              |        200 | GLM-4.7 (34)                           | **120M tok/day**, 1.5M TPM, 120 RPM | —                       | OpenAI-compatible    | US     |
| Cerebras    | Code Pro              |         50 | GLM-4.7 (34)                           | 24M tok/day, 1M TPM, 50 RPM         | —                       | same                 | US     |
| Z.ai        | GLM Max               |        168 | GLM-5.3 (60), 5.2, 5.1, 4.7            | 140k credits/wk + 5h, 3x peak       | —                       | Anthropic-compatible | PRC    |
| Z.ai        | GLM Pro               |         80 | same                                   | 60k credits/wk + 5h                 | —                       | same                 | PRC    |
| Z.ai        | GLM Lite              |         18 | same                                   | 10k credits/wk + 5h                 | —                       | same                 | PRC    |
| Alibaba     | Qwen Pro              |        ~68 | Qwen3.8-Max (58), DeepSeek-V4-Pro, GLM | 12k credits/5h, 40k/7d              | **6-8 agents**          | Claude Code          | PRC    |
| Alibaba     | Qwen Standard         |        ~18 | same                                   | 3k credits/5h, 10k/7d               | **3-4 agents**          | same                 | PRC    |
| Moonshot    | Kimi Vivace           |        199 | Kimi K3 (60)                           | ~1,200 calls/5h (30x base)          | —                       | Anthropic-compatible | PRC    |
| Moonshot    | Kimi Allegro          |         99 | same                                   | 15x base                            | —                       | same                 | PRC    |
| Moonshot    | Kimi Allegretto       |         39 | same                                   | 5x base                             | —                       | same                 | PRC    |
| Moonshot    | Kimi Moderato         |         19 | same                                   | ~300 calls/5h (1x)                  | —                       | same                 | PRC    |
| MiniMax     | Max                   |         50 | M3, M2.7 (~50)                         | 1,000 prompts/5h                    | —                       | —                    | PRC    |
| Synthetic   | Pack                  |         30 | Kimi K3 (60), GLM-5.2 (53), Qwen3.8    | 500 req/5h + weekly                 | 1/model/pack            | Anthropic + OpenAI   | US     |
| Featherless | Scale                 |        75+ | 30k+ open weights                      | unlimited tokens                    | 8 units (2 large-model) | OpenAI-compatible    | US     |
| Cursor      | Ultra                 |        200 | multi-frontier routing                 | 10k requests/month                  | 8 agents                | Cursor-bound         | US     |
| GitHub      | Copilot Pro+          |         39 | multi-frontier routing                 | 1.5k premium req/month              | —                       | Copilot-bound        | US     |

#### Parallelism and quota

Ten similar agents can spend the same allowance in a tenth of the time.
Window length determines the interruption. The August workload hit GLM
Max's five-hour limit repeatedly, while Claude Max 20x usually ran out
on the weekly limit. Check independent request and concurrency constraints
even if monthly volume fits.

- Featherless Scale's eight units covered two simultaneous four-unit models.
  Synthetic allowed one concurrent request per model per pack.
- Qwen Pro (~$68) advertised 6–8 agents and routed Qwen3.8-Max,
  DeepSeek-V4-Pro and GLM. The advertised count alone establishes
  neither quota size nor a hard concurrency cap.

### Estimating plan value

The API list value of one full allowance divided by the fee depends on
model, cache mix and whether the plan counts replayed tokens. The former
$400/month Claude and ChatGPT pair displaced a four-figure bill. That
observed spending change cannot establish how much either allowance buys.

| Plan              | Fee/month | Assumption         | Implied volume/month |
| ----------------- | --------: | ------------------ | -------------------: |
| Cerebras Code Max |      $200 | 120M/day × 30      |                 3.6B |
| Cerebras Code Pro |       $50 | 24M/day × 30       |                 720M |
| Z.ai GLM Max      |      $168 | 15–30× fee at $2/M |           1.26–2.52B |
| Z.ai GLM Pro      |       $80 | 15–30× fee at $2/M |            600M–1.2B |

Z.ai's [15–30× claim](https://docs.z.ai/devpack/notice/usage-revision)
uses API value. The conversion above assumes GLM-5.3 with 80% fresh input
and 20% output. At that mix GLM-4.7 cost $0.92/M, implying ~$3,312 and
~$662/month for the two Cerebras tiers. The cached workload below gives
very different values.

#### How many tasks does a plan actually buy

The [August CSV](../../docs/artificial_analysis/cited_models_2026_08_23.csv)
derives tokens per benchmark attempt from the four cost and price pairs
(fresh input, cache reads, cache writes, output). Its output estimate
matched AA's published output count on every checked model. These averages
exclude retries for failed tasks.

| Model                   | Tokens/task | Cache reads | API $/task | Effective $/M | Agentic |
| ----------------------- | ----------: | ----------: | ---------: | ------------: | ------: |
| Claude Opus 5 (medium)  |     454,754 |       92.0% |     0.7243 |        1.5927 |    50.4 |
| GPT-5.6 Luna (max)      |     805,382 |       95.7% |     0.0471 |        0.0585 |    46.9 |
| Kimi K3 (max)           |     934,054 |       92.5% |     0.8375 |        0.8966 |    54.3 |
| MiniMax-M3              |   1,427,640 |       94.4% |     0.1387 |        0.0972 |    36.1 |
| Gemini 3.7 Flash (high) |   1,569,470 |       85.6% |     0.4022 |        0.2562 |    45.1 |
| GLM-5.3 (max)           |   1,696,267 |       96.2% |     0.6829 |        0.4026 |    59.1 |
| Claude Opus 5 (max)     |   1,862,866 |       95.9% |     2.3369 |        1.2544 |    59.2 |

These rows report 86–96% of input as cache reads. Replayed context can
consume a token allowance even at a steep API discount. GLM-4.7 and 38
other models in the full snapshot had [inconsistent cache accounting](../../docs/artificial_analysis/snapshot_2026_08_23.md).
GLM-4.7 recorded no read cost and 98.8% of input cost as writes.
Its aggregate $0.3586/attempt survives, but the CSV omits the split.

In a [June GLM-4.7 probe](../../openai_utils/zai/README.md#prompt-caching-and-rate-limits)
`cached_tokens` rose from 0 to 12,544 on the second call. The broken split
cannot support a per-token cost for this model.

##### Vendor claims and estimates

| Plan              | $/mo | Capacity      |    Tasks/mo |        **$/task** | API $/task | Subsidy |
| ----------------- | ---: | ------------- | ----------: | ----------------: | ---------: | ------: |
| Z.ai GLM Max      |  168 | vendor claim¹ | 3,690-7,380 | **0.0228-0.0455** |     0.6829 |  15-30x |
| Cerebras Code Max |  200 | 120M tok/day  |     ~2,100² |        **~0.095** |     0.3586 |     ~4x |
| Cerebras Code Pro |   50 | 24M tok/day   |       ~420² |        **~0.118** |     0.3586 |     ~3x |

¹ Z.ai's 15–30× claim at $0.6829/attempt. An earlier estimate used the
[May 7–10 sample](../../openai_utils/zai/README.md#account-and-usage-endpoints).
Only 333,868,066 of 665,031,733 tokens belonged to GLM-5.1. The sample
predates the June cache observations, July 30 switch to credits and
August 18 GLM-5.3 release. The models' AA cache shares differ (73.6%
vs 96.2%). Whether `tokensUsage` included replayed prefixes was unknown.

² The Cerebras estimate assumes a cap counting all replayed tokens and
~1.7M tokens/attempt. GLM-5.3 used 1,696,267. As a sensitivity check,
apply $0.12/M reads and $0.60/M fresh input to GLM-4.7's $0.3048 input
cost, using sibling cache shares of 73.6–96.2%. Adding output gives
1.26M–2.23M tokens/attempt or $0.16–0.28/M. Actual cache accounting
could move the estimate severalfold.

##### Where only requests are published

| Plan                |   $/mo | Requests/mo |
| ------------------- | -----: | ----------: |
| Synthetic Pack      |     30 |      72,000 |
| MiniMax Max         |     50 |     144,000 |
| Kimi Vivace         |    199 |     172,800 |
| Google AI Ultra     | 199.99 |      60,000 |
| Cursor Ultra        |    200 |      10,000 |
| GitHub Copilot Pro+ |     39 |       1,500 |

To convert these caps, measure calls per completed task and check the
tokens allowed per call. The benchmark mixes single-call questions
with multi-turn GDPval-AA, Terminal-Bench and τ³-Banking episodes.
Assuming a uniform 10–30 calls per task would distort the comparison.

#### Proxy traffic

Langfuse observations for the 30-day window reported as 2026-07-29 to
2026-08-28, with traffic on 26 days. The [LiteLLM proxy](../../cluster/k8s/litellm/app/)
saw `codex-claude`, in-cluster Codex runners, `public-coder-agent` and Haku.
It missed the workstation Codex CLI and direct Claude Code traffic.
The three GPT-5.6 routes used `cli-proxy-api`.

|                           |                    30-day window |
| ------------------------- | -------------------------------: |
| Calls with recorded usage |                           65,838 |
| **Total tokens**          |                       **13.72B** |
| — cache reads             |                   12.74B (92.8%) |
| — fresh input             |                             955M |
| Output tokens             |                            21.7M |
| **Fresh input : output**  |                       **44 : 1** |
| Total : output            |                          632 : 1 |
| Mean across active days   |                  528M tokens/day |
| Busiest single day        | 21,528 calls, 2.47B (2026-08-20) |

Which models, by volume:

| Model            | Total tokens | Share | Cache share | Tokens/call |
| ---------------- | -----------: | ----: | ----------: | ----------: |
| `gpt-5.6-sol`    |        6.45B | 47.0% |       95.0% |        235k |
| `gpt-5.6-luna`   |        4.03B | 29.4% |       88.0% |        205k |
| `gpt-5.6-terra`  |        2.33B | 17.0% |       94.7% |        219k |
| `glm-5.2`        |         853M |  6.2% |       98.1% |        199k |
| everything else¹ |         <51M |  0.4% |           — |           — |

¹ Gemini 3.5/3.7 Flash, Claude Sonnet 5 and 4.6, Haiku 4.5, embeddings, local
`gpt-oss:20b` — each under 0.3% of the total.

The three GPT-5.6 rows total **~12.81B tokens (93.4%)**. The full 13.72B
includes other providers. GLM-5.2 traffic stopped August 12. The last seven
active days averaged 1.44B tokens/day, but by August 27 and 28 the reported
counts had fallen to 170 and 324. Projecting either period to a month
would give a poor estimate.

- **Counting tokens.** Per-observation ClickHouse `usageDetails` supplied
  `input_cached_tokens`, missing from the aggregate API. The recorded
  identity was fresh input + cached input + output = total. Use each
  component's own rate for hypothetical API spend. The earlier 12–111×
  savings estimate assumed users would buy the same volume at list prices.
  Keep hypothetical spend separate from Langfuse's actual `totalCost`.
- **Comparing sources.** Match account, dates, time zone, models and token
  definitions before subtracting proxy usage from
  [Codex daily totals](../../dashboard/aiquota/README.md#history-endpoints).
  A negative difference calls for checking coverage and double counting.
  Claude Code's `~/.claude/projects/<project>/<session>.jsonl` covers one
  machine. Check [telemetry](../../devinfra/claude/README.md#claude-code-telemetry)
  or [archived sessions](../../devinfra/claude/session_export/README.md)
  for web usage.

#### Weekly quota calibration

[August–September polls](../../dashboard/aiquota/README.md#gauge-resolution)
had whole-point resolution. A rise of X points for N tokens gives a crude
linear estimate of 100N/X tokens per week at the same mix. Resets, paid
usage and changing cache, model and effort mix can invalidate it.

The [October 31 run](weekly_capacity_estimates_2026-10-31.md) fit Claude
and Codex gauges separately, including a separate Fable gauge. Each row
assumes a single model consumes a full gauge. Never add rows sharing a
budget. See [fit, coverage and sensitivity](usage_quota.md#interpretation).
No observed call count here identifies completed tasks per subscription.

### API pricing (per 1M tokens, 2026-08)

| Model                | Input                | Output                 | Notes                                         |
| -------------------- | -------------------- | ---------------------- | --------------------------------------------- |
| Claude Fable 5       | $10.00               | $50.00                 | 1M context                                    |
| Claude Opus 5        | $5.00                | $25.00                 | 1M context                                    |
| Claude Sonnet 5      | $3.00 ($2.00 intro¹) | $15.00 ($10.00 intro¹) | 1M context                                    |
| Claude Haiku 4.5     | $1.00                | $5.00                  | 200K context                                  |
| GPT-5.6 Sol          | $5.00                | $30.00                 | snapshot value; $4.00/$20.00 as of 2026-08-28 |
| Kimi K3              | $3.00                | $15.00                 | cache hit $0.30; flat across 1M context       |
| Grok 4.6             | $2.00                | $6.00                  | $4.00/$12.00 once prompt ≥200K; cached $0.50  |
| Qwen3.8-Max          | $2.00                | $6.00                  | flat, since 2026-08-03                        |
| GLM-5.3              | $1.40                | $4.40                  | same rate as GLM-5.2                          |
| Gemma 4 31B          | $0.99                | $1.49                  | via Cerebras on OpenRouter; **131K** served³  |
| Gemini 3.7 Flash     | $0.75                | $3.75                  | promo; doubles 2027-01-01                     |
| DeepSeek V4-Pro 0813 | $0.66                | $1.98                  | off-peak; $1.32/$3.96 peak²                   |
| gpt-oss-120b         | $0.35                | $0.75                  | via Cerebras on OpenRouter; 131K context      |
| MiniMax M2.7         | $0.30                | $1.20                  | 205K context                                  |

¹ Sonnet 5 introductory rate runs through 2026-08-31.
² DeepSeek peak hours are 01:00–04:00 and 06:00–10:00 UTC.
³ OpenRouter advertises Gemma 4 31B's native 262K, but Cerebras's own model page serves it at [65K free / 131K paid](https://inference-docs.cerebras.ai/models/gemma-4-31b). The served window is the one that binds.

### Subscription comparison

Throughput figures are order-of-magnitude. Treat them as ±2× ranges.

| Plan                    |   $/mo | Quota shape                           | Burst | Models                            | Notes                                       |
| ----------------------- | -----: | ------------------------------------- | ----- | --------------------------------- | ------------------------------------------- |
| **Cerebras Code Pro**   |     50 | 24M tok/**day**, 1M TPM, 50 RPM       | ●●○   | GLM-4.7 only (index 34)           | Daily reset; 50 RPM is the fleet constraint |
| **Cerebras Code Max**   |    200 | 120M tok/**day**, 1.5M TPM, 120 RPM   | ●●○   | GLM-4.7 only (index 34)           | Best shape here; weakest model here         |
| **Z.ai GLM Lite**       |     18 | 10k credits/wk + 5h window            | ○○○   | GLM-5.3 / 5.2 / 5.1 / 4.7         | 3× peak multiplier on 5.3                   |
| **Z.ai GLM Pro**        |     80 | 60k credits/wk + 5h window            | ○○○   | same                              | Best raw throughput/$; worst failure mode   |
| **Z.ai GLM Max**        |    168 | 140k credits/wk + 5h window           | ○○○   | same                              | Top tier; 5h wall still hit by a fleet      |
| **Claude Max 20x**      |    200 | 5h + weekly (all-models + Sonnet)     | ●●○ ³ | Opus 5, Sonnet 5                  | Opus 5 default on Max since 2026-07-25      |
| **Claude Max 5x**       |    100 | same, 5×                              | ●●○ ³ | Opus 5, Sonnet 5                  | Half the capacity of 20x for half the price |
| **ChatGPT Pro ($200)**  |    200 | 5h windows, 20× Plus                  | ○○○   | GPT-5.6, o-series, Codex          | 250 deep research runs/mo, Sora, Operator   |
| **ChatGPT Pro ($100)**  |    100 | 5h windows, 5× Plus                   | ○○○   | GPT-5.6, GPT-5.4, o3-pro, Codex   | Added 2026-04-09                            |
| **Cursor Ultra**        |    200 | 10k requests/**month**                | ●●●   | Multi-frontier routing            | Cursor-bound                                |
| **GitHub Copilot Pro+** |     39 | 1.5k premium requests/**month**       | ●●●   | Multi-frontier routing            | IDE/CLI-bound                               |
| **MiniMax Max**         |     50 | 1000 prompts/5h                       | ○○○   | M3, M2.7                          | Cheap, index ~50 tier                       |
| **Kimi Allegretto**     |   ¥199 | 5h + weekly                           | ○○○   | K3, K2.7                          | K3 is index 60; ¥699 tier adds 1M context   |
| **Qwen Standard**       |   ¥139 | 3k credits/5h, 10k/wk                 | ○○○   | Qwen3.8-Max, DeepSeek-V4-Pro, GLM | Multi-vendor routing                        |
| **Synthetic**           |     30 | 500 req/5h + weekly, 1 concur/model   | ○○○   | Kimi K3, GLM-5.2, Qwen3.8         | Claude Code drop-in; ~1 agent of volume     |
| **Featherless Scale**   |    75+ | unlimited tokens, 8 concurrency units | ●●○   | 30k+ open weights                 | 70B-class costs 4 units/request             |
| **Chutes Pro**          |      3 | 5x PAYGO value, hybrid billing        | ●●○   | Open weights                      | Subscription buys priority, not capacity    |
| **DeepSeek API**        | pay-go | none                                  | ●●●   | V4-Pro 0813, V4-Flash             | Cheapest frontier-adjacent tokens anywhere  |

³ Claude's own windows are 5h + weekly. Extra-usage credits remove the ceiling on demand, but at list API rates — availability, not capacity. Rated ●●○ on that basis, not ●●●.

### August comparison by agentic score

Costs below are per benchmark attempt. Subscription rows assume full
utilization and the conversion assumptions above. “None” indicates no
subscription lockout in this comparison. API rate limits still apply.

| Option                      |       $/task | Agentic | Coding |   Agentic/$ | Failure mode         |
| --------------------------- | -----------: | ------: | -----: | ----------: | -------------------- |
| **Luna (high), API**        |       0.0216 |    41.0 |   63.3 |       1,900 | none                 |
| **Z.ai GLM Max plan**       | 0.023-0.046¹ |    59.1 |   74.8 | 1,300-2,600 | 5h + weekly, 3x peak |
| **Luna (max), API**         |       0.0471 |    46.9 |   71.5 |         996 | none                 |
| Cerebras Code Max (imputed) |       ~0.095 |    26.2 |   45.3 |         276 | daily reset          |
| Cerebras Code Pro (imputed) |       ~0.118 |    26.2 |   45.3 |         222 | daily reset          |
| Gemini 3.7 Flash (med), API |       0.2629 |    45.1 |   71.5 |         172 | none                 |
| GLM-5.3 (max), API          |       0.6829 |    59.1 |   74.8 |          87 | none                 |
| Grok 4.6 (medium), API      |       0.6679 |    56.3 |   74.4 |          84 | none                 |
| Opus 5 (medium), API        |       0.7243 |    50.4 |   74.3 |          70 | none                 |
| Opus 5 (max), API           |       2.3369 |    59.2 |   78.0 |          25 | none                 |

¹ Vendor claim at full utilization. The request-based plans lack a comparable
calls-per-task estimate. Even the API rows omit retries after failures, supervision
and any change in task mix when prices change.

#### Break-even

At August prices, a $168 GLM Max month would have to cover at least
`ceil(168 / API cost per attempt)` equivalent attempts to match metered cost.

| API alternative | Cost per attempt | Attempts/month to break even |
| --------------- | ---------------: | ---------------------------: |
| GLM-5.3 max     |          $0.6829 |                          247 |
| Luna max        |          $0.0471 |                        3,567 |
| Luna high       |          $0.0216 |                        7,778 |

Z.ai's claimed 15–30× value implies ~3,690–7,380 attempts at GLM-5.3
prices. Matching Luna max would require **48–97%** of that capacity.
Luna high would require more than the claimed range. At 25% utilization
the plan's implied rate quadruples. The five-hour limit interrupted the
fleet for up to 3.7 hours in the recorded example. Actual usable volume,
retry rate and task quality remain unknown.

### August routing options

These options reflect the August model menu. Recheck terms, prices,
data boundaries and [binding windows](../../dashboard/aiquota/README.md)
before testing on current work.

- **Bulk coding.** Trial Luna first on tasks with cheap correctness checks.
  For harder work the next candidates were Grok 4.6 medium and GLM-5.3
  max at roughly 14× Luna max's attempt cost. Restrict GLM trials to
  public code and non-sensitive inputs. Compare completed work and
  review time over a representative week.
- **GLM overflow.** [The two Z.ai endpoints](../../openai_utils/zai/README.md#endpoints)
  used separate meters on one key. A fallback from the Coding Plan
  (`https://api.z.ai/api/coding/paas/v4`) to metered traffic
  (`https://api.z.ai/api/paas/v4`) needs exhaustion detection, safe
  resumption and a spending cap. The study priced the fallback at $1.40/$4.40
  per million input/output tokens.
- **Claude.** For asynchronous work the Batch rate was half list ($2.50/$12.50
  for Opus 5). Extra usage at list rates needed a hard cap. Dropping
  Opus 5 from max to medium cut modeled API cost by 69%. Measure its effect
  on weekly burn separately.
- **Burst limits.** [Google AI Ultra](https://gemini.google/subscriptions/)
  offered 2,000 CLI requests/day and 120 RPM in this survey
  ([user reports](https://github.com/google-gemini/gemini-cli/issues/12859)).
  At the planning assumption of 10–20 RPM per agent, ten agents would
  request 100–200 RPM. Whether the $100 Cloud credit covered Vertex usage
  independently remained open. Synthetic's 500 requests/5h fit roughly one
  agent in the original estimate. Check Kimi and Qwen's short windows too.
- **Other options.** Cerebras Code's GLM-4.7 suited mechanically checked work.
  SuperGrok Heavy ($300) competed against a $2/$6 API. Cursor Ultra and
  Copilot Pro+ added IDE integration outside this workflow, Perplexity Max
  targeted search. Exclude resale offers where account access is at risk.

### TOS notes

- **Z.ai / Kimi / Qwen coding plans**: Anthropic-compatible endpoints and agent-harness integration are the documented, marketed use case.
- **DeepSeek**: standard pay-per-token API, no agent restrictions.
- **ChatGPT Pro (Codex)**: a single-user personal agent on your own subscription is documented functionality — OpenAI ships "Sign in with ChatGPT" OAuth and lists `codex exec`, the Codex SDK, and scriptable workflows as Plus/Pro features. The [Terms of Use](https://openai.com/policies/row-terms-of-use/) prohibit resale, powering third-party **services**, **multi-user** apps, and programmatic **extraction**. Gray area: "Codex access tokens for trusted automation" are gated to Business/Enterprise, so unattended automation is nudged toward enterprise tokens.
- **Claude Max**: use through Claude Code (first-party). Piping the Max consumer endpoint into _other_ third-party harnesses violates Anthropic's TOS — use the API for that. Extra-usage credits and the Agent SDK pool are the sanctioned paths for overflow and unattended work respectively.
- **GitHub Copilot**: bound to Copilot clients. No raw API key for harness reuse.

### Caveats

- **Index/$ flatters cheap models, and the dataset proves it rather than merely suggesting it.** AA's cost per task is one attempt, priced whether or not it succeeded — the eval prompt set goes out once regardless of score. A failed task costs a retry plus the operator attention to notice, and none of that is in the figure. Weight the frontier position, not the ratio.
- **AA cost-per-task is API pricing.** It does not model subscription quotas, and a plan's effective rate can beat or trail it by several times depending on saturation.
- **Token-pool figures assume saturation.** No one sustains 24M tokens/day every day; the tokens-per-dollar column is a ceiling, not an expectation, and the realized multiple depends entirely on how much load actually moves to the new plan.
- **Per-agent request and burn rates here are estimates.** The 10-20 RPM per agent behind the Cerebras arithmetic is a planning number, not a measurement, and it swings with task shape, context size, and endpoint speed. Measure a real fleet-hour before sizing a plan on it.
- **A plan's served context window is not the model's native window.** Subscriptions rarely state it: Cerebras Code documents none for GLM-4.7, whose native window is 200K, while every Cerebras figure that is published is 131K. Confirm the served window before sizing agent context on a plan.
- **Benchmarks proxy for the loop, badly.** Index scores say little about tool-call reliability, long-context coherence, or structured-output discipline — the properties that actually decide whether an agent run completes. GLM-4.7 is a case in point: index 34 overall, but Cerebras cites it as #1 on the Berkeley Function Calling Leaderboard, and tool-call reliability is what governs whether a fleet run finishes.
- **The committed index data is a 2026-08-23 snapshot.** AA re-scores on new releases and index revisions, and models are added weekly. Re-fetch before treating any ranking here as current; the refresh recipe is in <../../docs/artificial_analysis/README.md>.
- **Quotas drift fast.** Z.ai re-tiered twice in 2026; OpenAI added a $100 Pro tier in April; Gemini CLI quotas change without notice. Re-check before committing.
- **Jurisdiction is a per-workload boundary, not a vendor verdict.** Z.ai, DeepSeek, Moonshot, Alibaba and MiniMax are all PRC-jurisdiction; Z.ai has been US Entity-Listed since Jan 2025, and their APIs carry no-train/no-store clauses but no anti-government-request carveout. That disqualifies them for anything confidential and is irrelevant for anything already public — so the question is which repo the work is in, not which vendor is cheapest. Route by workload: public repositories to the cheap tier, private code and anything touching credentials to the first-party subscriptions. A blanket reading of this caveat silently removes the entire cheap tier from consideration, which is the wrong answer for a workload that is mostly open source.
- **AA prices peak-rate models at their peak rate.** DeepSeek V4-Pro 0813's $1.32/$3.96 in the committed data is the peak tariff; off-peak halves it, and any cost-per-task or Index/$ figure for a DeepSeek row is correspondingly a ceiling. Comparisons that straddle a peak-priced and a flat-priced vendor need this checked before the ratio means anything.
- **Peak-hour multipliers are easy to miss** in both directions: Z.ai's 3× peak on GLM-5.3 (14:00–18:00 SGT) and DeepSeek's 2× peak (01:00–04:00, 06:00–10:00 UTC) can double or triple an expected bill.

### Sources

#### Cost-per-intelligence analysis

- <../../docs/artificial_analysis/cited_models_2026_08_23.csv> — **the rows behind every per-model index and cost-per-task figure quoted here** (53 rows, 24 models, from a 169-model snapshot fetched 2026-08-23); provenance, the full-population recipe and why only the cited rows are committed: <../../docs/artificial_analysis/README.md>
- [Artificial Analysis](https://artificialanalysis.ai/) — Intelligence Index vs. Cost per Task chart with Pareto frontier
- [AA Intelligence Index v4.1.1](https://artificialanalysis.ai/evaluations/artificial-analysis-intelligence-index) — index composition
- [AA model leaderboard](https://artificialanalysis.ai/leaderboards/models) — per-effort scores and cost per task
- [AA GLM-4.7 vs gpt-oss-120b](https://artificialanalysis.ai/models/comparisons/glm-4-7-vs-gpt-oss-120b) — index 34 vs 24
- [AA Gemma 4 31B vs gpt-oss-120b](https://artificialanalysis.ai/models/comparisons/gemma-4-31b-vs-gpt-oss-120b) — index 30 vs 24
- [BenchLM AA leaderboard mirror](https://benchlm.ai/benchmarks/artificialanalysis)

#### Quota structures and rate limits

- [Z.ai plan update announcement](https://docs.z.ai/devpack/notice/usage-revision) — 2026-07-30 credits migration, peak multipliers
- [Anthropic: what is the Max plan](https://support.claude.com/en/articles/11049741-what-is-the-max-plan)
- [Claude extra usage: three billing pools](https://agentshortlist.com/articles/claude-extra-usage)
- [Claude usage limits timeline](https://explainx.ai/blog/claude-usage-limits-2026-timeline-explained)
- [Cerebras Code](https://www.cerebras.ai/code) — plan tiers and model menu
- [Cerebras Code FAQ](https://support.cerebras.net/articles/9996007307-cerebras-code-faq) — published RPM/RPS/TPM/day limits per plan
- [Cerebras model catalog](https://inference-docs.cerebras.ai/models/overview) — public-endpoint models
- [Cerebras on OpenRouter](https://openrouter.ai/provider/cerebras) — served models and per-token pricing
- [Down and out with Cerebras Code (InfoWorld)](https://www.infoworld.com/article/4055909/down-and-out-with-cerebras-code.html) — critical field report on throughput and 429s
- [Coding plan comparison](https://codingplan.org/en), [AI deals roundup](https://tokenmonopoly.com/ai-deals)
- [ChatGPT subscription tiers](https://www.aipricing.guru/chatgpt-subscription-pricing/)

#### Model pricing and benchmarks

- [GLM-5.3 API pricing](https://venturebeat.com/technology/glm-5-3-hits-the-api-at-1-4-4-4-per-million-tokens), [GLM-5.3 vs Claude Opus 5](https://codingfleet.com/blog/glm-5-3-vs-claude-opus-5/), [GLM-5.3 benchmarks](https://atoms.dev/blog/glm-5-3-benchmarks-api-coding-open-weights)
- [DeepSeek pricing](https://deepseek.ai/pricing), [V4-Pro-0813 rates](https://benchlm.ai/deepseek/api-pricing)
- [Kimi K3 pricing](https://benchlm.ai/moonshot/api-pricing)
- [OpenAI API pricing](https://benchlm.ai/openai/api-pricing), [GPT-5.6 price-performance](https://openai.com/index/advancing-the-price-performance-frontier-with-gpt-5-6/)
- [xAI API pricing](https://benchlm.ai/xai/api-pricing)
- [Gemini pricing](https://felloai.com/gemini-pricing/)

#### Z.ai company / risk

- [Z.ai Wikipedia](https://en.wikipedia.org/wiki/Z.ai), [Entity List addition (SCMP)](https://www.scmp.com/tech/tech-war/article/3295002/tech-war-us-adds-chinese-ai-unicorn-zhipu-trade-blacklist-bidens-exit)
- [Z.ai Terms of Use](https://docs.z.ai/legal-agreement/terms-of-use)
