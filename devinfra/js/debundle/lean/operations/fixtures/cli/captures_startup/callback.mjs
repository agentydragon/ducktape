let calls = 0;
function twice(run) {
  return run(() => {
    calls += 1;
    return 42;
  });
}
const snapshot = calls;
const marker = 1;
const answer = twice((fn) => fn());
export { calls, snapshot, marker, answer };
