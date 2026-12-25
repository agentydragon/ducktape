# Market task harvesting

## Current state

The gym has a 33-market hand-curated Manifold panel in
[`market_seed_tasks.py`](../gym/market_seed_tasks.py). Bulk, multi-source
harvesting and historical price reconstruction are not implemented. The dated
source survey, measured yields and proposed task/dossier contract live in
[`docs/market_harvest.md`](../docs/market_harvest.md).

## Goal and acceptance

Build a reproducible resolved-market task family from Manifold, Polymarket and
Kalshi. Keep ingestion outside the network-free gym. Store raw source data,
derive versioned records and dossiers, and record rejection reasons and task
counts for each filter.

- Start with Manifold's dated dump and API era; add Polymarket history from
  the CLOB era and measure Kalshi historical coverage before estimating yield.
- Mint binary and categorical tasks only from clean resolved outcomes. Keep
  `as_of` before close/resolution and apply `assert_admissible` to every model.
- Keep filters from the source contract: minimum activity and lifetime,
  exclude unresolved or ambiguous outcomes, remove personal/self-resolving and
  low-clarity Manifold questions, deduplicate market clusters, and report any
  topic caps. Calibrate soft filters on a labeled sample.
- Build each dossier only from individually timestamped pre-cutoff material.
  Resolution fields and lifetime volume stay out. Preserve the description
  edit caveat and report early-resolution selection bias. Reconstruct the
  crowd price from pre-cutoff trades and compare paired per-task deltas; the
  design proposes a contestant-visible price plus a no-price ablation, while
  the current seed panel keeps its reference price hidden.
- Verify model-window yields and clustering from actual output; survey-era
  estimates are assumptions, not acceptance evidence.

## Work sequence

1. **Manifold dump:** normalize the mirrored 2024-07-06 data, apply mechanical
   and self-resolving filters, mint a first panel and run a few hundred tasks
   with glm-4.5 and a llama-class model against the hidden/visible crowd
   baseline. Report intervals clustered by `as_of` and market ID.
2. **Polymarket:** keyset discovery, CLOB price history and dated comments for
   survivors; represent `negRisk` events as categorical tasks.
3. **Manifold API era:** discover post-dump markets and fetch bets/comments
   only for candidates that survive cheap filters.
4. **Kalshi:** sweep historical market coverage and candle availability;
   measure filtered yield before adding ongoing capture to the existing
   snapshot mirror.
5. **Filter calibration:** hand-label candidates, tune clarity and dedup,
   then publish rejection counts and actual yield by model window.

## Deferred

- Metaculus until a project grant provides closed-question data and dated
  community predictions.
- ForecastBench cross-check after a first harvest exists.
- Wayback-pinned linked articles and Polymarket AMM-era prices; both need
  separate correctness work.
