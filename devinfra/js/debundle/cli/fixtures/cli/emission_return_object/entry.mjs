const label = "foo";
function makeResult() {
  return { label };
}
function readLabel() {
  return label;
}
export { label, makeResult, readLabel };
