let calls = 0;
function twice(x) {
  return x + x;
}
const snapshot = calls;
const marker = 1;
const answer = twice(21);
export { calls, snapshot, marker, answer };
