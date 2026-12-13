// `Foo` is a global binding, but not an intrinsic.
globalThis.Foo = class Foo {
  made = true;
};

const mapSet = Map.prototype.set;
Object.defineProperty(Map.prototype, "set", {
  configurable: true,
  get() {
    console.log("reading Map.prototype.set");
    return mapSet;
  },
});
