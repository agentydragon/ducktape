const seed = 1;
const api = {
  run(callback) {
    this.seen = callback();
    return Object;
  },
};
class Derived extends api.run(() => seed) {}
function back() {
  return Derived;
}
export { api, Derived, back };
