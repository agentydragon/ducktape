// The prologue stays first in the entry. Each declaration below moves alone
// into a worker, which the entry imports and so evaluates before the prologue.
/* global window, self */
!(function () {
  try {
    var root =
        "undefined" != typeof window
          ? window
          : "undefined" != typeof globalThis
            ? globalThis
            : "undefined" != typeof self
              ? self
              : {},
      trace = new root.Error().stack;
    trace && ((root.registry = root.registry || {}), (root.registry.prologue = "registered"));
  } catch {
    // A host without stack traces skips registration.
  }
})();
const table = [
  { id: "first", items: ["a", "b"] },
  { id: "second", items: ["c"] },
];
const describe = (row) => row.id + ":" + row.items.length;
class Point {
  constructor(x) {
    this.x = x;
  }
  double() {
    return new Point(this.x * 2);
  }
}
export { table, describe, Point };
