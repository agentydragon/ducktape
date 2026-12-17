function prepare() {
  const original = Array.prototype.forEach;
  try {
    Array.prototype.forEach = function () {
      return later ?? 0;
    };
    return [1].forEach(() => -1);
  } finally {
    Array.prototype.forEach = original;
  }
}
const early = prepare();
var later = 42;
export { early, later };
