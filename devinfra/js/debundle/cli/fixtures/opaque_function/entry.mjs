const offset = 1;
const scale = 3;
var calls = 0;
// Exercise ESM function hoists whose bodies Lean keeps opaque.
console.log(total({ a: 1, b: 0, c: 2 }), describe({ name: "early" }));
function total(options) {
  var sum = 0;
  const cursor = {};
  for (cursor.key in options) {
    if (options[cursor.key]) sum += options[cursor.key] * scale;
  }
  return sum;
}
async function scaled(value) {
  if (value) await null;
  return value * scale + offset;
}
function* steps(count) {
  for (let i = 0; i < count; i++) yield i * scale + offset;
}
function describe({ name, size = scale }) {
  calls++;
  return name + ":" + size;
}
export { total, scaled, steps, describe, calls };
