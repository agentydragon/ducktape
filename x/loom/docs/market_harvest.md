# Market source survey and harvest contract

Source observations are from the June 2026 survey, with Kalshi historical API
and Metaculus access rechecked on 2026-10-28. Counts and endpoint behavior are
dated evidence, not current API guarantees. Bulk harvesting and the contract
below remain unimplemented; the gym currently has a hand-curated Manifold
starter panel in `x/loom/gym/market_seed_tasks.py`.

## Source survey

| Source        | Observed access and history                                                              | Role and remaining uncertainty                                       |
| ------------- | ---------------------------------------------------------------------------------------- | -------------------------------------------------------------------- |
| Manifold      | Keyless API and 2024-07-06 bulk dump; dated bets and comments                            | Main backfill; strongest quality filtering burden                    |
| Polymarket    | Keyless Gamma/CLOB/data APIs; market metadata since 2020, CLOB prices from about 2023-Q2 | Main source from 2024-07 onward; old-market price history is missing |
| Kalshi        | Keyless live and historical trade APIs                                                   | Candidate backfill and forward capture; historical yield unknown     |
| Metaculus     | Anonymous reads returned 403; a default account was restricted                           | Deferred until project-level data access is granted                  |
| ForecastBench | Public CC BY-SA 4.0 GitHub datasets from 2024-07                                         | Cross-check and supplemental tasks, not dossier source               |

### Manifold

Observed keyless v0 endpoints at `https://api.manifold.markets/v0/`:

- `/markets?limit=1000&before=<id>`: cursor-paged market discovery;
  `/search-markets` supports resolved and binary filters and liquidity sort.
- `/market/{id}`: current description, `groupSlugs`, resolution and timestamps.
- `/bets?contractId=...&limit=1000&before=<betId>`: newest-first history with
  `createdTime`, `probBefore`, `probAfter`, amount, outcome and redemption flag.
- `/comments?contractId=...`: dated comments.

