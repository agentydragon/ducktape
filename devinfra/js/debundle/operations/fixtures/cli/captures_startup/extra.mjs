let calls = 3;
function twice() {
  return 42;
}
const snapshot = calls;
const marker = 1;
const answer = twice(21);
export { calls, snapshot, marker, answer };
