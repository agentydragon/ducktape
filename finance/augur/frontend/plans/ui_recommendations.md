# Augur frontend follow-ups

Open work in the scenario editor and results views. The scenario set already
round-trips through the `scenarios` URL parameter; selecting a scenario is
ephemeral and reloads on Base.

## Scenario editor

- Start advanced groups collapsed while keeping the main scenario inputs
  visible. Groups currently start expanded.
- Add confirmation or undo for Reset, which replaces Base inputs with defaults
  or drops the active variant's overrides.
- Add a Copy link control for the current shared scenario URL.
- Save named scenario sets locally. The current URL retains one scenario set,
  but there is no library of saved sets.
- Show estimated monthly property carrying cost, including mortgage, taxes,
  insurance, HOA and maintenance, from the current inputs.

## Results and inputs

- Add the change from starting net worth and a compact distribution cue beside
  headline statistics.
- When a stopped seed is selected, summarize its stop cause and shortfall in
  the Failed rollouts card. It currently shows the count, seed, stop month and
  selected metric value.
- Accept shorthand currency values such as `1.4k`, `850k` and `1.2m` in amount
  fields.
- Add typical-range hints for annual insurance and maintenance percentages.

## Navigation and event details

- Collapse lifecycle-event rows to one-line summaries until the user expands
  them. The events view currently groups rows by month but shows every event.
- Add an in-app color-scheme override; the provider currently follows the
  browser preference.
- Add shortcuts for rerun, previous/next stopped seed and metric selection.
  The distribution chart already supports arrow-key percentile selection.