The June 2026 survey HEAD-checked three Firebase ZIPs linked from
[Manifold's data page](https://docs.manifold.markets/data):
`manifold-dump-bets-04072024`, `manifold-contracts-20240706`, and
`manifold-comments-20240706` (about 1014 MB, 91 MB and 133 MB). The contract
dump was downloaded and parsed in full. Its license permits personal,
academic and non-commercial use; commercial use, including commercial AI
training, requires a license from `data@manifold.markets`. The survey recorded
the dump under `s3://loom-gym/harvest/raw/manifold-20240706/` with a README and
checksums; the object inventory has not been rechecked here.

Measured from the contract dump:

- 130,091 contracts through 2024-07-06: 100,325 binary and 22,672
  multiple-choice; the remainder were polls, numeric markets and other types.
- 67,223 resolved binary markets: 33,238 NO, 26,781 YES, 5,811 CANCEL (8.6%)
  and 1,393 MKT (2.1%).
- Resolved YES/NO markets with at least 10 / 20 / 50 / 100 unique bettors:
  37,110 / 15,815 / about 4,000 / about 1,300.
- Resolution year counts: 2022: 7,942; 2023: 38,458; 2024 H1: 20,810.
- At least-20-bettor YES/NO markets still open at candidate anchors:
  886 (2022-10-01), 2,200 (2023-01-01), 3,678 (2023-07-01), 4,005
  (2024-01-01). The 619 at 2024-06-01 is censored by the dump boundary.
- Created-to-resolved lifetime p10 / p50 / p90: 3.3 / 47 / 347 days.

Price and comment reconstruction was checked end-to-end on
`a3k1RgxAVYiAU1qeA5Su`, “January 2024: Will Bitcoin hit $50,000?” (resolved
NO): 1,092 bets over two pages; the last `probAfter` before 2024-01-15
00:00 UTC was 0.139; 8 of 10 comments preceded the cutoff. The survey saw no
throttling over about 25 requests; the documented limit was 500 requests per
minute per IP.

Quality caveats observed in the dump and high-liquidity sample:

- Drop CANCEL and MKT outcomes. Creator-resolved, personal, joke, meta and
  Manifold-about-Manifold markets remain common at high liquidity.
- Descriptions can change after creation; the API exposes current text and
  `lastUpdatedTime`, not edit history. For `as_of` through 2024-07, the dump
  offers a dated text snapshot but does not solve later API-era edits.
- Near-duplicate questions across creators are common.

### Polymarket

Observed keyless APIs:

- Gamma: `https://gamma-api.polymarket.com`; CLOB:
  `https://clob.polymarket.com`; data API: `https://data-api.polymarket.com`.
- Gamma `GET /markets?closed=true...` provides `question`, `description`, outcomes, token IDs,
  event membership, volume, close time and resolution fields. Filters checked
  included end-date range, minimum volume and volume ordering. `limit`
  silently capped at 100; offset paging failed above 10,000, so
  `/markets/keyset` was verified from market ID 12 (2020) onward.
- Gamma `GET /events?closed=true...` groups event legs. Event 903193, “Presidential
  Election Winner 2024,” had 17 legs, `negRisk: true` and 142,827 comments.
- CLOB `GET /prices-history?market=<clobTokenId>` accepts `startTs` / `endTs` or
  `interval=max`, plus minute-based `fidelity`. Daily Trump-2024 YES history
  returned 0.615 on 2024-07-01; max-interval history had 307 points from
  2024-01-05 through 2024-11-06.
- Gamma `GET /comments?parent_entity_type=Event&parent_entity_id=<id>` returned
  dated event comments. Data API `GET /trades?market=<conditionId>` and
  `/holders` returned keyless individual trades and holder data.

The CLOB history boundary is important: high-volume 2022 markets, including
market 245033 (“Will $ETH be above $2,000 on May 27?”, about $800k volume),
and November 2022 midterm markets returned no price points. A May 2023
Erdoğan market (about $4.8M volume) returned full history. AMM-era prices
would require an on-chain source and were not pursued. Market metadata reaches
2020, but price-as-of is available only from roughly 2023-Q2.

The survey paged closed markets ending in each month with volume at least
$10k: 32 (2022-10), 47 (2023-06), 930 (2024-08), 4,520 (2025-06), and 6,100+
(2026-04, count capped). Pre-2024 supply was thin. Later markets included
many short sports and five-minute crypto markets; the 2024-08 top-100 volume
sample had 88 non-sports and 12 sports. No throttling was seen over about 350
Gamma, CLOB and data-API requests; no public read limit was found in the
survey.

Quality caveats:

- Use resolved UMA status; disputes may clarify criteria during a market's
  life, and current descriptions do not expose edit history.
- Deduplicate `[Single Market]` copies of event legs by condition/event.
- `volumeNum` is lifetime data and may select harvest candidates, but must
  not enter a contestant dossier. Recompute as-of volume from dated trades.
- Five-minute crypto and daily sports markets are low-value gym tasks; a
  lifetime floor removes much of this noise.

### Kalshi

The June 2026 live API survey used
`https://api.elections.kalshi.com/trade-api/v2/`: settled market pages with
`result`, `rules_primary`, title/subtitle, open/close times and volume, plus
series metadata and daily candlesticks (`yes_bid`, `yes_ask`, last-trade
price, volume and open interest).

The sampled live paths were `/markets?status=settled&limit=1000`,
`/series?category=Economics` and
`/series/{series}/markets/{ticker}/candlesticks?start_ts=&end_ts=&period_interval=1440`.

The June live `/markets` sweep found only 68 settled markets closing before
2025-07-01 (8 in 2024-05 and 60 in 2024-10); old ticker
`FED-23DEC-T5.50` returned `not_found`. That was live-endpoint coverage, not
the full catalog. Kalshi documents a separate
[historical API](https://docs.kalshi.com/getting_started/historical_data).
On 2026-10-28, keyless historical reads returned HTTP 200 for
`FED-23DEC-T5.50` (created 2022-11-02, closed 2023-12-13) and 18 daily candles
in a November–December 2023 sample. `CPI-22DEC-A0.1` still returned 404.
This verifies some old coverage, not completeness or task yield. Historical
market-list docs expose ticker, event and series filters but no close-time
filter; a coverage sweep must page and filter dates client-side.
The documented detail paths are `/historical/markets/{ticker}` and
`/historical/markets/{ticker}/candlesticks`.

Other June live-API observations: the latest 1,000 settled markets were all
`KXMVE*` sports parlays; series/category filtering is required. Old series
tickers were mass-renamed to `KX*` (`RHGOLD-24-Q1` joined to `KXRHGOLD` via
event metadata). Combining `min_close_ts` and `max_close_ts` returned no rows,
so date windows must be applied client-side. `kalshi.com` web pages returned
429 from datacenter IPs; the API did not throttle during about 100 requests.
The planned filter excludes `KXMVE*` and sub-daily series.

### Metaculus and secondary sources

Keyless `GET /api/posts/?statuses=resolved...` and legacy
`GET /api2/questions/...` returned 403 (“The API is only available to
authenticated users”), including single-question reads. The
[API access policy](https://www.metaculus.com/api/) also described default
account restrictions on closed-question text, resolutions and community
prediction history. A free token alone was not shown to provide this harvest's
needed data. Revisit after a project grant; do not design around it yet.

- [ForecastBench datasets](https://github.com/forecastingresearch/forecastbench-datasets),
  CC BY-SA 4.0: the checked 2026-06-07 set had 500 questions with freeze time
  and crowd value. Its source mix was 74 Manifold, 73 Metaculus, 73 Polymarket,
  30 Infer and 250 dataset-derived questions (ACLED, DBnomics, FRED,
  Wikipedia and yfinance). Resolution files were in the same repository.
  Use for pipeline cross-checks, resolution review and a second crowd baseline;
  it does not supply dossiers. Raw GitHub fetches worked; anonymous REST API
  requests were rate-limited from datacenter IPs.
- Good Judgment / GJOpen had no public API or export in the survey. The
  2011–2015 IARPA ACE / GJP archive predates all registry-model cutoffs, so it
  is inadmissible for LLM contestants; the classical series family already
  has unlimited tasks.
- Autocast was a stale (2022) Metaculus/GJOpen-derived dataset with unclear
  redistribution licensing; prefer first-party harvests.

The survey recorded Polymarket and Kalshi as read-only public API sources
under their standard platform terms; it did not record a terms review. Check
current terms before storing or redistributing those data.

## Task and snapshot contract

This is the proposed bulk-harvest contract, not current gym behavior. Existing
`Task` and series dossier behavior live in `x/loom/gym/task.py` and
`x/loom/gym/dossier.py`.

| Source shape                        | Planned task                                                 |
| ----------------------------------- | ------------------------------------------------------------ |
| Manifold resolved binary            | `BinaryQuestion`; YES/NO outcome                             |
| Manifold sum-to-one multiple choice | Unordered `CategoricalQuestion`; winning answer              |
| Manifold choose-multiple            | One binary task per independent answer                       |
| Polymarket standalone binary        | `BinaryQuestion`; resolved `outcomePrices`                   |
| Polymarket `negRisk` event          | One categorical task for event legs, not one task per leg    |
| Kalshi binary                       | `BinaryQuestion`; `result`                                   |
| Kalshi threshold ladder             | Ordered `CategoricalQuestion` for ranked probability scoring |

Do not mint scalar tasks from markets; the series family already covers scalar
tasks. Exclude Manifold CANCEL/MKT, unresolved markets and Polymarket markets
whose UMA resolution status is not `resolved`. Question text is the title plus
verbatim criterion (`textDescription`, Gamma `description` or Kalshi
`rules_primary`) with the existing “As of {as_of} …” convention. Record
platform, market ID and resolution timestamp in `outcome_source`.

### Dates, admissibility and dossiers

- Use the same quarterly, later monthly, calendar grid as series tasks. Mint
  only for `createdTime < as_of < min(closeTime, resolutionTime)`; cap at two
  or three snapshots per market. Keep `market_id` and `as_of` as analysis
  clusters. Apply `assert_admissible(model, as_of)` unchanged.
- For market dossiers, a date `D` means every item timestamp is strictly
  `< D 00:00 UTC`; price is the last trade strictly before midnight. Require
  an existing pre-cutoff trade, price in `[0.03, 0.97]`, and market open at
  least seven days before the snapshot. Trade-count threshold `N` remains a
  tuning parameter. Requiring `as_of < resolutionTime` creates selection on
  future resolution; it affects task selection, not contestant inputs, and
  should be reported.
- Proposed files and cutoff sources:

  | File                | Content                                          | Guard                                                 |
  | ------------------- | ------------------------------------------------ | ----------------------------------------------------- |
  | `question.txt`      | Title, verbatim criterion, close date            | Creation-time text; description-edit caveat below     |
  | `price_history.csv` | Daily date/probability through `as_of` exclusive | Dated bets/candles `< as_of`                          |
  | `market_price.txt`  | Price-as-of crowd baseline                       | Last trade `< as_of`                                  |
  | `comments.md`       | Anonymized comments                              | Per-comment `createdTime < as_of`                     |
  | `meta.txt`          | Platform, age, pre-cutoff trade/bettor count     | Recompute from dated trades; never use lifetime count |

- Require a timestamp on every dossier input; reject undated material.
  Resolution fields (`resolution`, `resolutionTime`, `outcomePrices`, `result`,
  `closedTime`, lifetime volume) never enter dossiers. Add a check for ISO
  dates and epoch milliseconds after `as_of`.
- Description edits after `as_of` cannot be detected from current Manifold or
  Polymarket API text. For Manifold snapshots through 2024-07, prefer the
  2024-07-06 dump text; flag `lastUpdatedTime > as_of`. Polymarket UMA
  clarifications are a residual wording risk, not assumed leak-free.
- Linked articles are deferred to a later version: only URLs present in
  pre-cutoff text qualify, and their content must come from a Wayback snapshot
  no later than `as_of`.
- Planned market-price behavior is dual-use: visible to contestants by
  default and used as the paired crowd baseline; also run a no-price ablation.
  Current hand-curated seed records store `prob_at_as_of` only as a hidden
  reference baseline.
- The current Inspect harness exposes dossier entries as `/data` files through
  `Sample.files`; future market dossiers should use that same boundary.

### Quality filters

Apply cheap filters first and record every rejection reason. The cutoffs below
are starting points; tune them on a hand-labeled sample before treating yield
estimates as reliable.

1. Mechanical: Manifold YES/NO or clean categorical resolution, at least 20
   unique bettors (15,815 pass in the dump), about 1,000 mana volume and
   14-day lifetime; Polymarket at least $10k volume, seven-day lifetime,
   resolved UMA status, and event-level dedup; Kalshi excludes `KXMVE*` and
   sub-daily series, applies volume floor and curated categories after joining
   event to series.
2. Manifold self-resolving/personal/joke filters: combine creator/resolver
   equality with title matches such as `will i`, `my ` and `@creatorUsername`,
   personal `groupSlugs` (`personal-goals`, `fun`, `selfresolving`,
   `manifold-*`) and creator share of volume above a tuned threshold. Hand-label
   several hundred; the survey estimated 30–50% attrition from the 20-bettor
   pool.
3. Criterion clarity: require explicit, resolvable text; calibrate a batched
   LLM rubric (“could two reasonable people disagree on what resolves YES?”)
   against the labeled sample and cache verdicts with raw data.
4. Cross-platform and within-platform near-duplicate clustering by title plus
   criterion within resolution quarter; keep one representative per cluster
   and `as_of` (most liquid listing), or retain `cluster_id` for down-weighting.
5. Optional topic caps per `as_of` cohort after the main filters (for example,
   AI timelines on Manifold or US politics on Polymarket).

### Yield estimates from the survey

These are extrapolations, not measured harvest outputs. They assume the
calendar grid, at most two or three snapshots per market, and about 50%
survival through filters 2–4.

- For `as_of >= 2022-10-01`, Manifold dump counts were 886 open markets at
  2022-10 and about 4,000 at 2024-01. The estimated result was 15–25k
  pre-filter snapshots and 8–12k tasks through 2024-07, plus later API data.
  Polymarket was estimated to add 0.5–1k. Many tasks still collapse to tens
  of independent clusters; topic diversity is the gain over series tasks.
- For `as_of >= 2024-07-01`, Polymarket had 930 eligible closed markets in
  2024-08 and 4,520 in 2025-06 before task filters. At an estimated 10–25%
  after sports/crypto/lifetime filtering, the projection was 3–8k markets and
  5–10k tasks. Manifold's later monthly yield and Kalshi historical yield were
  not measured.
- The original estimate described roughly two orders of magnitude above about
  100 admissible tasks per model. Recompute this from actual harvested panels
  before using it as a result.

## Shared code and storage direction

Reuse `finance/scraper/market_mirror.py` and `finance/evidence/` for the
existing per-market snapshots and Manifold bet/comment history. The mirror
does not discover full catalogs or compute historical prices. Add only missing
discovery, historical-data and task-building paths; keep the gym itself
network-free. Existing market seed records also seed the Manifold mirror
roster.

The surveyed storage proposal uses append-only, sweep-dated raw data under
`s3://loom-gym/harvest/`, with normalized Parquet and versioned task/dossier
rebuilds. It reserves `runs/` and uses `harvest/`:

```text
s3://loom-gym/harvest/
  raw/manifold-20240706/*.json.zip
  raw/manifold/api/<sweep-date>/markets.jsonl.gz
  raw/polymarket/<sweep-date>/{markets,events}.jsonl.gz
  raw/polymarket/<sweep-date>/prices/<clobTokenId>.json
  raw/polymarket/<sweep-date>/comments/<eventId>.jsonl.gz
  raw/kalshi/<sweep-date>/...
  norm/v1/{markets,prices,comments}.parquet
  tasks/<mint-version>/{tasks.jsonl,dossiers/<task_id>/}
```

Keep raw source files immutable and rebuild normalized records and tasks when
filters change. Confirm the storage inventory and license note at the data
location before extending the store. Fetch Manifold bets/comments only for
survivors; the existing evidence mirror owns their per-market layout.

## Recheck pointers

- Manifold: `a3k1RgxAVYiAU1qeA5Su` (price/comment cutoff); `3xXvCL8aKO0n4ms5KEZq`
  (resolved binary sample); `ikSUiiNS8MwAI75RwEJf` (sum-to-one MC).
- Polymarket: market `253591`, condition
  `0xdd22472e552920b8438158ea7238bfadfa4f736aa4cee91a6b86c39ead110917`,
  event `903193` (history, comments and trades); `245033` (no AMM-era CLOB
  history).
- Kalshi: `KXUE-CAN26MAY-7.4` (daily candles), `RHGOLD-24-Q1-1.6` to
  `KXRHGOLD` (event/series join), `FED-23DEC-T5.50` (historical API) and
  `CPI-22DEC-A0.1` (historical 404).
- Metaculus: 403 on `/api/posts/?statuses=resolved` and `/api2/questions/8632/`.
- ForecastBench: `datasets/question_sets/2026-06-07-llm.json` (500 questions).
