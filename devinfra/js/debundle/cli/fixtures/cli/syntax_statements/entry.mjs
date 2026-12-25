// eslint-disable-next-line no-constant-condition -- Literal anchor for the statement selector.
if (true) {
  void "setup";
  void "done";
}

function route(key) {
  switch (key) {
    case "alpha":
      return 1;
    case "go":
      return 42;
    default:
      return 0;
  }
}
function pipeline(record) {
  return (record("left"), "marker", record("right"));
}
function other(record) {
  return (record("first"), "other", record("last"));
}
function decorate(target, apply) {
  return (apply(target), target);
}

function visit(log) {
  log("a");
  log("pinned");
  log("b");
  log("end");
  log("c");
}
export { route, pipeline, other, decorate, visit };
