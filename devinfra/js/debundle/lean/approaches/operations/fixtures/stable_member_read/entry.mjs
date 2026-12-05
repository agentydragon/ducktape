// The worker evaluates before the report, so `chosen = sizes.large` runs ahead
// of it, after allocation-only units; `pick` captures `sizes` without writing.
/* global report */
report("sizes");
var sizes = { small: 1, large: 2 },
  weights = { thin: 100, bold: 1e3 },
  pick = (key) => sizes[key],
  scale = 3;
var chosen = sizes.large;
export { chosen, pick, scale, sizes, weights };
