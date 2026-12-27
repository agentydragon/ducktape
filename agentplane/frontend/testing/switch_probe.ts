// Include transient layouts between frames as well as the final settled geometry.
function startSwitchProbe() {
  const observed = new WeakSet<Element>();
  let active = true;
  let frame = 0;
  const resize = new ResizeObserver(() => sample());
  const measure = () => {
    const history = document.querySelector('[aria-label="Session history"]');
    if (!history) return;
    const content = history.firstElementChild;
    const rows = [...history.querySelectorAll<HTMLElement>("[data-history-row-key]")].map((row) => {
      const rect = row.getBoundingClientRect();
      return { key: row.dataset.historyRowKey, top: rect.top, bottom: rect.bottom, height: rect.height };
    });
    return {
      route: window.location.hash,
      rowCount: rows.length,
      rows,
      rowSpan: rows.length > 0 ? rows[rows.length - 1].bottom - rows[0].top : 0,
      contentHeight: content?.getBoundingClientRect().height ?? 0,
      scrollHeight: history.scrollHeight,
      clientHeight: history.clientHeight,
      historyClientWidth: history.clientWidth,
      historyScrollTop: history.scrollTop,
      windowScrollY: window.scrollY,
      documentScrollTop: document.scrollingElement?.scrollTop ?? 0,
    };
  };
  const samples: NonNullable<ReturnType<typeof measure>>[] = [];
  function sample() {
    const value = measure();
    if (value) samples.push(value);
  }
  const attachTargets = () => {
    const history = document.querySelector('[aria-label="Session history"]');
    if (!history) return;
    for (const target of [
      history,
      history.firstElementChild,
      ...history.querySelectorAll<HTMLElement>("[data-history-row-key]"),
    ]) {
      if (target && !observed.has(target)) {
        observed.add(target);
        resize.observe(target);
      }
    }
  };
  const mutations = new MutationObserver(() => {
    attachTargets();
    sample();
  });
  mutations.observe(document.body, { subtree: true, childList: true, attributes: true, characterData: true });
  const tick = () => {
    if (!active) return;
    attachTargets();
    sample();
    frame = requestAnimationFrame(tick);
  };
  frame = requestAnimationFrame(tick);
  return () => {
    active = false;
    cancelAnimationFrame(frame);
    mutations.disconnect();
    resize.disconnect();
    sample();
    return samples;
  };
}

Object.assign(window, { startSwitchProbe });
export {};
