const trace = ["before"];
const original = Set.prototype.add;
try {
  Set.prototype.add = function (value) {
    trace.push(value);
    throw "stop";
  };
  new Set(["first", "second"]);
} catch (error) {
  trace.push(error);
} finally {
  Set.prototype.add = original;
}
trace.push("after");
export { trace };
