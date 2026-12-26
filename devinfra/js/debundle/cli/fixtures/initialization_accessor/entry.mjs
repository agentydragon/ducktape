function readValue() {
  return state.value;
}
var state = { value: "before" };
const before = readValue();
let calls = 0;
if (before) {
  // eslint-disable-next-line no-redeclare -- The reader must see the replacement through the original var cell.
  var state = {
    get value() {
      calls++;
      return "after";
    },
  };
}
const after = readValue();
export { before, after, calls, state };
