const visible = "public";
const label = "foo";
function makeResult() {
  return { label };
}
function readLabel() {
  return label;
}
export { visible as label, makeResult, readLabel };
