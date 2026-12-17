const state = { value: 0 };
const later = "available";
state.value = state.value * 10 + 1;
function readLater() {
  return later;
}
state.value = state.value * 10 + 2;
export { state, later, readLater };
