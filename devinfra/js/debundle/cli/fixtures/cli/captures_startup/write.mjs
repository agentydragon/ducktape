let calls = 0;
function twice() {
  calls += 1;
  return 42;
}
const snapshot = calls;
const marker = 1;
const answer = twice();
export { calls, snapshot, marker, answer };
