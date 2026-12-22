export const effects = [];
export const receiver = {
  check: [].some,
  get length() {
    effects.push("length");
    return 0;
  },
};
export const promise = Promise.resolve(7);
Object.defineProperty(promise, "constructor", {
  get() {
    effects.push("constructor");
    return Promise;
  },
});
