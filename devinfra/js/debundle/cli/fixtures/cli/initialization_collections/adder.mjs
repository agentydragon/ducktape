let seen = "unread";
const { set } = WeakMap.prototype;
Object.defineProperty(WeakMap.prototype, "set", {
  get() {
    seen = record;
    return set;
  },
});
const first = new WeakMap([]);
var record = { size: 2 };
export { seen, first, record };
