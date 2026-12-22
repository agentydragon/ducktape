let calls = 3;
function twice() {
  return calls;
}
const snapshot = calls;
const marker = 1;
const answer = twice();
export { calls, snapshot, marker, answer };
