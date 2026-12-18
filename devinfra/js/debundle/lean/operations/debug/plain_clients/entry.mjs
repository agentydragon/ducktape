const state = { order: 0, value: 0 };
function start() {
  state.order = state.order * 10 + 1;
  return ++state.value;
}
function seal() {
  state.order = state.order * 10 + 2;
  if (state.value === 0) throw new RangeError();
  return state.value;
}
function visit(client) {
  const value = ++state.value;
  try {
    return client(value);
  } finally {
    state.value *= 2;
  }
}
const anchor = 17;
const first = start();
const second = seal();
export { anchor, first, second, state, visit };
