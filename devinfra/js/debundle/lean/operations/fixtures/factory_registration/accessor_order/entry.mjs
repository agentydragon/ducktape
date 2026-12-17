const defineProperty = Object.defineProperty;
const registry = {};
defineProperty(registry, "first", {
  get() {
    return later;
  },
  enumerable: true,
  configurable: true,
});
defineProperty(registry, "second", {
  get() {
    return later;
  },
  enumerable: true,
  configurable: true,
});
let later = "initial";
later = "ready";
export { registry, later };
