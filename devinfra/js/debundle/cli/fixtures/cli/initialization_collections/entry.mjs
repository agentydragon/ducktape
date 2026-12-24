var first = new WeakMap(null);
let second = new Set();
const third = new Map(null);
!(function () {
  globalThis.prologue = true;
})();
const all = [first, second, third];
export { first, second, third, all };
