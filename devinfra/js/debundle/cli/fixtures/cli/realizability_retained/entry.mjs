const seed = "alpha";
const cross = seed + "-beta";
function lazy() {
  return cross;
}
export { seed, lazy };
