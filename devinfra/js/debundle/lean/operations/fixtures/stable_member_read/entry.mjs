// The worker evaluates before the report, so `chosen = sizes.large` runs ahead
// of it, after allocation-only units; `pick` captures `sizes` without writing.
// `theme` mixes primitive fields of every kind with a nested record and a
// closure, which get no fact and are not read.
/* global report */
report("sizes");
var sizes = { small: 1, large: 2 },
  weights = { thin: 100, bold: 1e3 },
  pick = (key) => sizes[key],
  scale = 3;
var chosen = sizes.large;
var theme = {
  name: "dark",
  strict: true,
  parent: null,
  fallback: undefined,
  palette: { ink: 1 },
  label: () => theme.name,
};
var themeName = theme.name,
  themeStrict = theme.strict,
  themeParent = theme.parent,
  themeFallback = theme.fallback;
export { chosen, pick, scale, sizes, theme, themeFallback, themeName, themeParent, themeStrict, weights };
