let calls = 0;
const twice = {
  get value() {
    calls += 1;
    return 42;
  },
};
const snapshot = calls;
const marker = 1;
const answer = twice.value;
export { calls, snapshot, marker, answer };
