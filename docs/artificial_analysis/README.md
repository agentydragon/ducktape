# Artificial Analysis snapshots

[Artificial Analysis](https://artificialanalysis.ai/) ·
[Subscription comparison](../../x/ai_sub_value/subscription_comparison.md) ·
[Delegation costs](../agent_delegation/research.md#dated-model-costs-and-eval-anchors)

Keep only cited comparison rows. API access alone grants no redistribution
rights. Each reasoning setting has its own slug. Preserve blanks for absent
data and zeros for measured zeros. USD/task is the API list-price cost of
a benchmark-weighted index task. Do not infer success rates, subscription
quota or local runtime costs from it.

| CSV                                       | Rows | Use                                                                          |
| ----------------------------------------- | ---: | ---------------------------------------------------------------------------- |
| [2026-10-31](cited_models_2026_10_31.csv) |   18 | v5.0 high-effort comparison                                                  |
| [2026-10-14](cited_models_2026_10_14.csv) |   83 | v4.3.2 Rugged plot, including 23 estimated indices                           |
| [2026-09-24](cited_models_2026_09_24.csv) |   57 | v4.3.2 measured indices for routing                                          |
| [2026-08-23](cited_models_2026_08_23.csv) |   53 | [Historical population, cost legs and cache caveats](snapshot_2026_08_23.md) |

## Methodology breaks

- August used Terminal-Bench 2.1, September 4.0. September exposes only
  seven raw evaluations from the ten-evaluation suite, without August’s
  cost legs, token totals or coding and agentic indices.
- [v5](https://artificialanalysis.ai/articles/artificial-analysis-intelligence-index-v5)
  adds FrontierCode 2.0 and Terminal-Bench-Science, updates AA-Omniscience,
  HLE and CritPt, and removes GDPval-AA v2.1, SciCode and AA-LCR v1.1.
  Changes in scores or costs across suites cannot establish model progress.
  Record the [methodology](https://artificialanalysis.ai/methodology/intelligence-benchmarking)
  version at each refresh.
- October 31 uses each model page's highest listed reasoning setting.
  Exceptions to the common `max` label include Gemini Carbon/Argon and
  Mistral Large 4 (`high`), Grok 4.7 (`xhigh`). Muse Wonder Full had no
  public API task cost. `output_tokens_from_index_millions` is rounded
  output volume for the index run.

## Rugged candidates

Refresh the entire [plot cohort](../../local_llm/tools/rugged_plot/plot.py)
together. October 14 covers all 57 September slugs, 15 local candidate/effort
rows and the 11 `REFERENCES` in the plot. Use the CSV’s `source_url` for
model pages. Filter `intelligence_index_is_estimated == false` for measured
indices. The flag applies to the index, not necessarily every component.
October also adds GPQA Diamond, `terminalbench_hard` (distinct from
Terminal-Bench 4.0), retrieval date and version.

- Six local base models covered seven picker profiles at collection time.
  Gemma QAT and both E2B context profiles share their respective base-model
  results. Include Qwen3.5 4B for long context and Qwen3-Coder 30B-A3B for
  Colibri. TinyLlama 1.1B Chat and Qwen2.5-Coder 1.5B Instruct had no match.
- [Local measurements](../../local_llm/rugged/README.md) cover quantization,
  KV cache, runtime and usable context. The CSV describes external models
  and advertised context. Match reasoning settings explicitly.

## Export schema and refresh

For the September [leaderboard](https://artificialanalysis.ai/leaderboards/models)
response, JSON-decode each `self.__next_f.push([1, ...])` string, concatenate,
parse JSON after each Flight record’s colon and recursively decode nested
JSON strings. Avoid `unicode_escape`. Use a CSV parser for names with commas.

1. Select model rows by `slug` and `intelligenceIndex`. From August slugs,
   `gpt-6-*` and `qwen3-8-flash-next`, exclude null or estimated indices.
   This retained 39 August rows, 17 GPT-6 efforts and the extra routing row.
   The 14 omissions are the August-minus-September slug set. Never backfill
   missing values from an older retrieval.
2. Sort by slug and retain public-page precision. For October 14 use the
   corresponding CSV slug set and keep estimates.
3. [API](https://artificialanalysis.ai/data-api/docs) cross-check on September 24
   with the [Free key](../../cluster/cdk8s/external_creds/analysis-ai.sops.yaml)
   (`stringData.api-key`, keep out of argv and logs) returned 403 for
   `/api/v2/language/models`, 673 rows in four pages from `/free`.
   API costs and scores were rounded and version `4.3` omitted the patch.
   The [index page](https://artificialanalysis.ai/evaluations/artificial-analysis-intelligence-index)
   supplied `4.3.2`.

| CSV field                                             | Leaderboard field                                |
| ----------------------------------------------------- | ------------------------------------------------ |
| `model`, `slug`, `creator`                            | `name`, `slug`, `modelCreatorName`               |
| `intelligence_index`                                  | `intelligenceIndex`                              |
| `cost_per_task_usd`                                   | `intelligenceIndexCostPerTask`                   |
| `price_1m_input_usd`, `price_1m_output_usd`           | `price1mInputTokens`, `price1mOutputTokens`      |
| `price_1m_cache_read_usd`, `price_1m_cache_write_usd` | `cacheHitPrice`, `cacheWritePrice`               |
| `context_window_tokens`                               | `contextWindowTokens`                            |
| `gdpval_aa`, `terminalbench_v4_0`, `scicode`          | `gdpvalNormalized`, `terminalBench40`, `scicode` |
| `hle`, `critpt`, `omniscience`, `aa_lcr`              | `hle`, `critpt`, `omniscience`, `lcr`            |

Map null and Flight's `$undefined` sentinel to blank, preserving numeric zero.
Evaluation scores use 0–1 except the index (0–100) and AA-Omniscience (which can be
negative). Reasoning effort is part of AA's model name and slug, not a Boolean.
Record the methodology version again on every refresh; a date alone is insufficient.
