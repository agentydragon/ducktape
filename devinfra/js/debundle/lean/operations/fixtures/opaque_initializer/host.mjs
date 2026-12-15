let current;
const registry = {
  get make() {
    console.log("read make", this === registry);
    return function (seed) {
      console.log("call make", this === registry, seed);
      current = { seed };
      return current;
    };
  },
  get current() {
    console.log("read current", this === registry);
    return current;
  },
  check(token, alias) {
    return token === current && alias === current;
  },
};
globalThis.registry = registry;
