const state = "ready";
function read() {
  return state;
}
function early() {
  return state;
}
const initial = read();
function middle() {
  return initial + "-mid";
}
function readMiddle() {
  return middle();
}
export { state, read, initial, early, middle, readMiddle };
