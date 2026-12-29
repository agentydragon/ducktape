/* global window, document, requestAnimationFrame, MutationObserver, KeyboardEvent */
// Page-side helpers of the session history browser tests, installed into each page before it mounts
// the app (history_interactions.py) and called by name through window.__sessionPage.
//
// The reader's place is the first row whose bottom is below the top of the history area, and how far
// that row's top sits from the area's top. Tests record it, let the app react, and compare.
(() => {
  const sample = (area) => {
    const top = area.getBoundingClientRect().top;
    const row = [...area.querySelectorAll("[data-session-anchor]")].find(
      (candidate) => candidate.getBoundingClientRect().bottom > top
    );
    const rowTop = row.getBoundingClientRect().top;
    return { cursor: row.dataset.sessionAnchor, top: rowTop, offset: rowTop - top };
  };

  window.__sessionPage = {
    // The reader's place, sampled once two consecutive frames agree, so a pending re-measure right
    // after a just-ended gesture cannot register as a false position.
    settledAnchor: (area) =>
      new Promise((resolve) => {
        const settle = (previous) =>
          requestAnimationFrame(() => {
            const current = sample(area);
            if (current.cursor === previous.cursor && current.top === previous.top) resolve(current);
            else settle(current);
          });
        requestAnimationFrame(() => settle(sample(area)));
      }),

    // `ended` resolves at the area's next scrollend event.
    scrollEnded: (area) => ({
      ended: new Promise((resolve) => area.addEventListener("scrollend", () => resolve(), { once: true })),
    }),

    // Opens `trigger`'s popover by click and presses Escape on the trigger in the microtask after the
    // dropdown mounts: before a focus trap's deferred move into the dropdown, which a later task runs.
    escapeAsDropdownMounts: (trigger) =>
      new Promise((resolve) => {
        const observer = new MutationObserver(() => {
          const id = trigger.getAttribute("aria-controls");
          if (!id || !document.getElementById(id)) return;
          observer.disconnect();
          trigger.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
          resolve();
        });
        observer.observe(document.body, { childList: true, subtree: true, attributes: true });
        trigger.click();
      }),

    // `anchor` resolves with the reader's place as the next scrollend event sees it, sampled inside
    // the event, which is the instant the app adopts it.
    anchorAtScrollend: (area) => ({
      anchor: new Promise((resolve) => area.addEventListener("scrollend", () => resolve(sample(area)), { once: true })),
    }),
  };
})();
//# sourceURL=session_page.js
