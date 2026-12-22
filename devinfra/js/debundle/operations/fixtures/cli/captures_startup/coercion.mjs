let calls = 0;
const twice = {
  toString() {
    calls += 1;
    return "value";
  },
};
const snapshot = calls;
const marker = 1;
const answer = { value: 42 }[twice];
export { calls, snapshot, marker, answer };
