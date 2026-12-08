var factory = () => 42;
export { factory };
var first = factory(globalThis.initializerProbe("first"));
export { first };
var second = factory(globalThis.initializerProbe("second"));
export { second };
