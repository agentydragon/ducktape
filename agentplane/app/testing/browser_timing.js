// Browser-test-only record of how long the page's storage steps and long tasks take. A step that
// never finished keeps a null `durationMs`.
(() => {
  const entries = [];
  const start = (step) => {
    const entry = { at: performance.timeOrigin + performance.now(), step, durationMs: null, outcome: null };
    entries.push(entry);
    if (entries.length > 5000) entries.shift();
    return (outcome) => {
      entry.durationMs ??= performance.timeOrigin + performance.now() - entry.at;
      entry.outcome ??= outcome;
    };
  };
  const timeEvents = (target, step, outcomes) => {
    const finish = start(step);
    for (const outcome of outcomes) target.addEventListener(outcome, () => finish(outcome), { once: true });
    return target;
  };
  const wrap = (prototype, method, observe) => {
    const original = prototype[method];
    prototype[method] = function (...args) {
      return observe(original.apply(this, args), this, args);
    };
  };
  const REQUEST = ["success", "error"];
  wrap(IDBFactory.prototype, "open", (request, _, [name]) => timeEvents(request, `open database ${name}`, REQUEST));
  wrap(IDBFactory.prototype, "deleteDatabase", (request, _, [name]) =>
    timeEvents(request, `delete database ${name}`, REQUEST)
  );
  wrap(IDBDatabase.prototype, "transaction", (tx) =>
    timeEvents(tx, `${tx.mode} transaction ${[...tx.objectStoreNames].join(",")}`, ["complete", "abort"])
  );
  for (const method of ["get", "put"])
    wrap(IDBObjectStore.prototype, method, (request, store) => timeEvents(request, `${method} ${store.name}`, REQUEST));
  // Absent on insecure pages such as about:blank.
  if (navigator.storageBuckets)
    wrap(Object.getPrototypeOf(navigator.storageBuckets), "open", (opening, _, [name]) => {
      const finish = start(`open bucket ${name}`);
      opening.then(
        () => finish("success"),
        () => finish("error")
      );
      return opening;
    });
  const onLongTasks = (tasks) => {
    for (const task of tasks)
      entries.push({
        at: performance.timeOrigin + task.startTime,
        step: "long task",
        durationMs: task.duration,
        outcome: null,
      });
  };
  const observer = new PerformanceObserver((list) => onLongTasks(list.getEntries()));
  observer.observe({ type: "longtask", buffered: true });
  window.__browserTiming = () => {
    onLongTasks(observer.takeRecords());
    return entries;
  };
})();
