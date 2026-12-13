function startScrollTrace(element: HTMLElement) {
  const controller = new AbortController();
  const trace = {
    frame: 0,
    samples: [] as { frame: number; top: number }[],
    lastTop: undefined as number | undefined,
    scrollendTop: undefined as number | undefined,
    scrollEnds: 0,
    ended: false,
    gestureDone: false,
    stableFrames: 0,
    stable: false,
  };
  element.addEventListener(
    "scroll",
    () => {
      trace.samples.push({ frame: trace.frame, top: element.scrollTop });
      trace.ended = false;
      trace.stable = false;
      trace.stableFrames = 0;
    },
    { signal: controller.signal }
  );
  element.addEventListener(
    "scrollend",
    () => {
      trace.scrollEnds++;
      trace.ended = true;
      trace.scrollendTop = element.scrollTop;
    },
    { signal: controller.signal }
  );
  const sample = () => {
    trace.frame++;
    if (trace.gestureDone && trace.ended && element.dataset.layoutSettled === "true") {
      const previous = trace.lastTop ?? element.scrollTop;
      trace.stableFrames = Math.abs(previous - element.scrollTop) <= 1 ? trace.stableFrames + 1 : 0;
      trace.lastTop = element.scrollTop;
      if (trace.stableFrames >= 3) trace.stable = true;
    } else {
      trace.stableFrames = 0;
      trace.lastTop = element.scrollTop;
    }
    frame = requestAnimationFrame(sample);
  };
  let frame = requestAnimationFrame(sample);
  return {
    trace,
    stop() {
      controller.abort();
      cancelAnimationFrame(frame);
      return trace;
    },
  };
}

Object.assign(window, { startScrollTrace });

export {};
