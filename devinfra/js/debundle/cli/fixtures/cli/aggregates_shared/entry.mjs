const seed = { value: 1 };
const left = seed;
let right = seed;
const held = left;
function read() {
  return held;
}
function replace(next) {
  right = next;
}
export { seed, left, right, read, replace };
