var factory = () => 42;
export { factory };
var first = factory(globalThis.initializerProbe("first"));
var second = factory(globalThis.initializerProbe("second"));
export { first, second };
