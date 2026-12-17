let trace = "";
function record(value) {
  trace += value;
}
record("before");
const snapshot = trace;
record("after");
function provider() {
  return 42;
}
export { snapshot, trace, provider };
