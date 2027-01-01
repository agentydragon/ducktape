/* exported mainThreadLag */
// Raw source for recording how long the page's main thread stalled. Never imported as a module:
// visual_page.ts injects it as `(() => { <file contents> mainThreadLag(); })()` before any page
// script runs (Playwright addInitScript). Keep it a single `const mainThreadLag = ...` declaration
// with no imports.
const mainThreadLag = () => {
  const period = 100;
  // The longest a 100 ms timer fired late, and when that late tick ran (ISO wall time).
  const lag = { longestMs: 0, endedAt: null };
  let last = performance.now();
  setInterval(() => {
    const now = performance.now();
    if (now - last - period > lag.longestMs) {
      lag.longestMs = Math.round(now - last - period);
      // The frozen clock passes explicit times through.
      lag.endedAt = new Date(performance.timeOrigin + now).toISOString();
    }
    last = now;
  }, period);
  window.__visualMainThreadLag__ = lag;
};
