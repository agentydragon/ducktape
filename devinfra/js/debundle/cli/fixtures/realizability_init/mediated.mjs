const seed = "alpha";
const state = seed + "-beta";
function lazy() {
  return state;
}
function read() {
  return seed + "-via-" + lazy();
}
const initial = read();
export { initial };
