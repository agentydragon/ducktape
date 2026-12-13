let count = 0;
function next() {
  count += 1;
  return count;
}
function invoke(fn) {
  return fn();
}
const first = invoke(next);
const result = invoke(next);
export { first, result };
