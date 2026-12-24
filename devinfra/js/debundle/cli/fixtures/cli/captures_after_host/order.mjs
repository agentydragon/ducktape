const smallest = Math.min;
const one = () => 1;
function callOne() {
  return one();
}
const result = callOne();
const lookup = new Map();
export { smallest, one, callOne, result, lookup };
