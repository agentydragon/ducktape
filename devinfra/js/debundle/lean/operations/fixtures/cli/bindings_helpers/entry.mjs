var a = "a",
  b = "!",
  f = (label) => a + label + b;
var c = "b",
  d = "?",
  g = (label) => c + label + d;
const first = g("A");
const second = f("B");
export { first, second, f, g };
