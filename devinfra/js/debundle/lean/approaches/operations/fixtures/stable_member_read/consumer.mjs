import {
  chosen,
  pick,
  scale,
  sizes,
  theme,
  themeFallback,
  themeName,
  themeParent,
  themeStrict,
  weights,
} from "./entry.mjs";
console.log(chosen, pick("small"), scale, JSON.stringify(sizes), JSON.stringify(weights));
console.log(themeName, themeStrict, themeParent, themeFallback, theme.label(), JSON.stringify(theme.palette));
