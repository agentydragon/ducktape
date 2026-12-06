// `Foo` is a global binding, but not an intrinsic.
globalThis.Foo = class Foo {
  made = true;
};
