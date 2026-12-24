let seen = "unread";
Object.defineProperty(WeakMap.prototype, "set", {
  get() {
    seen = record;
  },
});
try {
  new WeakMap([]);
} catch {}
var record = { size: 2 };
export { seen, record };
