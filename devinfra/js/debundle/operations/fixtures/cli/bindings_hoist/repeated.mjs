var value = "first";
// eslint-disable-next-line no-redeclare -- Include both top-level writes to the same var cell.
var value = "second";
if (value) {
  var shared = "first";
}
if (value) {
  // eslint-disable-next-line no-redeclare -- Both branches write to the same module-scoped var.
  var shared = "second";
}
const eager = value;
function lazy() {
  return shared;
}
export { eager, lazy };
