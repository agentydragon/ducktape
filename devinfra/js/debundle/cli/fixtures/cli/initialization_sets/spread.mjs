const trace = ["before"];
var seed = new Set(["a", "a", "b"]),
  sibling = new Set(["x", "x"]),
  copied = new Set([...seed, "b", "c", "c"]);
trace.push("after");
export { trace, seed, sibling, copied };
