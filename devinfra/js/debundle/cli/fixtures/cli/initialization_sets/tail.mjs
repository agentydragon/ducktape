const trace = ["before"];
const seed = new Set(["a"]);
function tail() {
  trace.push("tail");
  throw "stop";
}
try {
  new Set([...seed, tail(), trace.push("never")]);
} catch (error) {
  trace.push(error);
}
trace.push("after");
export { trace };
