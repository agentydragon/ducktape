function WeakMap() {
  return { seen: record };
}
var first = new WeakMap([]);
var record = { size: 2 };
export { first, record };
