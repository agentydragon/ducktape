const offset = 5;
if (offset > 0) {
  var counter = offset;
}
function bump() {
  counter++;
}
const base = 2;
const flags = { on: true };
if (flags.on) {
  var scaled = base * 10;
}
try {
  var parsed = JSON.parse("[1, 2]");
} catch {
  parsed = null;
}
function rescale(factor) {
  scaled *= factor;
}
export { bump, counter, parsed, rescale, scaled };
